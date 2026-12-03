package api_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/villefridus-ii-gitau/kenya-payments/api"
	"github.com/villefridus-ii-gitau/kenya-payments/gateway"
	"github.com/villefridus-ii-gitau/kenya-payments/payments"
)

func doJSON(t *testing.T, h http.Handler, method, target string, payload any) (int, map[string]any) {
	t.Helper()
	var buf bytes.Buffer
	if payload != nil {
		_ = json.NewEncoder(&buf).Encode(payload)
	}
	req := httptest.NewRequest(method, target, &buf)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func TestAPIMountRefundCardHMACAndVerify(t *testing.T) {
	hub, err := payments.New(payments.Config{AllowUnauthenticatedMutations: true,
		AutoMigrate:                  true,
		AllowUnauthenticatedWebhooks: true,
		Card:                         &gateway.CardConfig{WebhookSecret: "card_sec"},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer hub.Close()

	mux := http.NewServeMux()
	if _, err := api.Mount(mux, hub, api.MountOptions{Prefix: "/api/payments"}); err != nil {
		t.Fatal(err)
	}

	code, health := doJSON(t, mux, http.MethodGet, "/api/payments/health", nil)
	if code != 200 || health["status"] != "ok" {
		t.Fatalf("health: %d %+v", code, health)
	}
	code, typo := doJSON(t, mux, http.MethodGet, "/api/payments/v1/paymnts", nil)
	if code != 404 || typo["suggestion"] == nil {
		t.Fatalf("expected smart 404 typo suggestion, got %d %+v", code, typo)
	}
	uiRec := httptest.NewRecorder()
	mux.ServeHTTP(uiRec, httptest.NewRequest(http.MethodGet, "/api/payments/ui/", nil))
	if uiRec.Code != 200 || !strings.Contains(uiRec.Body.String(), "Kenya Payments Studio") {
		t.Fatalf("Studio UI failed: %d", uiRec.Code)
	}

	// Card HMAC webhook validation
	wh := []byte(`{"event":"charge.success"}`)
	badReq := httptest.NewRequest(http.MethodPost, "/api/payments/v1/webhooks/card", bytes.NewReader(wh))
	badReq.Header.Set("X-Paystack-Signature", "deadbeef")
	badRec := httptest.NewRecorder()
	mux.ServeHTTP(badRec, badReq)
	if badRec.Code != 401 {
		t.Fatalf("expected 401 on invalid HMAC, got %d", badRec.Code)
	}

	goodReq := httptest.NewRequest(http.MethodPost, "/api/payments/v1/webhooks/card", bytes.NewReader(wh))
	goodReq.Header.Set("X-Paystack-Signature", gateway.SignCardWebhookHMAC256("card_sec", wh))
	goodRec := httptest.NewRecorder()
	mux.ServeHTTP(goodRec, goodReq)
	if goodRec.Code != 200 {
		t.Fatalf("expected 200 on valid HMAC, got %d", goodRec.Code)
	}
	if !strings.Contains(goodRec.Body.String(), `"processed":false`) {
		t.Fatalf("card ack must not imply settlement: %s", goodRec.Body.String())
	}

	// Verify runner via HTTP endpoint
	code, rep := doJSON(t, mux, http.MethodPost, "/api/payments/v1/verify/run", map[string]any{"tenant_id": "api-ver"})
	if code != 200 || rep["passed"] != true {
		t.Fatalf("verify/run failed: %d %+v", code, rep)
	}
}
