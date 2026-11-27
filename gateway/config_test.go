package gateway

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestConfigsFailFastInsteadOfDefaultingToSandbox(t *testing.T) {
	if err := (MpesaConfig{}).Validate(); err == nil {
		t.Error("empty M-Pesa BaseURL must not silently become the sandbox")
	}
	if err := (MpesaConfig{BaseURL: "sandbox.safaricom.co.ke", ConsumerKey: "k", ConsumerSecret: "s", ShortCode: "174379"}).Validate(); err == nil {
		t.Error("URL without scheme must be rejected")
	}
	if err := (MpesaConfig{BaseURL: "https://api.safaricom.co.ke", ConsumerKey: "k", ConsumerSecret: "s", ShortCode: "174379"}).Validate(); err != nil {
		t.Errorf("valid M-Pesa config rejected: %v", err)
	}
	if err := (AirtelConfig{}).Validate(); err == nil {
		t.Error("empty Airtel endpoint must be rejected")
	}
	if err := (CardConfig{}).Validate(); err == nil {
		t.Error("empty card endpoint must be rejected")
	}
	// Constructors stay infallible for offline use; validation is explicit.
	if g := NewMpesaDaraja(MpesaConfig{}); g == nil {
		t.Error("constructor should remain usable for offline operations")
	}
}

func TestDarajaOAuthHonorsExpiresIn(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"access_token":"tok","expires_in":180}`))
	}))
	defer srv.Close()
	m := NewMpesaDaraja(MpesaConfig{BaseURL: srv.URL, ConsumerKey: "k", ConsumerSecret: "s", ShortCode: "1"})
	tok, err := m.getOAuthToken(context.Background())
	if err != nil || tok != "tok" {
		t.Fatalf("getOAuthToken: %q %v", tok, err)
	}
	remaining := time.Until(m.tokExpires)
	if remaining < 100*time.Second || remaining > 125*time.Second {
		t.Fatalf("expires_in=180 should renew after ~120s, got %v", remaining)
	}
}
