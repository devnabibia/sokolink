package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/redis/go-redis/v9"
)

type badInput string

func (e badInput) Error() string { return string(e) }

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func readJSON(r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20))
	if err := dec.Decode(v); err != nil {
		return badInput("invalid JSON body")
	}
	return nil
}

// fail maps errors to HTTP statuses.
func fail(w http.ResponseWriter, err error) {
	var bi badInput
	var pg *pgconn.PgError
	switch {
	case errors.As(err, &bi):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": bi.Error()})
	case errors.Is(err, pgx.ErrNoRows):
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
	case errors.As(err, &pg) && pg.Code == "22P02":
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "malformed id"})
	default:
		log.Printf("internal error: %v", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal error"})
	}
}

func conflict(w http.ResponseWriter, msg string) {
	writeJSON(w, http.StatusConflict, map[string]string{"error": msg})
}

// queryJSON runs a query and returns rows as maps. Queries must cast uuid and numeric
// columns (id::text, x::float8) so they serialise cleanly.
func (a *App) queryJSON(ctx context.Context, sql string, args ...any) ([]map[string]any, error) {
	rows, err := a.db.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols := rows.FieldDescriptions()
	out := []map[string]any{}
	for rows.Next() {
		vals, err := rows.Values()
		if err != nil {
			return nil, err
		}
		m := make(map[string]any, len(vals))
		for i, v := range vals {
			m[cols[i].Name] = v
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (a *App) listJSON(sql string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rows, err := a.queryJSON(r.Context(), sql)
		if err != nil {
			fail(w, err)
			return
		}
		writeJSON(w, http.StatusOK, rows)
	}
}

// ---- middleware ----

func cors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, Idempotency-Key")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

type recorder struct {
	http.ResponseWriter
	status int
	buf    bytes.Buffer
}

func (r *recorder) WriteHeader(code int) { r.status = code; r.ResponseWriter.WriteHeader(code) }
func (r *recorder) Write(b []byte) (int, error) {
	r.buf.Write(b)
	return r.ResponseWriter.Write(b)
}

// idempotency replays the stored response when a POST repeats an Idempotency-Key.
// SMS/USSD gateways and flaky mobile networks retry, so creates must be safe to repeat.
// (A concurrent first-use race is possible; a SETNX lock would close it.)
func idempotency(rdb *redis.Client, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Header.Get("Idempotency-Key")
		if r.Method != http.MethodPost || key == "" {
			next.ServeHTTP(w, r)
			return
		}
		rkey := "idem:" + r.URL.Path + ":" + key
		if cached, err := rdb.Get(r.Context(), rkey).Bytes(); err == nil {
			var c struct {
				Status int             `json:"status"`
				Body   json.RawMessage `json:"body"`
			}
			if json.Unmarshal(cached, &c) == nil {
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("Idempotent-Replay", "true")
				w.WriteHeader(c.Status)
				w.Write(c.Body)
				return
			}
		}
		rec := &recorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		if rec.status < 500 && json.Valid(rec.buf.Bytes()) {
			b, _ := json.Marshal(map[string]any{"status": rec.status, "body": json.RawMessage(rec.buf.Bytes())})
			rdb.Set(context.Background(), rkey, b, 24*time.Hour)
		}
	})
}
