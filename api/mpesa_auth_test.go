package api_test

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/villefridus-ii-gitau/kenya-payments/api"
	"github.com/villefridus-ii-gitau/kenya-payments/payments"
	"github.com/villefridus-ii-gitau/kenya-payments/routes"
)

func TestMpesaWebhooksFailClosedByDefault(t *testing.T) {
	body := []byte(`{"Body":{"stkCallback":{"CheckoutRequestID":"ws_CO_missing","ResultCode":1}}}`)
	post := func(h http.Handler, token string) int {
		req := httptest.NewRequest(http.MethodPost, routes.PathWebhookMpesaSTK, bytes.NewReader(body))
		if token != "" {
			req.Header.Set("X-KP-Webhook-Token", token)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}

	defaultHub, err := payments.New(payments.Config{AllowUnauthenticatedMutations: true, AutoMigrate: true})
	if err != nil {
		t.Fatal(err)
	}
	defer defaultHub.Close()
	if code := post(api.NewServer(defaultHub), ""); code != http.StatusServiceUnavailable {
		t.Fatalf("unconfigured M-Pesa webhook returned %d, want 503", code)
	}

	secretHub, err := payments.New(payments.Config{AllowUnauthenticatedMutations: true, AutoMigrate: true, MpesaWebhookSecret: "wh-sec"})
	if err != nil {
		t.Fatal(err)
	}
	defer secretHub.Close()
	if code := post(api.NewServer(secretHub), ""); code != http.StatusUnauthorized {
		t.Fatalf("unsigned webhook with configured secret returned %d, want 401", code)
	}
	if code := post(api.NewServer(secretHub), "wh-sec"); code != http.StatusBadRequest {
		t.Fatalf("authenticated unknown checkout should reach the engine, got %d", code)
	}

	devHub, err := payments.New(payments.Config{AllowUnauthenticatedMutations: true, AutoMigrate: true, AllowUnauthenticatedWebhooks: true})
	if err != nil {
		t.Fatal(err)
	}
	defer devHub.Close()
	if code := post(api.NewServer(devHub), ""); code != http.StatusBadRequest {
		t.Fatalf("explicit dev opt-out should reach the engine, got %d", code)
	}
}
