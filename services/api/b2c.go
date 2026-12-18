package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type b2cConfig struct {
	initiator, credential, shortcode, resultURL, timeoutURL, callbackToken string
}

func (d *darajaPayments) b2cConfig() (b2cConfig, error) {
	c := b2cConfig{
		initiator: os.Getenv("MPESA_B2C_INITIATOR_NAME"),
		credential: os.Getenv("MPESA_B2C_SECURITY_CREDENTIAL"),
		shortcode: os.Getenv("MPESA_B2C_SHORTCODE"),
		resultURL: os.Getenv("MPESA_B2C_RESULT_URL"),
		timeoutURL: os.Getenv("MPESA_B2C_TIMEOUT_URL"),
		callbackToken: os.Getenv("MPESA_B2C_CALLBACK_TOKEN"),
	}
	if c.initiator == "" || c.credential == "" || c.shortcode == "" || c.resultURL == "" || c.timeoutURL == "" || len(c.callbackToken) < 32 {
		return c, errors.New("B2C is not configured: set MPESA_B2C_INITIATOR_NAME, MPESA_B2C_SECURITY_CREDENTIAL, MPESA_B2C_SHORTCODE, MPESA_B2C_RESULT_URL, MPESA_B2C_TIMEOUT_URL and a 32+ character MPESA_B2C_CALLBACK_TOKEN")
	}
	for _, raw := range []string{c.resultURL, c.timeoutURL} {
		u, err := url.Parse(raw)
		if err != nil || u.Scheme != "https" || u.Host == "" {
			return c, errors.New("B2C result and timeout URLs must be public HTTPS URLs")
		}
	}
	return c, nil
}

func newOriginatorID() (string, error) {
	b := make([]byte, 9)
	if _, err := rand.Read(b); err != nil { return "", err }
	return strings.ToUpper(hex.EncodeToString(b)), nil
}

func (a *App) dispatchB2C(w http.ResponseWriter, r *http.Request) {
	d, ok := a.pay.(*darajaPayments)
	if !ok { http.Error(w, "Daraja payments provider is not enabled", http.StatusServiceUnavailable); return }
	cfg, err := d.b2cConfig()
	if err != nil { fail(w, err); return }

	ctx := r.Context()
	tx, err := a.db.Begin(ctx)
	if err != nil { fail(w, err); return }
	defer tx.Rollback(ctx)

	var escrowStatus, farmerPhone, buyerPhone string
	var amount int64
	err = tx.QueryRow(ctx, `
		SELECT e.status, round(e.amount_kes)::bigint, f.phone, b.phone
		FROM escrow e JOIN matches m ON m.id=e.match_id
		JOIN lots l ON l.id=m.lot_id JOIN farmers f ON f.id=l.farmer_id
		JOIN orders o ON o.id=m.order_id JOIN buyers b ON b.id=o.buyer_id
		WHERE e.match_id=$1::uuid FOR UPDATE OF e`, r.PathValue("id")).Scan(&escrowStatus,&amount,&farmerPhone,&buyerPhone)
	if errors.Is(err, pgx.ErrNoRows) { http.Error(w,"settlement not found",http.StatusNotFound); return }
	if err != nil { fail(w,err); return }

	kind, recipient := "", ""
	switch escrowStatus {
	case "payout_pending": kind, recipient = "payout", farmerPhone
	case "refund_pending": kind, recipient = "refund", buyerPhone
	default: conflict(w,"this match has no pending payout or refund"); return
	}
	if amount < 10 || amount > 250000 { fail(w,badInput("B2C amount must be between KES 10 and KES 250,000")); return }
	recipient, err = normalizeKEPhone(recipient)
	if err != nil { fail(w,badInput("settlement recipient has an invalid Kenyan mobile number")); return }
	originator, err := newOriginatorID()
	if err != nil { fail(w,err); return }

	var attemptID string
	err = tx.QueryRow(ctx, `
		INSERT INTO b2c_disbursements(match_id,kind,originator_conversation_id,amount_kes,recipient_phone,status,initiated_by)
		VALUES($1::uuid,$2,$3,$4,$5,'submitting',$6::uuid) RETURNING id::text`,
		r.PathValue("id"),kind,originator,amount,recipient,currentClaims(r).UserID).Scan(&attemptID)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()),"unique") { conflict(w,"a B2C request is already active for this settlement; check its callback before retrying"); return }
		fail(w,err); return
	}
	if err := tx.Commit(ctx); err != nil { fail(w,err); return }

	token, err := d.accessToken(ctx)
	if err != nil { a.markB2CSubmission(attemptID,"rejected",err.Error()); fail(w,err); return }
	resultURL, timeoutURL := callbackWithToken(cfg.resultURL,cfg.callbackToken), callbackWithToken(cfg.timeoutURL,cfg.callbackToken)
	payload := map[string]any{
		"OriginatorConversationID":originator, "InitiatorName":cfg.initiator,
		"SecurityCredential":cfg.credential, "CommandID":"BusinessPayment",
		"Amount":amount, "PartyA":cfg.shortcode, "PartyB":recipient,
		"Remarks":"SokoLink settlement", "QueueTimeOutURL":timeoutURL,
		"ResultURL":resultURL, "Occassion":"SokoLink",
	}
	body, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx,http.MethodPost,d.baseURL+"/mpesa/b2c/v1/paymentrequest",bytes.NewReader(body))
	if err != nil { a.markB2CSubmission(attemptID,"submission_unknown",err.Error()); fail(w,err); return }
	req.Header.Set("Authorization","Bearer "+token); req.Header.Set("Content-Type","application/json")
	resp, err := d.client.Do(req)
	if err != nil { a.markB2CSubmission(attemptID,"submission_unknown",err.Error()); writeJSON(w,http.StatusAccepted,map[string]any{"status":"submission_unknown","message":"Safaricom response was not received. Do not retry until the request is reconciled.","attempt_id":attemptID}); return }
	defer resp.Body.Close()
	var out struct { ConversationID string `json:"ConversationID"`; OriginatorConversationID string `json:"OriginatorConversationID"`; ResponseCode string `json:"ResponseCode"`; ResponseDescription string `json:"ResponseDescription"` }
	if err := json.NewDecoder(http.MaxBytesReader(w,resp.Body,64<<10)).Decode(&out); err != nil {
		a.markB2CSubmission(attemptID,"submission_unknown","unreadable Safaricom acknowledgement")
		writeJSON(w,http.StatusAccepted,map[string]any{"status":"submission_unknown","attempt_id":attemptID}); return
	}
	if resp.StatusCode<200 || resp.StatusCode>=300 || out.ResponseCode!="0" || out.OriginatorConversationID!=originator {
		desc:=out.ResponseDescription
		if desc=="" { desc=fmt.Sprintf("Daraja B2C returned HTTP %d or an invalid acknowledgement",resp.StatusCode) }
		a.markB2CSubmission(attemptID,"rejected",desc)
		writeJSON(w,http.StatusBadGateway,map[string]any{"status":"rejected","message":desc,"attempt_id":attemptID}); return
	}
	_,err=a.db.Exec(ctx,`UPDATE b2c_disbursements SET status='accepted',conversation_id=$2,updated_at=now() WHERE id=$1::uuid AND status='submitting'`,attemptID,out.ConversationID)
	if err!=nil { fail(w,err); return }
	writeJSON(w,http.StatusAccepted,map[string]any{"status":"accepted","attempt_id":attemptID,"message":"Safaricom accepted the request; settlement completes only after its result callback."})
}

func callbackWithToken(raw, token string) string {
	u,err:=url.Parse(raw); if err!=nil { return raw }
	q:=u.Query();q.Set("token",token);u.RawQuery=q.Encode();return u.String()
}

func (a *App) markB2CSubmission(id,status,description string) {
	ctx,cancel:=context.WithTimeout(context.Background(),3*time.Second);defer cancel()
	_,_ = a.db.Exec(ctx,`UPDATE b2c_disbursements SET status=$2,result_description=$3,updated_at=now() WHERE id=$1::uuid AND status='submitting'`,id,status,description)
}

func b2cResultCanSettle(status string) bool {
	return status == "submitting" || status == "accepted" || status == "submission_unknown" || status == "timed_out"
}

type b2cResultPayload struct {
	Result struct {
		OriginatorConversationID string `json:"OriginatorConversationID"`
		ConversationID string `json:"ConversationID"`
		ResultCode int `json:"ResultCode"`
		ResultDesc string `json:"ResultDesc"`
		TransactionID string `json:"TransactionID"`
		ResultParameters struct { Items []struct { Key string `json:"Key"`; Value any `json:"Value"` } `json:"ResultParameter"` } `json:"ResultParameters"`
	} `json:"Result"`
}

func (a *App) b2cResult(w http.ResponseWriter,r *http.Request) {
	d,ok:=a.pay.(*darajaPayments);if !ok {http.Error(w,"not found",http.StatusNotFound);return}
	cfg,err:=d.b2cConfig();if err!=nil {http.Error(w,"not configured",http.StatusServiceUnavailable);return}
	if !validCallbackToken(r,cfg.callbackToken) {http.Error(w,"unauthorized",http.StatusUnauthorized);return}
	r.Body=http.MaxBytesReader(w,r.Body,128<<10)
	var payload b2cResultPayload
	if err:=json.NewDecoder(r.Body).Decode(&payload);err!=nil {http.Error(w,"bad callback",http.StatusBadRequest);return}
	res:=payload.Result
	if res.OriginatorConversationID=="" {http.Error(w,"missing originator ID",http.StatusBadRequest);return}
	params:=map[string]string{}
	for _,p:=range res.ResultParameters.Items { params[p.Key]=callbackValueString(p.Value) }
	ctx,cancel:=context.WithTimeout(r.Context(),5*time.Second);defer cancel()
	tx,err:=a.db.Begin(ctx);if err!=nil {http.Error(w,"database unavailable",http.StatusServiceUnavailable);return};defer tx.Rollback(ctx)
	var id,matchID,kind,status,phone,initiatedBy,conversationID string
	var amount int64
	err=tx.QueryRow(ctx,`SELECT id::text,match_id::text,kind,status,recipient_phone,amount_kes,initiated_by::text,COALESCE(conversation_id,'') FROM b2c_disbursements WHERE originator_conversation_id=$1 FOR UPDATE`,res.OriginatorConversationID).Scan(&id,&matchID,&kind,&status,&phone,&amount,&initiatedBy,&conversationID)
	if errors.Is(err,pgx.ErrNoRows) {http.Error(w,"unknown B2C request",http.StatusNotFound);return}
	if err!=nil {http.Error(w,"database error",http.StatusInternalServerError);return}
	if status=="success"||status=="failed" {writeJSON(w,http.StatusOK,map[string]string{"status":"already_processed"});return}
	if !b2cResultCanSettle(status) { http.Error(w,"B2C request is not in a callback-eligible state",http.StatusConflict); return }
	if conversationID!="" && res.ConversationID!="" && conversationID!=res.ConversationID { http.Error(w,"B2C callback conversation does not match the accepted request",http.StatusConflict); return }
	raw,_:=json.Marshal(payload)
	if res.ResultCode==0 {
		receipt:=params["TransactionReceipt"]
		actualAmount,parseErr:=strconv.ParseInt(params["TransactionAmount"],10,64)
		receiver:=strings.TrimSpace(strings.Split(params["ReceiverPartyPublicName"]," - ")[0])
		if receipt=="" && res.TransactionID!="" { receipt=res.TransactionID }
		if receiver=="" || receipt=="" || parseErr!=nil || actualAmount!=amount || receiver!=phone {
			http.Error(w,"B2C result does not match amount, recipient or receipt",http.StatusConflict);return
		}
		nextEscrow,event:="released","payment.released"
		if kind=="refund" {nextEscrow,event="refunded","payment.refunded"}
		tag,err:=tx.Exec(ctx,`UPDATE escrow SET status=$2,settled_at=now() WHERE match_id=$1::uuid AND status=$3`,matchID,nextEscrow,map[bool]string{true:"refund_pending",false:"payout_pending"}[kind=="refund"])
		if err!=nil || tag.RowsAffected()!=1 {http.Error(w,"escrow state conflict",http.StatusConflict);return}
		_,err=tx.Exec(ctx,`INSERT INTO settlement_audit(match_id,kind,amount_kes,recipient_phone,provider_reference,settled_by) VALUES($1::uuid,$2,$3,$4,$5,$6::uuid)`,matchID,kind,amount,phone,receipt,initiatedBy)
		if err!=nil {http.Error(w,"settlement audit conflict",http.StatusConflict);return}
		if err=emit(ctx,tx,event,map[string]any{"match_id":matchID,"amount_kes":amount,"reference":receipt});err!=nil {http.Error(w,"event failure",http.StatusInternalServerError);return}
		_,err=tx.Exec(ctx,`UPDATE b2c_disbursements SET status='success',conversation_id=COALESCE(NULLIF($2,''),conversation_id),transaction_id=$3,result_code=$4,result_description=$5,callback_payload=$6::jsonb,updated_at=now(),completed_at=now() WHERE id=$1::uuid`,id,res.ConversationID,res.TransactionID,res.ResultCode,res.ResultDesc,string(raw))
		if err!=nil {http.Error(w,"callback update failed",http.StatusInternalServerError);return}
	} else {
		_,err=tx.Exec(ctx,`UPDATE b2c_disbursements SET status='failed',conversation_id=COALESCE(NULLIF($2,''),conversation_id),result_code=$3,result_description=$4,callback_payload=$5::jsonb,updated_at=now(),completed_at=now() WHERE id=$1::uuid`,id,res.ConversationID,res.ResultCode,res.ResultDesc,string(raw))
		if err!=nil {http.Error(w,"callback update failed",http.StatusInternalServerError);return}
	}
	if err=tx.Commit(ctx);err!=nil {http.Error(w,"commit failed",http.StatusInternalServerError);return}
	writeJSON(w,http.StatusOK,map[string]string{"status":"processed"})
}

func (a *App) b2cTimeout(w http.ResponseWriter,r *http.Request) {
	d,ok:=a.pay.(*darajaPayments);if !ok {http.Error(w,"not found",http.StatusNotFound);return}
	cfg,err:=d.b2cConfig();if err!=nil {http.Error(w,"not configured",http.StatusServiceUnavailable);return}
	if !validCallbackToken(r,cfg.callbackToken) {http.Error(w,"unauthorized",http.StatusUnauthorized);return}
	r.Body=http.MaxBytesReader(w,r.Body,128<<10)
	var payload map[string]any
	if err:=json.NewDecoder(r.Body).Decode(&payload);err!=nil {http.Error(w,"bad callback",http.StatusBadRequest);return}
	raw,_:=json.Marshal(payload)
	originator:=findOriginator(payload)
	if originator=="" {http.Error(w,"missing originator ID",http.StatusBadRequest);return}
	ctx,cancel:=context.WithTimeout(r.Context(),5*time.Second);defer cancel()
	tag,err:=a.db.Exec(ctx,`UPDATE b2c_disbursements SET status='timed_out',callback_payload=$2::jsonb,updated_at=now() WHERE originator_conversation_id=$1 AND status IN ('submitting','accepted')`,originator,string(raw))
	if err!=nil {http.Error(w,"database error",http.StatusInternalServerError);return}
	if tag.RowsAffected()==0 {writeJSON(w,http.StatusOK,map[string]string{"status":"already_processed_or_unknown"});return}
	writeJSON(w,http.StatusOK,map[string]string{"status":"timed_out","message":"Do not retry until transaction status is reconciled."})
}

func validCallbackToken(r *http.Request, expected string) bool {
	provided:=r.URL.Query().Get("token")
	return len(expected)>=32 && len(provided)==len(expected) && subtle.ConstantTimeCompare([]byte(provided),[]byte(expected))==1
}

func findOriginator(v any) string {
	switch x:=v.(type) {
	case map[string]any:
		for k,val:=range x { if k=="OriginatorConversationID" {if s,ok:=val.(string);ok{return s}}; if s:=findOriginator(val);s!="" {return s} }
	case []any:
		for _,val:=range x {if s:=findOriginator(val);s!="" {return s}}
	}
	return ""
}
