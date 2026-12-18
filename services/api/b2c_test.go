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

func TestExtractB2CStatusEvidence(t *testing.T) {
	payload := map[string]any{"Result": map[string]any{
		"ResultCode": float64(0),
		"ResultParameters": map[string]any{"ResultParameter": []any{
			map[string]any{"Key":"TransactionStatus","Value":"Completed"},
			map[string]any{"Key":"ReceiptNo","Value":"QAB12CD34"},
			map[string]any{"Key":"Amount","Value":float64(1250)},
		}},
	}}
	status, receipt, amount := extractB2CStatusEvidence(payload)
	if status != "Completed" || receipt != "QAB12CD34" || amount != 1250 {
		t.Fatalf("unexpected status evidence: %q %q %d", status, receipt, amount)
	}
}

func TestExtractB2CStatusEvidenceRejectsNonzeroResult(t *testing.T) {
	payload := map[string]any{"Result": map[string]any{
		"ResultCode": float64(1),
		"ResultParameters": map[string]any{"ResultParameter": []any{
			map[string]any{"Key":"TransactionStatus","Value":"Completed"},
			map[string]any{"Key":"ReceiptNo","Value":"QAB12CD34"},
		}},
	}}
	status, receipt, amount := extractB2CStatusEvidence(payload)
	if status != "" || receipt != "" || amount != 0 {
		t.Fatalf("accepted evidence from failed query: %q %q %d", status, receipt, amount)
	}
}

func TestParseB2CStatusAmount(t *testing.T) {
	tests := []struct {
		name string
		value any
		want int64
	}{
		{name: "integer JSON number", value: float64(1250), want: 1250},
		{name: "integer string", value: "1250", want: 1250},
		{name: "decimal whole shillings", value: "1250.00", want: 1250},
		{name: "fractional amount rejected", value: "1250.50", want: 0},
		{name: "negative amount rejected", value: float64(-1), want: 0},
		{name: "invalid amount rejected", value: "not-a-number", want: 0},
		{name: "unexpected type rejected", value: true, want: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := parseB2CStatusAmount(tt.value); got != tt.want {
				t.Fatalf("parseB2CStatusAmount(%v) = %d, want %d", tt.value, got, tt.want)
			}
		})
	}
}

func TestExtractB2CStatusEvidenceRejectsFractionalAmount(t *testing.T) {
	payload := map[string]any{"Result": map[string]any{
		"ResultCode": float64(0),
		"ResultParameters": map[string]any{"ResultParameter": []any{
			map[string]any{"Key": "TransactionStatus", "Value": "Completed"},
			map[string]any{"Key": "ReceiptNo", "Value": "QAB12CD34"},
			map[string]any{"Key": "Amount", "Value": "1250.50"},
		}},
	}}
	status, receipt, amount := extractB2CStatusEvidence(payload)
	if status != "Completed" || receipt != "QAB12CD34" || amount != 0 {
		t.Fatalf("fractional amount was not rejected: %q %q %d", status, receipt, amount)
	}
}

func TestB2CResultCanSettle(t *testing.T) {
	tests := []struct { status string; want bool }{
		{"submitting", true}, {"accepted", true}, {"submission_unknown", true}, {"timed_out", true},
		{"rejected", false}, {"success", false}, {"failed", false}, {"", false},
	}
	for _, tt := range tests {
		t.Run(tt.status, func(t *testing.T) {
			if got := b2cResultCanSettle(tt.status); got != tt.want {
				t.Fatalf("b2cResultCanSettle(%q) = %v, want %v", tt.status, got, tt.want)
			}
		})
	}
}
