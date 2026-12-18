// SokoLink API: channels (REST + USSD), lots, orders, dispatch transitions, escrow, storage.
package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"strings"
	"os/signal"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/nats-io/nats.go"
	"github.com/redis/go-redis/v9"
)

type App struct {
	db *pgxpool.Pool
	rdb *redis.Client
	js nats.JetStreamContext
	pay Payments
	authSecret []byte
}
func env(key,fallback string)string{if v:=os.Getenv(key);v!=""{return v};return fallback}

func main(){
	ctx,stop:=signal.NotifyContext(context.Background(),os.Interrupt,syscall.SIGTERM);defer stop()
	authSecret,err:=newAuthSecret();if err!=nil{log.Fatalf("authentication configuration: %v",err)}
	db,err:=pgxpool.New(ctx,env("DATABASE_URL","postgres://soko:soko@localhost:5432/sokolink"));if err!=nil{log.Fatalf("postgres: %v",err)};defer db.Close()
	if err:=db.Ping(ctx);err!=nil{log.Fatalf("postgres connection: %v",err)}
	rdb:=redis.NewClient(&redis.Options{Addr:env("REDIS_ADDR","localhost:6379")});defer rdb.Close()
	nc,err:=nats.Connect(env("NATS_URL",nats.DefaultURL),nats.MaxReconnects(-1));if err!=nil{log.Fatalf("nats: %v",err)};defer nc.Drain()
	js,err:=nc.JetStream();if err!=nil{log.Fatalf("jetstream: %v",err)}
	_,err=js.AddStream(&nats.StreamConfig{Name:"SOKO",Subjects:[]string{"lot.>","order.>","match.>","delivery.>","storage.>","payment.>","pickup.>"},MaxAge:30*24*time.Hour})
	if err!=nil{log.Fatalf("stream: %v",err)}
	var payments Payments = mockPayments{}
	provider:=strings.ToLower(env("PAYMENTS_PROVIDER","mock"))
	if provider=="daraja" { payments=newDarajaPayments(db) } else if provider!="mock" { log.Fatalf("unsupported PAYMENTS_PROVIDER: %s",provider) }
	if (os.Getenv("RENDER")=="true"||os.Getenv("GO_ENV")=="production") && provider=="mock" { log.Fatal("PAYMENTS_PROVIDER=daraja is required in production; mock payments are disabled") }
	app:=&App{db:db,rdb:rdb,js:js,pay:payments,authSecret:authSecret}
	if err:=app.ensureAdmin(ctx);err!=nil{log.Fatalf("admin bootstrap: %v",err)}
	go app.relayOutbox(ctx)
	if err:=app.consumeEvents(ctx);err!=nil{log.Fatalf("event consumer: %v",err)}
	app.warmGeoIndex(ctx)
	srv:=&http.Server{Addr:":"+env("PORT","8080"),Handler:app.secureRoutes(),ReadHeaderTimeout:5*time.Second}
	go func(){<-ctx.Done();shutdown,cancel:=context.WithTimeout(context.Background(),5*time.Second);defer cancel();srv.Shutdown(shutdown)}()
	log.Printf("api listening on %s",srv.Addr)
	if err:=srv.ListenAndServe();err!=http.ErrServerClosed{log.Fatal(err)}
}
