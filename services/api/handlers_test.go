package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHealthzIsDependencyFree(t *testing.T) {
	app := &App{}
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rec := httptest.NewRecorder()

	app.routes().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusOK)
	}
	if got := rec.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", got)
	}
	if got, want := rec.Body.String(), "{\"status\":\"alive\"}\n"; got != want {
		t.Fatalf("body = %q, want %q", got, want)
	}
}
