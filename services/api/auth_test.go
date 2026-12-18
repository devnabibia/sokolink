package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestSignedTokenRoundTripAndExpiry(t *testing.T) {
	app:=&App{authSecret:[]byte("test-secret-that-is-long-enough-for-hmac")}
	claims:=authClaims{UserID:"user-123",Role:"farmer",Exp:time.Now().Add(time.Minute).Unix()}
	token,err:=app.signToken(claims);if err!=nil{t.Fatal(err)}
	got,ok:=app.verifyToken(token);if !ok||got.UserID!=claims.UserID||got.Role!=claims.Role{t.Fatalf("valid token rejected: %#v",got)}
	expired,err:=app.signToken(authClaims{UserID:"user-123",Role:"farmer",Exp:time.Now().Add(-time.Minute).Unix()});if err!=nil{t.Fatal(err)}
	if _,ok:=app.verifyToken(expired);ok{t.Fatal("expired token accepted")}
	if _,ok:=app.verifyToken(token+"x");ok{t.Fatal("tampered token accepted")}
}

func TestAuthorizeRejectsWrongRole(t *testing.T) {
	called:=false
	next:=http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){called=true;w.WriteHeader(http.StatusNoContent)})
	handler:=authorize(next)
	req:=httptest.NewRequest(http.MethodPost,"/api/orders",nil)
	req=req.WithContext(context.WithValue(req.Context(),authContextKey{},authClaims{UserID:"f1",Role:"farmer"}))
	rec:=httptest.NewRecorder();handler.ServeHTTP(rec,req)
	if rec.Code!=http.StatusForbidden{t.Fatalf("status=%d want=%d",rec.Code,http.StatusForbidden)}
	if called{t.Fatal("handler ran for a disallowed role")}
}

func TestAuthorizeAllowsBuyerToPostOrder(t *testing.T) {
	called:=false
	next:=http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){called=true;w.WriteHeader(http.StatusNoContent)})
	req:=httptest.NewRequest(http.MethodPost,"/api/orders",nil)
	req=req.WithContext(context.WithValue(req.Context(),authContextKey{},authClaims{UserID:"b1",Role:"buyer"}))
	rec:=httptest.NewRecorder();authorize(next).ServeHTTP(rec,req)
	if rec.Code!=http.StatusNoContent||!called{t.Fatalf("buyer order request blocked: status=%d",rec.Code)}
}
