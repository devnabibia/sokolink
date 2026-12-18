package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

func parseB2CStatusAmount(value any) int64 {
	var parsed float64
	switch n := value.(type) {
	case float64:
		parsed = n
	case int:
		return int64(n)
	case int64:
		return n
	case json.Number:
		v, err := n.Float64()
		if err != nil { return 0 }
		parsed = v
	case string:
		v, err := strconv.ParseFloat(strings.TrimSpace(n), 64)
		if err != nil { return 0 }
		parsed = v
	default:
		return 0
	}
	if math.IsNaN(parsed) || math.IsInf(parsed, 0) || parsed < 0 || parsed > float64(math.MaxInt64) || math.Trunc(parsed) != parsed {
		return 0
	}
	return int64(parsed)
}

func extractB2CStatusEvidence(payload map[string]any) (string, string, int64) {
	result, ok := payload["Result"].(map[string]any)
	if !ok || fmt.Sprint(result["ResultCode"]) != "0" {
		return "", "", 0
	}
	params, ok := result["ResultParameters"].(map[string]any)
	if !ok {
		return "", "", 0
	}
	items, ok := params["ResultParameter"].([]any)
	if !ok {
		return "", "", 0
	}
	status, receipt := "", ""
	var amount int64
	for _, item := range items {
		p, ok := item.(map[string]any)
		if !ok { continue }
		key, value := fmt.Sprint(p["Key"]), p["Value"]
		switch key {
		case "TransactionStatus":
			if s, ok := value.(string); ok { status = strings.TrimSpace(s) }
		case "ReceiptNo", "TransactionReceipt":
			if s, ok := value.(string); ok { receipt = strings.TrimSpace(s) }
		case "Amount", "TransactionAmount":
			amount = parseB2CStatusAmount(value)
		}
	}
	return status, receipt, amount
}
// requestB2CStatus asks Daraja to look up the original B2C request by its
// OriginatorConversationID. The query callback is evidence for an operator;
// it never releases escrow or authorizes an automatic retry.
func (a *App) requestB2CStatus(w http.ResponseWriter, r *http.Request) {
	d, ok := a.pay.(*darajaPayments)
	if !ok { http.Error(w, "Daraja payments provider is not enabled", http.StatusServiceUnavailable); return }
	cfg, err := d.b2cConfig()
	if err != nil { fail(w, err); return }
	resultURL, timeoutURL := os.Getenv("MPESA_B2C_STATUS_RESULT_URL"), os.Getenv("MPESA_B2C_STATUS_TIMEOUT_URL")
	for _, raw := range []string{resultURL, timeoutURL} {
		u, parseErr := url.Parse(raw)
		if parseErr != nil || u.Scheme != "https" || u.Host == "" { fail(w, badInput("MPESA_B2C_STATUS_RESULT_URL and MPESA_B2C_STATUS_TIMEOUT_URL must be public HTTPS URLs")); return }
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second); defer cancel()
	tx, err := a.db.Begin(ctx); if err != nil { fail(w, err); return }; defer tx.Rollback(ctx)
	var id, originalOriginator, status, queryStatus string
	err = tx.QueryRow(ctx, `SELECT id::text,originator_conversation_id,status,COALESCE(status_query_status,'')
		FROM b2c_disbursements WHERE match_id=$1::uuid ORDER BY created_at DESC LIMIT 1 FOR UPDATE`, r.PathValue("id")).Scan(&id,&originalOriginator,&status,&queryStatus)
	if errors.Is(err, pgx.ErrNoRows) { http.Error(w,"B2C attempt not found",http.StatusNotFound); return }
	if err != nil { fail(w,err); return }
	if status != "submission_unknown" && status != "timed_out" && status != "accepted" { conflict(w,"only an unresolved or accepted B2C attempt can be queried"); return }
	if queryStatus == "submitting" || queryStatus == "accepted" { conflict(w,"a transaction status query is already in progress"); return }
	queryID := originalOriginator
	_, err = tx.Exec(ctx,`UPDATE b2c_disbursements SET status_query_originator_id=$2,status_query_status='submitting',status_query_payload=NULL,updated_at=now() WHERE id=$1::uuid`,id,queryID)
	if err != nil { fail(w,err); return }
	if err=tx.Commit(ctx); err!=nil { fail(w,err); return }
	token, err := d.accessToken(ctx); if err != nil { a.markB2CStatusQuery(id,"request_failed",err.Error()); fail(w,err); return }
	payload := map[string]any{
		"Initiator":cfg.initiator,"SecurityCredential":cfg.credential,"CommandID":"TransactionStatusQuery",
		"OriginatorConversationID":originalOriginator,"PartyA":cfg.shortcode,"IdentifierType":"4",
		"ResultURL":callbackWithToken(resultURL,cfg.callbackToken),"QueueTimeOutURL":callbackWithToken(timeoutURL,cfg.callbackToken),
		"Remarks":"SokoLink B2C reconciliation","Occasion":"Settlement status check",
	}
	body,_:=json.Marshal(payload)
	req,err:=http.NewRequestWithContext(ctx,http.MethodPost,d.baseURL+"/mpesa/transactionstatus/v1/query",bytes.NewReader(body))
	if err!=nil { a.markB2CStatusQuery(id,"request_failed",err.Error()); fail(w,err); return }
	req.Header.Set("Authorization","Bearer "+token); req.Header.Set("Content-Type","application/json")
	resp,err:=d.client.Do(req)
	if err!=nil { a.markB2CStatusQuery(id,"request_unknown",err.Error()); writeJSON(w,http.StatusAccepted,map[string]any{"status":"request_unknown","message":"Daraja did not return an acknowledgement. Do not retry the B2C payment.","attempt_id":id}); return }
	defer resp.Body.Close()
	var ack struct { OriginatorConversationID string `json:"OriginatorConversationID"`; ConversationID string `json:"ConversationID"`; ResponseCode string `json:"ResponseCode"`; ResponseDescription string `json:"ResponseDescription"` }
	if err:=json.NewDecoder(http.MaxBytesReader(w,resp.Body,64<<10)).Decode(&ack);err!=nil || resp.StatusCode<200 || resp.StatusCode>=300 || ack.ResponseCode!="0" || ack.OriginatorConversationID!=queryID {
		desc:=ack.ResponseDescription; if desc=="" { desc=fmt.Sprintf("Daraja status query returned HTTP %d or an invalid acknowledgement",resp.StatusCode) }
		a.markB2CStatusQuery(id,"request_failed",desc); writeJSON(w,http.StatusBadGateway,map[string]any{"status":"request_failed","message":desc}); return
	}
	_,err=a.db.Exec(ctx,`UPDATE b2c_disbursements SET status_query_conversation_id=$2,status_query_status='accepted',updated_at=now() WHERE id=$1::uuid AND status_query_originator_id=$3`,id,ack.ConversationID,queryID)
	if err!=nil { fail(w,err); return }
	writeJSON(w,http.StatusAccepted,map[string]any{"status":"accepted","message":"Status query accepted. Waiting for Safaricom's callback; the settlement remains locked until an administrator reconciles it."})
}

func (a *App) markB2CStatusQuery(id,status,description string) {
	ctx,cancel:=context.WithTimeout(context.Background(),3*time.Second); defer cancel()
	_,_ = a.db.Exec(ctx,`UPDATE b2c_disbursements SET status_query_status=$2,status_query_description=$3,updated_at=now() WHERE id=$1::uuid`,id,status,description)
}

func (a *App) b2cStatusResult(w http.ResponseWriter,r *http.Request) {
	a.recordB2CStatusCallback(w,r,false)
}
func (a *App) b2cStatusTimeout(w http.ResponseWriter,r *http.Request) {
	a.recordB2CStatusCallback(w,r,true)
}
func (a *App) recordB2CStatusCallback(w http.ResponseWriter,r *http.Request,timedOut bool) {
	d,ok:=a.pay.(*darajaPayments); if !ok { http.Error(w,"not found",http.StatusNotFound); return }
	cfg,err:=d.b2cConfig(); if err!=nil { http.Error(w,"not configured",http.StatusServiceUnavailable); return }
	if !validCallbackToken(r,cfg.callbackToken) { http.Error(w,"unauthorized",http.StatusUnauthorized); return }
	r.Body=http.MaxBytesReader(w,r.Body,128<<10)
	var payload map[string]any
	if err:=json.NewDecoder(r.Body).Decode(&payload);err!=nil { http.Error(w,"bad callback",http.StatusBadRequest); return }
	queryID:=findOriginator(payload); if queryID=="" { http.Error(w,"missing status query originator ID",http.StatusBadRequest); return }
	raw,_:=json.Marshal(payload)
	ctx,cancel:=context.WithTimeout(r.Context(),5*time.Second); defer cancel()
	description:="Safaricom transaction status query timed out"
	status:="timed_out"
	transactionStatus, receipt := "", ""
	var amountKES any
	if !timedOut {
		status="result_received"
		if result,ok:=payload["Result"].(map[string]any);ok {
			description=strings.TrimSpace(fmt.Sprint(result["ResultDesc"]))
			if description=="<nil>" { description="Safaricom returned a transaction status result" }
		}
		var amount int64
		transactionStatus,receipt,amount = extractB2CStatusEvidence(payload)
		if amount>0 { amountKES=amount }
		if transactionStatus!="" { description += " · TransactionStatus: "+transactionStatus }
		if receipt!="" { description += " · Receipt: "+receipt }
	}
	tag,err:=a.db.Exec(ctx,`UPDATE b2c_disbursements SET status_query_status=$2,status_query_description=$3,status_query_payload=$4::jsonb,
		status_query_transaction_status=NULLIF($5,''),status_query_receipt=NULLIF($6,''),status_query_amount_kes=$7,updated_at=now()
		WHERE status_query_originator_id=$1 AND status_query_status IN ('submitting','accepted','request_unknown')`,queryID,status,description,string(raw),transactionStatus,receipt,amountKES)
	if err!=nil { http.Error(w,"database error",http.StatusInternalServerError); return }
	if tag.RowsAffected()==0 { writeJSON(w,http.StatusOK,map[string]string{"status":"already_processed_or_unknown"}); return }
	writeJSON(w,http.StatusOK,map[string]string{"status":status})
}
