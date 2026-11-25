package gateway

import (
	"context"
	"strings"
	"testing"

	"net/http"
	"net/http/httptest"
)

func TestWebhookSignatureFailsClosed(t *testing.T) {
	body := []byte(`{"event":"charge.success"}`)
	sig := SignCardWebhookHMAC256("secret", body)
	if !VerifyCardWebhookSignature("secret", body, sig) {
		t.Fatal("valid signature rejected")
	}
	if VerifyCardWebhookSignature("", body, sig) {
		t.Fatal("empty secret must reject every signature")
	}
	for _, bad := range []string{"", "not-hex", "sha256=deadbeef", "sha512=" + sig} {
		if VerifyCardWebhookSignature("secret", body, bad) {
			t.Fatalf("invalid signature %q accepted", bad)
		}
	}
}

func TestProviderResponseIsBounded(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(strings.Repeat("x", maxProviderResponseBytes+1)))
	}))
	defer srv.Close()

	air := NewAirtelMoney(AirtelConfig{BaseURL: srv.URL, Token: "t"})
	_, err := air.InitiateSTKPush(context.Background(), STKRequest{
		PaymentID: "p", MSISDN: "0712345678", AmountKES: 100,
	})
	if err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("expected oversized-response error, got %v", err)
	}
}

func TestErrorBodyIsTruncated(t *testing.T) {
	raw := []byte(strings.Repeat("S", maxErrorBodyBytes+100))
	out := errorBody(raw)
	if len(out) > maxErrorBodyBytes+len("...[truncated]") || !strings.HasSuffix(out, "...[truncated]") {
		t.Fatalf("errorBody did not truncate: len=%d", len(out))
	}
}
