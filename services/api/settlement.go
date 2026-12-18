package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

var settlementReferencePattern = regexp.MustCompile(`^[A-Z0-9]{5,20}$`)

// listSettlements exposes only escrow that still needs a human payout/refund.
// Payouts go to the produce farmer; refunds go back to the buyer.
func (a *App) listSettlements(w http.ResponseWriter, r *http.Request) {
	rows, err := a.db.Query(r.Context(), `
		SELECT m.id::text, e.status, round(e.amount_kes)::bigint,
		       CASE WHEN e.status='payout_pending' THEN 'payout' ELSE 'refund' END,
		       CASE WHEN e.status='payout_pending' THEN f.phone ELSE b.phone END,
		       CASE WHEN e.status='payout_pending' THEN f.name ELSE b.name END,
		       l.crop, m.quantity_kg,
		       COALESCE((SELECT d.status FROM b2c_disbursements d WHERE d.match_id=m.id ORDER BY d.created_at DESC LIMIT 1), ''),
		       COALESCE((SELECT d.transaction_id FROM b2c_disbursements d WHERE d.match_id=m.id ORDER BY d.created_at DESC LIMIT 1), ''),
		       COALESCE((SELECT d.status_query_status FROM b2c_disbursements d WHERE d.match_id=m.id ORDER BY d.created_at DESC LIMIT 1), ''),
		       COALESCE((SELECT d.status_query_description FROM b2c_disbursements d WHERE d.match_id=m.id ORDER BY d.created_at DESC LIMIT 1), ''),
		       COALESCE((SELECT d.status_query_receipt FROM b2c_disbursements d WHERE d.match_id=m.id ORDER BY d.created_at DESC LIMIT 1), ''),
		       COALESCE((SELECT d.status_query_transaction_status FROM b2c_disbursements d WHERE d.match_id=m.id ORDER BY d.created_at DESC LIMIT 1), ''),
		       COALESCE((SELECT d.status_query_amount_kes FROM b2c_disbursements d WHERE d.match_id=m.id ORDER BY d.created_at DESC LIMIT 1), 0)
		FROM escrow e
		JOIN matches m ON m.id=e.match_id
		JOIN lots l ON l.id=m.lot_id
		JOIN farmers f ON f.id=l.farmer_id
		JOIN orders o ON o.id=m.order_id
		JOIN buyers b ON b.id=o.buyer_id
		WHERE e.status IN ('payout_pending','refund_pending')
		ORDER BY e.created_at ASC`)
	if err != nil { fail(w, err); return }
	defer rows.Close()
	out := make([]map[string]any, 0)
	for rows.Next() {
		var matchID, status, kind, phone, name, crop, b2cStatus, b2cTransactionID, queryStatus, queryDescription, queryReceipt, queryTransactionStatus string
		var queryAmount int64
		var amount int64
		var quantity float64
		if err := rows.Scan(&matchID,&status,&amount,&kind,&phone,&name,&crop,&quantity,&b2cStatus,&b2cTransactionID,&queryStatus,&queryDescription,&queryReceipt,&queryTransactionStatus,&queryAmount); err != nil { fail(w,err); return }
		masked := "••••" 
		if len(phone) >= 4 { masked += phone[len(phone)-4:] }
		out = append(out, map[string]any{
			"match_id":matchID, "status":status, "kind":kind, "amount_kes":amount,
			"recipient_name":name, "recipient_phone_masked":masked, "crop":crop,
			"quantity_kg":quantity, "b2c_status":b2cStatus, "b2c_transaction_id":b2cTransactionID,
			"status_query_status":queryStatus, "status_query_description":queryDescription, "status_query_receipt":queryReceipt, "status_query_transaction_status":queryTransactionStatus, "status_query_amount_kes":queryAmount,
		})
	}
	if err := rows.Err(); err != nil { fail(w,err); return }
	writeJSON(w,http.StatusOK,out)
}

func (a *App) confirmSettlement(w http.ResponseWriter, r *http.Request) {
	var in struct { Reference string `json:"reference"` }
	if err := json.NewDecoder(http.MaxBytesReader(w,r.Body,8<<10)).Decode(&in); err != nil {
		fail(w,badInput("a valid JSON body with the M-Pesa transaction reference is required")); return
	}
	in.Reference = strings.ToUpper(strings.TrimSpace(in.Reference))
	if !settlementReferencePattern.MatchString(in.Reference) {
		fail(w,badInput("reference must be 5–20 letters or numbers")); return
	}
	ctx := r.Context()
	tx, err := a.db.Begin(ctx)
	if err != nil { fail(w,err); return }
	defer tx.Rollback(ctx)

	var status, farmerPhone, buyerPhone string
	var amount int64
	err = tx.QueryRow(ctx,`
		SELECT e.status, round(e.amount_kes)::bigint, f.phone, b.phone
		FROM escrow e
		JOIN matches m ON m.id=e.match_id
		JOIN lots l ON l.id=m.lot_id JOIN farmers f ON f.id=l.farmer_id
		JOIN orders o ON o.id=m.order_id JOIN buyers b ON b.id=o.buyer_id
		WHERE e.match_id=$1::uuid
		FOR UPDATE OF e`,r.PathValue("id")).Scan(&status,&amount,&farmerPhone,&buyerPhone)
	if errors.Is(err, pgx.ErrNoRows) { http.Error(w,"settlement not found",http.StatusNotFound); return }
	if err != nil { fail(w,err); return }
	var unresolved bool
	var verifiedReceipt, transactionStatus string
	var queriedAmount int64
	err = tx.QueryRow(ctx, `SELECT
		EXISTS(SELECT 1 FROM b2c_disbursements WHERE match_id=$1::uuid AND status IN ('submitting','accepted','submission_unknown','timed_out')
		  AND NOT (status_query_status='result_received' AND lower(COALESCE(status_query_transaction_status,''))='completed' AND COALESCE(status_query_receipt,'')<>'')),
		COALESCE((SELECT status_query_receipt FROM b2c_disbursements WHERE match_id=$1::uuid ORDER BY created_at DESC LIMIT 1),''),
		COALESCE((SELECT status_query_transaction_status FROM b2c_disbursements WHERE match_id=$1::uuid ORDER BY created_at DESC LIMIT 1),''),
		COALESCE((SELECT status_query_amount_kes FROM b2c_disbursements WHERE match_id=$1::uuid ORDER BY created_at DESC LIMIT 1),0)`,r.PathValue("id")).Scan(&unresolved,&verifiedReceipt,&transactionStatus,&queriedAmount)
	if err != nil { fail(w,err); return }
	if unresolved { conflict(w,"a B2C request is active or awaiting verified reconciliation; do not manually confirm or send again"); return }
	if verifiedReceipt!="" {
		if !strings.EqualFold(transactionStatus,"Completed") || in.Reference!=verifiedReceipt { conflict(w,"receipt must exactly match the completed Safaricom transaction-status result"); return }
		if queriedAmount>0 && queriedAmount!=amount { conflict(w,fmt.Sprintf("Safaricom reported KES %d but escrow expects KES %d",queriedAmount,amount)); return }
	}

	kind, nextStatus, recipient := "", "", ""
	switch status {
	case "payout_pending":
		kind, nextStatus, recipient = "payout", "released", farmerPhone
	case "refund_pending":
		kind, nextStatus, recipient = "refund", "refunded", buyerPhone
	default:
		conflict(w,"this match has no pending manual settlement"); return
	}
	recipient, err = normalizeKEPhone(recipient)
	if err != nil { fail(w,badInput("the settlement recipient has an invalid Kenyan mobile number")); return }
	_, err = tx.Exec(ctx,`
		INSERT INTO settlement_audit(match_id,kind,amount_kes,recipient_phone,provider_reference,settled_by)
		VALUES($1::uuid,$2,$3,$4,$5,$6::uuid)`,
		r.PathValue("id"),kind,amount,recipient,in.Reference,currentClaims(r).UserID)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()),"unique") { conflict(w,"that M-Pesa reference has already been recorded"); return }
		fail(w,err); return
	}
	if _,err = tx.Exec(ctx,`UPDATE escrow SET status=$2, settled_at=now() WHERE match_id=$1::uuid AND status=$3`,
		r.PathValue("id"),nextStatus,status); err != nil { fail(w,err); return }
	event := "payment.released"
	if kind == "refund" { event = "payment.refunded" }
	if err = emit(ctx,tx,event,map[string]any{"match_id":r.PathValue("id"),"amount_kes":amount,"reference":in.Reference}); err != nil { fail(w,err); return }
	if err = tx.Commit(ctx); err != nil { fail(w,err); return }
	writeJSON(w,http.StatusOK,map[string]any{"status":nextStatus,"kind":kind,"amount_kes":amount,"recipient_phone":recipient,"reference":in.Reference,"settled_at":time.Now().UTC()})
}
