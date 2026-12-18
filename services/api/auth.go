package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net"
	"strconv"
	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"
	"os"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

type authClaims struct { UserID string `json:"sub"`; Role string `json:"role"`; Exp int64 `json:"exp"` }
type authContextKey struct{}

func (a *App) signToken(claims authClaims) (string,error) {
	payload,err:=json.Marshal(claims);if err!=nil{return "",err}
	body:=base64.RawURLEncoding.EncodeToString(payload);mac:=hmac.New(sha256.New,a.authSecret);mac.Write([]byte(body))
	return body+"."+base64.RawURLEncoding.EncodeToString(mac.Sum(nil)),nil
}
func (a *App) verifyToken(token string)(authClaims,bool){
	var claims authClaims;parts:=strings.Split(token,".");if len(parts)!=2{return claims,false}
	mac:=hmac.New(sha256.New,a.authSecret);mac.Write([]byte(parts[0]))
	sig,err:=base64.RawURLEncoding.DecodeString(parts[1]);if err!=nil||!hmac.Equal(sig,mac.Sum(nil)){return claims,false}
	payload,err:=base64.RawURLEncoding.DecodeString(parts[0]);if err!=nil||json.Unmarshal(payload,&claims)!=nil{return claims,false}
	return claims,claims.UserID!=""&&claims.Exp>time.Now().Unix()
}
func (a *App) authenticate(next http.Handler)http.Handler{
	return http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
		header:=strings.TrimSpace(r.Header.Get("Authorization"))
		if !strings.HasPrefix(header,"Bearer "){writeJSON(w,http.StatusUnauthorized,map[string]string{"error":"authentication required"});return}
		claims,ok:=a.verifyToken(strings.TrimSpace(strings.TrimPrefix(header,"Bearer ")))
		if !ok{writeJSON(w,http.StatusUnauthorized,map[string]string{"error":"invalid or expired token"});return}
		var active bool
		var role string
		if err:=a.db.QueryRow(r.Context(),`SELECT active, role FROM users WHERE id=$1::uuid`,claims.UserID).Scan(&active,&role);err!=nil||!active{writeJSON(w,http.StatusUnauthorized,map[string]string{"error":"account unavailable"});return}
		// The database is authoritative: role changes take effect immediately.
		claims.Role=role
		next.ServeHTTP(w,r.WithContext(context.WithValue(r.Context(),authContextKey{},claims)))
	})
}
func currentClaims(r *http.Request)authClaims{claims,_:=r.Context().Value(authContextKey{}).(authClaims);return claims}

// Action-level role checks are paired with profile ownership predicates in handlers.go.
func authorize(next http.Handler)http.Handler{
	return http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
		role:=currentClaims(r).Role
		path:=r.URL.Path
		if strings.HasPrefix(path,"/api/settlements") && role!="admin" {
			writeJSON(w,http.StatusForbidden,map[string]string{"error":"administrator access required"})
			return
		}
		if r.Method!="POST"{next.ServeHTTP(w,r);return}
		allowed:=true
		switch{
		case path=="/api/lots"||strings.HasSuffix(path,"/store"):allowed=role=="farmer"||role=="admin"
		case path=="/api/orders":allowed=role=="buyer"||role=="admin"
		case path=="/api/transporters"||strings.Contains(path,"/location"):allowed=role=="transporter"||role=="admin"
		case strings.Contains(path,"/matches/")&&(strings.HasSuffix(path,"/accept")||strings.HasSuffix(path,"/pickup")):allowed=role=="transporter"||role=="admin"
		case strings.Contains(path,"/matches/")&&strings.HasSuffix(path,"/deliver"):allowed=role=="buyer"||role=="admin"
		case strings.Contains(path,"/matches/")&&strings.HasSuffix(path,"/decline"):allowed=role=="buyer"||role=="transporter"||role=="admin"
		}
		if !allowed{writeJSON(w,http.StatusForbidden,map[string]string{"error":"your account role cannot perform this action"});return};next.ServeHTTP(w,r)
	})
}
func (a *App) secureRoutes()http.Handler{
	inner:=a.routes();mux:=http.NewServeMux()
	mux.HandleFunc("POST /api/payments/mpesa/callback",a.mpesaCallback)
	mux.HandleFunc("POST /api/payments/mpesa/b2c/result",a.b2cResult)
	mux.HandleFunc("POST /api/payments/mpesa/b2c/timeout",a.b2cTimeout)
	mux.HandleFunc("POST /api/payments/mpesa/b2c/status/result",a.b2cStatusResult)
	mux.HandleFunc("POST /api/payments/mpesa/b2c/status/timeout",a.b2cStatusTimeout)
	mux.Handle("POST /api/auth/register",authRateLimit(a.rdb,"register",5,time.Hour,http.HandlerFunc(a.register)))
	mux.Handle("POST /api/auth/login",authRateLimit(a.rdb,"login",10,15*time.Minute,http.HandlerFunc(a.login)))
	mux.Handle("/api/",a.authenticate(authorize(inner)));mux.Handle("/healthz",inner);mux.Handle("/readyz",inner);mux.Handle("/ussd",inner)
	return cors(mux)
}

// authRateLimit limits attempts by the direct client address. Forwarded headers
// are not trusted here because clients can spoof them without a proxy allow-list.
func authRateLimit(rdb *redis.Client, action string, limit int64, window time.Duration, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
		ctx,cancel:=context.WithTimeout(r.Context(),2*time.Second);defer cancel()
		host,_,splitErr:=net.SplitHostPort(r.RemoteAddr);if splitErr!=nil{host=r.RemoteAddr}
		key:="auth:rate:"+action+":"+host
		count,err:=rdb.Incr(ctx,key).Result()
		if err!=nil{writeJSON(w,http.StatusServiceUnavailable,map[string]string{"error":"authentication temporarily unavailable"});return}
		if count==1{if err:=rdb.Expire(ctx,key,window).Err();err!=nil{_ = rdb.Del(context.Background(),key).Err();writeJSON(w,http.StatusServiceUnavailable,map[string]string{"error":"authentication temporarily unavailable"});return}}
		if count>limit{w.Header().Set("Retry-After",strconv.Itoa(int(window.Seconds())));writeJSON(w,http.StatusTooManyRequests,map[string]string{"error":"too many authentication attempts; try again later"});return}
		next.ServeHTTP(w,r)
	})
}
func (a *App) register(w http.ResponseWriter,r *http.Request){
	var in struct{Name string `json:"name"`;Phone string `json:"phone"`;Email string `json:"email"`;Password string `json:"password"`;Role string `json:"role"`}
	if err:=readJSON(r,&in);err!=nil{fail(w,err);return}
	in.Name=strings.TrimSpace(in.Name);in.Phone=strings.TrimSpace(in.Phone);in.Email=strings.ToLower(strings.TrimSpace(in.Email));in.Role=strings.TrimSpace(in.Role)
	if in.Name==""||in.Phone==""||len(in.Password)<10{fail(w,badInput("name, phone and a password of at least 10 characters are required"));return}
	if in.Role!="farmer"&&in.Role!="buyer"&&in.Role!="transporter"{fail(w,badInput("role must be farmer, buyer or transporter"));return}
	hash,err:=bcrypt.GenerateFromPassword([]byte(in.Password),bcrypt.DefaultCost);if err!=nil{fail(w,err);return}
	var id string
	err=a.db.QueryRow(r.Context(),`INSERT INTO users(name,phone,email,password_hash,role) VALUES($1,$2,NULLIF($3,''),$4,$5) RETURNING id::text`,in.Name,in.Phone,in.Email,string(hash),in.Role).Scan(&id)
	if err!=nil{if strings.Contains(err.Error(),"duplicate key"){conflict(w,"an account with that phone or email already exists");return};fail(w,err);return}
	token,err:=a.signToken(authClaims{UserID:id,Role:in.Role,Exp:time.Now().Add(24*time.Hour).Unix()});if err!=nil{fail(w,err);return}
	writeJSON(w,http.StatusCreated,map[string]any{"token":token,"token_type":"Bearer","expires_in":86400,"user":map[string]string{"id":id,"name":in.Name,"phone":in.Phone,"email":in.Email,"role":in.Role}})
}
func (a *App) login(w http.ResponseWriter,r *http.Request){
	var in struct{Identifier string `json:"identifier"`;Password string `json:"password"`}
	if err:=readJSON(r,&in);err!=nil{fail(w,err);return}
	identifier:=strings.TrimSpace(in.Identifier);if identifier==""||in.Password==""{fail(w,badInput("identifier and password are required"));return}
	var id,name,phone,email,role,hash string
	err:=a.db.QueryRow(r.Context(),`SELECT id::text,name,phone,COALESCE(email,''),role,password_hash FROM users WHERE (phone=$1 OR email=LOWER($1)) AND active=true LIMIT 1`,identifier).Scan(&id,&name,&phone,&email,&role,&hash)
	if err!=nil||bcrypt.CompareHashAndPassword([]byte(hash),[]byte(in.Password))!=nil{writeJSON(w,http.StatusUnauthorized,map[string]string{"error":"invalid credentials"});return}
	token,err:=a.signToken(authClaims{UserID:id,Role:role,Exp:time.Now().Add(24*time.Hour).Unix()});if err!=nil{fail(w,err);return}
	writeJSON(w,http.StatusOK,map[string]any{"token":token,"token_type":"Bearer","expires_in":86400,"user":map[string]string{"id":id,"name":name,"phone":phone,"email":email,"role":role}})
}
func (a *App) ensureAdmin(ctx context.Context)error{
	email:=strings.ToLower(strings.TrimSpace(os.Getenv("ADMIN_EMAIL")));phone:=strings.TrimSpace(os.Getenv("ADMIN_PHONE"));password:=os.Getenv("ADMIN_PASSWORD")
	if email==""&&phone==""&&password==""{return nil}
	if email==""||phone==""||len(password)<12{return badInput("set ADMIN_EMAIL, ADMIN_PHONE and ADMIN_PASSWORD (at least 12 characters) together")}
	var existingRole string
	err:=a.db.QueryRow(ctx,`SELECT role FROM users WHERE email=$1 OR phone=$2 LIMIT 1`,email,phone).Scan(&existingRole)
	if err==nil {
		if existingRole!="admin" { return badInput("configured administrator email or phone is already registered to a non-admin account") }
		return nil
	}
	if err!=pgx.ErrNoRows { return err }
	hash,err:=bcrypt.GenerateFromPassword([]byte(password),bcrypt.DefaultCost);if err!=nil{return err}
	_,err=a.db.Exec(ctx,`INSERT INTO users(name,phone,email,password_hash,role) VALUES($1,$2,$3,$4,'admin')`,env("ADMIN_NAME","SokoLink Administrator"),phone,email,string(hash))
	return err
}
func newAuthSecret()([]byte,error){
	secret:=os.Getenv("AUTH_SECRET")
	if secret!=""{if len(secret)<32{return nil,badInput("AUTH_SECRET must contain at least 32 characters")};return []byte(secret),nil}
	if os.Getenv("RENDER")=="true"||os.Getenv("GO_ENV")=="production"{return nil,badInput("AUTH_SECRET is required in production")}
	return []byte("sokolink-local-development-secret-change-me"),nil
}
