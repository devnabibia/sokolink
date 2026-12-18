package main

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNewOriginatorID(t *testing.T) {
	id, err := newOriginatorID()
	if err != nil { t.Fatal(err) }
	if len(id) != 18 { t.Fatalf("originator ID length = %d, want 18", len(id)) }
	if id != strings.ToUpper(id) { t.Fatalf("originator ID must be uppercase: %q", id) }
}

func TestCallbackWithToken(t *testing.T) {
	got := callbackWithToken("https://example.test/callback?source=soko", "a-long-random-secret")
	if !strings.Contains(got, "source=soko") || !strings.Contains(got, "token=a-long-random-secret") {
		t.Fatalf("callback URL did not preserve query and add token: %s", got)
	}
}

func TestValidCallbackToken(t *testing.T) {
	const token = "0123456789abcdef0123456789abcdef"
	req := httptest.NewRequest("POST", "/callback?token="+token, nil)
	if !validCallbackToken(req, token) { t.Fatal("expected valid callback token") }
	req = httptest.NewRequest("POST", "/callback?token=wrong", nil)
	if validCallbackToken(req, token) { t.Fatal("accepted invalid callback token") }
}

func TestFindOriginator(t *testing.T) {
	payload := map[string]any{"Result": map[string]any{"OriginatorConversationID":"ABC123"}}
	if got := findOriginator(payload); got != "ABC123" { t.Fatalf("got %q", got) }
}
