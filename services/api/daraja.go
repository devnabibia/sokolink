package main

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)
var ErrPayoutPending = errors.New("payment collected; payout requires configured B2C settlement")

type darajaPayments struct {
	db *pgxpool.Pool
	client *http.Client
	baseURL, consumerKey, consumerSecret, shortcode, passkey, callbackToken, callbackURL string
	mu sync.Mutex
	token string
	tokenExpiry time.Time
}

func newDarajaPayments(db *pgxpool.Pool) Payments {
	envName := strings.ToLower(strings.TrimSpace(env("MPESA_ENV","sandbox")))
	base := "https://sandbox.safaricom.co.ke"
	if envName == "production" { base = "https://api.safaricom.co.ke" }
	return &darajaPayments{
		db:db, client:&http.Client{Timeout:15*time.Second}, baseURL:base,
		consumerKey:os.Getenv("MPESA_CONSUMER_KEY"), consumerSecret:os.Getenv("MPESA_CONSUMER_SECRET"),
		shortcode:env("MPESA_SHORTCODE","174379"), passkey:os.Getenv("MPESA_PASSKEY"),
		callbackToken:os.Getenv("MPESA_CALLBACK_TOKEN"), callbackURL:os.Getenv("MPESA_CALLBACK_URL"),
	}
}

func (d *darajaPayments) ready() error {
	if d.consumerKey=="" || d.consumerSecret=="" || d.passkey=="" || d.callbackToken=="" || d.callbackURL=="" {
		return errors.New("Daraja is not configured: set MPESA_CONSUMER_KEY, MPESA_CONSUMER_SECRET, MPESA_PASSKEY, MPESA_CALLBACK_TOKEN and MPESA_CALLBACK_URL")
	}
	if len(d.callbackToken)<32 { return errors.New("MPESA_CALLBACK_TOKEN must be at least 32 characters") }
	u,err:=url.Parse(d.callbackURL); if err!=nil || u.Scheme!="https" || u.Host=="" { return errors.New("MPESA_CALLBACK_URL must be a public HTTPS URL") }
	return nil
}

func (d *darajaPayments) accessToken(ctx context.Context)(string,error) {
	d.mu.Lock(); defer d.mu.Unlock()
	if d.token!="" && time.Now().Before(d.tokenExpiry.Add(-60*time.Second)) { return d.token,nil }
	req,err:=http.NewRequestWithContext(ctx,http.MethodGet,d.baseURL+"/oauth/v1/generate?grant_type=client_credentials",nil); if err!=nil{return "",err}
	req.SetBasicAuth(d.consumerKey,d.consumerSecret)
	resp,err:=d.client.Do(req); if err!=nil{return "",err}; defer resp.Body.Close()
	if resp.StatusCode!=http.StatusOK{return "",fmt.Errorf("Daraja OAuth returned HTTP %d",resp.StatusCode)}
	var out struct{ AccessToken string `json:"access_token"`; ExpiresIn string `json:"expires_in"` }
	if err:=json.NewDecoder(resp.Body).Decode(&out);err!=nil{return "",err}
	seconds,_:=strconv.Atoi(out.ExpiresIn); if out.AccessToken=="" {return "",errors.New("Daraja OAuth response did not include an access token")}
	if seconds<=0 {seconds=3500}; d.token=out.AccessToken;d.tokenExpiry=time.Now().Add(time.Duration(seconds)*time.Second)
	return d.token,nil
}

func normalizeKEPhone(phone string)(string,error){
	p:=strings.TrimSpace(phone);p=strings.NewReplacer("+","","-",""," ","","(","",")","").Replace(p)
	if strings.HasPrefix(p,"0"){p="254"+p[1:]} else if strings.HasPrefix(p,"7")||strings.HasPrefix(p,"1"){p="254"+p}
	if len(p)!=12 || (!strings.HasPrefix(p,"2547") && !strings.HasPrefix(p,"2541")) {return "",errors.New("buyer phone must be a Kenyan mobile number")}
	for _,r:=range p {if r<'0'||r>'9'{return "",errors.New("buyer phone must contain digits only")}}
	return p,nil
}

func (d *darajaPayments) Hold(ctx context.Context, matchID string, amountKES float64) error {
	if err:=d.ready();err!=nil{return err}
	if amountKES<1 || amountKES>150000 {return errors.New("STK amount must be between KES 1 and KES 150,000")}
	var phone string
	if err:=d.db.QueryRow(ctx,`SELECT b.phone FROM matches m JOIN orders o ON o.id=m.order_id JOIN buyers b ON b.id=o.buyer_id WHERE m.id=$1::uuid`,matchID).Scan(&phone);err!=nil{return err}
	phone,err:=normalizeKEPhone(phone);if err!=nil{return err}
	token,err:=d.accessToken(ctx);if err!=nil{return err}
	timestamp:=time.Now().Format("20060102150405")
	password:=base64.StdEncoding.EncodeToString([]byte(d.shortcode+d.passkey+timestamp))
	callback,err:=url.Parse(d.callbackURL);if err!=nil{return err}
	q:=callback.Query();q.Set("token",d.callbackToken);callback.RawQuery=q.Encode()
	payload:=map[string]any{
		"BusinessShortCode":d.shortcode,"Password":password,"Timestamp":timestamp,
		"TransactionType":"CustomerPayBillOnline","Amount":int64(amountKES+0.5),
		"PartyA":phone,"PartyB":d.shortcode,"PhoneNumber":phone,"CallBackURL":callback.String(),
		"AccountReference":"SOKO-"+strings.ReplaceAll(matchID,"-","")[:12],"TransactionDesc":"SokoLink produce order",
	}
	body,_:=json.Marshal(payload)
	req,err:=http.NewRequestWithContext(ctx,http.MethodPost,d.baseURL+"/mpesa/stkpush/v1/processrequest",bytes.NewReader(body));if err!=nil{return err}
	req.Header.Set("Authorization","Bearer "+token);req.Header.Set("Content-Type","application/json")
	resp,err:=d.client.Do(req);if err!=nil{return err};defer resp.Body.Close()
	if resp.StatusCode<200||resp.StatusCode>=300{return fmt.Errorf("Daraja STK request returned HTTP %d",resp.StatusCode)}
	var out struct{ MerchantRequestID string `json:"MerchantRequestID"`; CheckoutRequestID string `json:"CheckoutRequestID"`; ResponseCode string `json:"ResponseCode"`; ResponseDescription string `json:"ResponseDescription"`; CustomerMessage string `json:"CustomerMessage"` }
	if err:=json.NewDecoder(resp.Body).Decode(&out);err!=nil{return err}
	if out.ResponseCode!="0"||out.CheckoutRequestID==""{return fmt.Errorf("Daraja did not accept STK request: %s",out.ResponseDescription)}
	_,err=d.db.Exec(ctx,`INSERT INTO payment_transactions(match_id,provider,merchant_request_id,checkout_request_id,phone,amount_kes,status)
		VALUES($1::uuid,'daraja',$2,$3,$4,$5,'pending')`,matchID,out.MerchantRequestID,out.CheckoutRequestID,phone,int64(amountKES+0.5))
	return err
}

func (d *darajaPayments) Release(context.Context,string,float64)error{return ErrPayoutPending}
func (d *darajaPayments) Refund(context.Context,string,float64)error{return ErrPayoutPending}

type darajaCallback struct {
	Body struct { Callback struct {
		MerchantRequestID string `json:"MerchantRequestID"`
		CheckoutRequestID string `json:"CheckoutRequestID"`
		ResultCode int `json:"ResultCode"`
		ResultDesc string `json:"ResultDesc"`
		Metadata struct { Items []struct { Name string `json:"Name"`; Value any `json:"Value"` } `json:"Item"` } `json:"CallbackMetadata"`
	} `json:"stkCallback"` } `json:"Body"`
}

func (d *darajaPayments) callback(w http.ResponseWriter,r *http.Request){
	provided:=r.URL.Query().Get("token")
	if len(d.callbackToken)<32 || len(provided)!=len(d.callbackToken)||subtle.ConstantTimeCompare([]byte(provided),[]byte(d.callbackToken))!=1 {http.Error(w,"unauthorized",http.StatusUnauthorized);return}
	r.Body=http.MaxBytesReader(w,r.Body,64<<10)
	var payload darajaCallback
	if err:=json.NewDecoder(r.Body).Decode(&payload);err!=nil{http.Error(w,"bad callback",http.StatusBadRequest);return}
	cb:=payload.Body.Callback
	if cb.CheckoutRequestID==""||cb.MerchantRequestID==""{http.Error(w,"missing checkout identifiers",http.StatusBadRequest);return}
	ctx,cancel:=context.WithTimeout(r.Context(),5*time.Second);defer cancel()
	var matchID,expectedPhone,status,matchStatus,merchantRequestID string;var expectedAmount int64
	err:=d.db.QueryRow(ctx,`SELECT p.match_id::text,p.amount_kes,p.phone,p.status,m.status,p.merchant_request_id FROM payment_transactions p JOIN matches m ON m.id=p.match_id WHERE p.checkout_request_id=$1`,cb.CheckoutRequestID).Scan(&matchID,&expectedAmount,&expectedPhone,&status,&matchStatus,&merchantRequestID)
	if err!=nil {http.Error(w,"unknown checkout request",http.StatusNotFound);return}
	if cb.MerchantRequestID!=merchantRequestID {http.Error(w,"merchant request mismatch",http.StatusConflict);return}
	if status!="pending" {writeJSON(w,http.StatusOK,map[string]string{"status":"already_processed"});return}
	result:="failed";receipt:="";actualAmount:=int64(0);actualPhone:=""
	if cb.ResultCode==0 {
		for _,item:=range cb.Metadata.Items {
			switch item.Name {
			case "MpesaReceiptNumber": receipt=callbackValueString(item.Value)
			case "Amount": actualAmount,_=strconv.ParseInt(callbackValueString(item.Value),10,64)
			case "PhoneNumber": actualPhone=callbackValueString(item.Value)
			}
		}
		if receipt==""||actualAmount!=expectedAmount||actualPhone!=expectedPhone {http.Error(w,"payment callback details do not match request",http.StatusConflict);return}
		result="success"
	}
	tx,err:=d.db.Begin(ctx);if err!=nil{http.Error(w,"database unavailable",http.StatusServiceUnavailable);return};defer tx.Rollback(ctx)
	rawPayload,marshalErr:=json.Marshal(payload);if marshalErr!=nil{http.Error(w,"invalid callback payload",http.StatusBadRequest);return}
	tag,err:=tx.Exec(ctx,`UPDATE payment_transactions SET status=$2,mpesa_receipt=$3,result_code=$4,result_description=$5,callback_payload=$6::jsonb,updated_at=now()
		WHERE checkout_request_id=$1 AND status='pending'`,cb.CheckoutRequestID,result,receipt,cb.ResultCode,cb.ResultDesc,string(rawPayload))
	if err!=nil||tag.RowsAffected()==0 {http.Error(w,"could not record callback",http.StatusConflict);return}
	escrowStatus:="failed";event:="payment.failed"
	if result=="success" {
		escrowStatus="held";event="payment.held"
		if matchStatus!="accepted" { escrowStatus="refund_pending";event="payment.refund_required" }
	} else if matchStatus=="cancelled" { escrowStatus="cancelled" }
	tag,updateErr:=tx.Exec(ctx,`UPDATE escrow SET status=$2 WHERE match_id=$1::uuid AND status IN ('pending','cancelled')`,matchID,escrowStatus)
	if updateErr!=nil||tag.RowsAffected()==0 {http.Error(w,"could not update escrow",http.StatusConflict);return}
	if err=emit(ctx,tx,event,map[string]any{"match_id":matchID,"amount_kes":expectedAmount,"receipt":receipt});err!=nil{http.Error(w,"could not record event",http.StatusInternalServerError);return}
	if err=tx.Commit(ctx);err!=nil{http.Error(w,"could not commit callback",http.StatusInternalServerError);return}
	writeJSON(w,http.StatusOK,map[string]string{"status":result})
}


func (a *App) mpesaCallback(w http.ResponseWriter,r *http.Request) {
	p,ok:=a.pay.(*darajaPayments)
	if !ok {http.Error(w,"payments provider is not Daraja",http.StatusNotFound);return}
	p.callback(w,r)
}

func callbackValueString(v any) string {
	if n,ok:=v.(float64);ok { return strconv.FormatInt(int64(n),10) }
	return fmt.Sprint(v)
}
