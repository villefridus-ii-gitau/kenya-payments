package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/villefridus-ii-gitau/kenya-payments/api"
	"github.com/villefridus-ii-gitau/kenya-payments/engine"
	"github.com/villefridus-ii-gitau/kenya-payments/gateway"
	"github.com/villefridus-ii-gitau/kenya-payments/payments"
	"github.com/villefridus-ii-gitau/kenya-payments/routes"
)

func TestRequestBodyLimit(t *testing.T) {
	hub, err := payments.New(payments.Config{AllowUnauthenticatedMutations: true, AutoMigrate: true})
	if err != nil {
		t.Fatal(err)
	}
	defer hub.Close()
	h := api.NewServerWithOptions(hub, api.ServerOptions{MaxRequestBodyBytes: 128})

	big := `{"tenant_id":"` + strings.Repeat("x", 256) + `"}`
	req := httptest.NewRequest(http.MethodPost, routes.PathPaymentsSTK, strings.NewReader(big))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestSecurityHeadersAndMiddleware(t *testing.T) {
	hub, err := payments.New(payments.Config{AllowUnauthenticatedMutations: true, AutoMigrate: true})
	if err != nil {
		t.Fatal(err)
	}
	defer hub.Close()

	called := false
	h := api.NewServerWithOptions(hub, api.ServerOptions{Middleware: func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			called = true
			next.ServeHTTP(w, r)
		})
	}})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, routes.PathHealth, nil))
	if !called || rec.Code != http.StatusOK {
		t.Fatalf("middleware called=%v status=%d", called, rec.Code)
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("missing security headers: %v", rec.Header())
	}
	if strings.Contains(rec.Body.String(), "\n  ") {
		t.Fatalf("response should be compact JSON, got %q", rec.Body.String())
	}
}

func TestCardWebhookFailsClosedWhenUnconfigured(t *testing.T) {
	hub, err := payments.New(payments.Config{AllowUnauthenticatedMutations: true, AutoMigrate: true})
	if err != nil {
		t.Fatal(err)
	}
	defer hub.Close()
	h := api.NewServer(hub)
	body := []byte(`{"event":"charge.success"}`)
	req := httptest.NewRequest(http.MethodPost, routes.PathWebhookCard, bytes.NewReader(body))
	req.Header.Set("X-Paystack-Signature", gateway.SignCardWebhookHMAC256("any", body))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 with no configured secret, got %d", rec.Code)
	}
}

func TestMpesaWebhookAuthentication(t *testing.T) {
	ctx := context.Background()
	const secret = "mpesa_webhook_secret"
	hub, err := payments.New(payments.Config{AllowUnauthenticatedMutations: true, AutoMigrate: true, MpesaWebhookSecret: secret})
	if err != nil {
		t.Fatal(err)
	}
	defer hub.Close()
	h := api.NewServer(hub)

	pi, err := hub.Engine.InitiateSTKPush(ctx, engine.STKPushRequest{
		TenantID: "wh-sec", OrderReference: "ORD-WH", Phone: "0712345678", AmountCents: 10000,
	})
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]any{"Body": map[string]any{"stkCallback": map[string]any{
		"CheckoutRequestID": pi.CheckoutRequestID, "ResultCode": 0,
		"CallbackMetadata": map[string]any{"Item": []map[string]any{{"Name": "Amount", "Value": 100}, {"Name": "MpesaReceiptNumber", "Value": "WHSEC1"}}},
	}}})

	post := func(setup func(*http.Request)) int {
		req := httptest.NewRequest(http.MethodPost, routes.PathWebhookMpesaSTK, bytes.NewReader(body))
		if setup != nil {
			setup(req)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}

	if code := post(nil); code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without credentials, got %d", code)
	}
	if code := post(func(r *http.Request) { r.Header.Set("X-KP-Webhook-Token", "wrong") }); code != http.StatusUnauthorized {
		t.Fatalf("expected 401 with bad token, got %d", code)
	}
	if code := post(func(r *http.Request) { r.Header.Set("X-KP-Webhook-Token", secret) }); code != http.StatusOK {
		t.Fatalf("expected 200 with valid token, got %d", code)
	}
	if code := post(func(r *http.Request) {
		r.Header.Set("X-KP-Webhook-Signature", gateway.SignCardWebhookHMAC256(secret, body))
	}); code != http.StatusOK {
		t.Fatalf("expected 200 with valid HMAC, got %d", code)
	}
}
