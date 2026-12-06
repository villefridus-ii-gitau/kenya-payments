package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/villefridus-ii-gitau/kenya-payments/api"
	"github.com/villefridus-ii-gitau/kenya-payments/engine"
	"github.com/villefridus-ii-gitau/kenya-payments/gateway"
	"github.com/villefridus-ii-gitau/kenya-payments/payments"
	"github.com/villefridus-ii-gitau/kenya-payments/routes"
	"github.com/villefridus-ii-gitau/kenya-payments/store"
)

func newRailTestServer(t *testing.T, cfg payments.Config) (*api.Server, *payments.PaymentHub) {
	t.Helper()
	cfg.AutoMigrate = true
	if cfg.MpesaWebhookSecret == "" {
		cfg.AllowUnauthenticatedWebhooks = true
	}
	hub, err := payments.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = hub.Close() })
	return api.NewServer(hub), hub
}

func doRail(t *testing.T, h http.Handler, path string, payload any) (int, map[string]any) {
	t.Helper()
	return doJSON(t, h, http.MethodPost, path, payload)
}

func TestAllMpesaEndpointsOverHTTP(t *testing.T) {
	h, _ := newRailTestServer(t, payments.Config{AllowUnauthenticatedMutations: true})
	ctx := context.Background()

	code, body := doRail(t, h, routes.PathMpesaSTKQuery, map[string]any{"tenant_id": "api", "checkout_request_id": "ws_CO_1"})
	if code != 200 || body["settled"] != true {
		t.Fatalf("stk query: %d %+v", code, body)
	}
	code, body = doRail(t, h, routes.PathMpesaC2BRegister, map[string]any{
		"tenant_id": "api", "short_code": "174379", "confirmation_url": "https://cb.ke/confirm",
	})
	if code != 201 || body["response_code"] != "0" {
		t.Fatalf("c2b register: %d %+v", code, body)
	}
	code, body = doRail(t, h, routes.PathMpesaC2BSimulate, map[string]any{
		"tenant_id": "api", "msisdn": "0712345678", "amount_cents": 10000,
	})
	if code != 201 || body["response_code"] != "0" {
		t.Fatalf("c2b simulate: %d %+v", code, body)
	}
	code, body = doRail(t, h, routes.PathMpesaB2B, map[string]any{
		"tenant_id": "api", "recipient_short_code": "600000", "amount_cents": 20000,
	})
	if code != 201 || body["response_code"] != "0" {
		t.Fatalf("b2b: %d %+v", code, body)
	}
	code, body = doRail(t, h, routes.PathMpesaStatus, map[string]any{"tenant_id": "api", "transaction_id": "T1"})
	if code != 200 || body["response_code"] != "0" {
		t.Fatalf("status: %d %+v", code, body)
	}
	code, body = doRail(t, h, routes.PathMpesaBalance, map[string]any{"tenant_id": "api"})
	if code != 200 || body["response_code"] != "0" {
		t.Fatalf("balance: %d %+v", code, body)
	}

	// Reversal needs a settled payment: create one through the engine directly.
	hub := h.Hub
	pay, err := hub.Engine.InitiateSTKPush(ctx, engine.STKPushRequest{
		TenantID: "api", OrderReference: "ORD-REV", Phone: "0712345678", AmountCents: 10000,
	})
	if err != nil {
		t.Fatal(err)
	}
	cb, _ := json.Marshal(map[string]any{"Body": map[string]any{"stkCallback": map[string]any{
		"CheckoutRequestID": pay.CheckoutRequestID, "ResultCode": 0,
		"CallbackMetadata": map[string]any{"Item": []map[string]any{{"Name": "Amount", "Value": 100}, {"Name": "MpesaReceiptNumber", "Value": "APIREV1"}}},
	}}})
	if _, _, err := hub.Engine.HandleMpesaSTKCallback(ctx, cb); err != nil {
		t.Fatal(err)
	}
	code, body = doRail(t, h, routes.PathMpesaReversal, map[string]any{
		"tenant_id": "api", "transaction_id": "APIREV1", "reversal_type": gateway.ReversalFull,
	})
	if code != 200 || body["status"] != string(store.StatusReversed) {
		t.Fatalf("reversal: %d %+v", code, body)
	}
}

func TestC2BB2CReversalWebhooksOverHTTP(t *testing.T) {
	h, hub := newRailTestServer(t, payments.Config{AllowUnauthenticatedMutations: true, MpesaWebhookSecret: "wh-secret"})
	ctx := context.Background()

	c2bBody, _ := json.Marshal(map[string]any{
		"TransactionType": "CustomerPayBillOnline", "TransID": "C2B-WEB-1",
		"TransAmount": "1500.00", "BillRefNumber": "INV-WEB-1",
	})

	post := func(path string, body []byte, token string) (int, map[string]any) {
		req := httptest.NewRequest(http.MethodPost, path, bytesReader(body))
		req.Header.Set("X-KP-Webhook-Token", token)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}

	if code, _ := post(routes.PathWebhookMpesaC2B, c2bBody, ""); code != http.StatusUnauthorized {
		t.Fatalf("unexpected unauthenticated C2B status %d", code)
	}
	code, out := post(routes.PathWebhookMpesaC2B, c2bBody, "wh-secret")
	if code != 200 || out["replayed"] != false {
		t.Fatalf("C2B webhook: %d %+v", code, out)
	}
	code, out = post(routes.PathWebhookMpesaC2B, c2bBody, "wh-secret")
	if code != 200 || out["replayed"] != true {
		t.Fatalf("C2B replay: %d %+v", code, out)
	}

	po, err := hub.Engine.InitiateB2CPayout(ctx, engine.PayoutRequest{
		TenantID: "web", RecipientID: "CG-1", Phone: "0722112233", SourceAccount: "escrow:CG-1", AmountCents: 50000,
	})
	if err != nil {
		t.Fatal(err)
	}
	b2cBody, _ := json.Marshal(map[string]any{"Result": map[string]any{
		"OriginatorConversationID": po.OriginatorConversationID, "TransactionID": "B2C-WEB-1",
		"ResultCode": 0, "ResultDesc": "Success",
	}})
	code, out = post(routes.PathWebhookMpesaB2C+"?tenant_id=web", b2cBody, "wh-secret")
	if code != 200 || out["replayed"] != false {
		t.Fatalf("B2C webhook: %d %+v", code, out)
	}
}

func TestAllAirtelEndpointsOverHTTP(t *testing.T) {
	h, hub := newRailTestServer(t, payments.Config{AllowUnauthenticatedMutations: true, AirtelWebhookSecret: "air-secret"})
	tenant := "air-api"

	code, body := doRail(t, h, routes.PathAirtelSTK, map[string]any{
		"tenant_id": tenant, "order_reference": "ORD-AIR", "phone": "0712345678", "amount_cents": 10000,
	})
	if code != 201 || body["rail"] != string(store.RailAirtelMoney) {
		t.Fatalf("airtel stk: %d %+v", code, body)
	}
	code, body = doRail(t, h, routes.PathAirtelPayout, map[string]any{
		"tenant_id": tenant, "payout_id": "po-a1", "recipient_id": "CG-1", "msisdn": "0722112233", "amount_cents": 50000,
	})
	if code != 201 || body["status"] != string(store.StatusSucceeded) {
		t.Fatalf("airtel payout: %d %+v", code, body)
	}
	code, body = doRail(t, h, routes.PathAirtelStatus, map[string]any{
		"tenant_id": tenant, "msisdn": "0712345678", "transaction_id": "AT1",
	})
	if code != 200 || body["status"] != "SUCCESSFUL" {
		t.Fatalf("airtel status: %d %+v", code, body)
	}
	code, body = doRail(t, h, routes.PathAirtelBalance, map[string]any{"tenant_id": tenant, "msisdn": "0712345678"})
	if code != 200 || body["currency"] != "KES" {
		t.Fatalf("airtel balance: %d %+v", code, body)
	}

	payID := body["msisdn"]
	_ = payID
	if _, err := hub.Engine.InitiateSTKPush(context.Background(), engine.STKPushRequest{
		TenantID: tenant, OrderReference: "AT-CB-WEB", Phone: "0712345678", AmountCents: 10000,
		Rail: store.RailAirtelMoney,
	}); err != nil {
		t.Fatal(err)
	}
	cb := []byte(`{"transaction":{"id":"AT-CB-WEB","status":"SUCCESSFUL","amount":"100.00","currency":"KES"}}`)
	unsigned := httptest.NewRequest(http.MethodPost, routes.PathWebhookAirtel+"?tenant_id="+tenant, bytesReader(cb))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, unsigned)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without Airtel signature, got %d", rec.Code)
	}
	signed := httptest.NewRequest(http.MethodPost, routes.PathWebhookAirtel+"?tenant_id="+tenant, bytesReader(cb))
	signed.Header.Set("X-Airtel-Signature", gateway.SignCardWebhookHMAC256("air-secret", cb))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, signed)
	if rec.Code != http.StatusOK {
		t.Fatalf("signed Airtel webhook: %d %s", rec.Code, rec.Body.String())
	}
}

func bytesReader(b []byte) *bytes.Reader { return bytes.NewReader(b) }
