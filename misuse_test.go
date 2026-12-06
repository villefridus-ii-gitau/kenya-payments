package kenyapayments_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	kp "github.com/villefridus-ii-gitau/kenya-payments"
)

func TestNilClientNeverPanics(t *testing.T) {
	ctx := context.Background()
	var nilClient *kp.Client
	if _, err := nilClient.STKPush(ctx, kp.STKPushRequest{}); !errors.Is(err, kp.ErrNilClient) {
		t.Fatalf("nil client STKPush = %v", err)
	}
	if _, _, err := nilClient.HandleCallback(ctx, nil); !errors.Is(err, kp.ErrNilClient) {
		t.Fatalf("nil client HandleCallback = %v", err)
	}
	if err := nilClient.Close(); !errors.Is(err, kp.ErrNilClient) {
		t.Fatalf("nil client Close = %v", err)
	}
	empty := &kp.Client{}
	if _, err := empty.Reconcile(ctx, "t", "mpesa", nil); !errors.Is(err, kp.ErrNilClient) {
		t.Fatalf("uninitialized client = %v", err)
	}
	handler := empty.Handler()
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("uninitialized handler returned %d", rec.Code)
	}
}

func TestProviderAndRailHelpersTolerateMisspellings(t *testing.T) {
	for _, raw := range []string{"mpesa", "MPESA", "M-Pesa", "mpsea", "mpesa_daraja"} {
		got, err := kp.NormalizeProvider(raw)
		if err != nil || got != "mpesa" {
			t.Fatalf("NormalizeProvider(%q) = %q, %v", raw, got, err)
		}
	}
	if !kp.SameProvider("Mpesa", "mpesa_daraja") {
		t.Fatal("provider aliases must compare equal")
	}
	if _, err := kp.NormalizeProvider("stripe"); err == nil {
		t.Fatal("unknown provider must be rejected")
	}
	for raw, want := range map[string]kp.PaymentRail{
		"": kp.RailMpesaSTK, "mpesa": kp.RailMpesaSTK, "MPESA_STK": kp.RailMpesaSTK,
		"airtel": kp.RailAirtelMoney, "Airtel Money": kp.RailAirtelMoney,
		"card": kp.RailCard, "pesalink": kp.RailBank,
	} {
		got, err := kp.NormalizeRail(raw)
		if err != nil || got != want {
			t.Fatalf("NormalizeRail(%q) = %q, %v (want %q)", raw, got, err, want)
		}
	}
	if _, err := kp.NormalizeRail("nonsense"); err == nil {
		t.Fatal("unknown rail must be rejected")
	}
	if _, err := kp.NormalizeStatus("succeess"); err != nil {
		t.Fatalf("misspelled status should be normalized: %v", err)
	}
	routes, err := kp.ResolveRoutes("mpse")
	if err != nil || len(routes) == 0 {
		t.Fatalf("misspelled provider category should resolve: %d routes, %v", len(routes), err)
	}
	if _, err := kp.ResolveRoutes("nonsense"); err == nil {
		t.Fatal("unknown category must be rejected")
	}
	if got := kp.NormalizePrefix("//api//payments//"); got != "/api/payments" {
		t.Fatalf("NormalizePrefix = %q", got)
	}
}

func TestReconcileWithMisspelledProvider(t *testing.T) {
	ctx := context.Background()
	client, err := kp.NewMemoryClient()
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	pay, err := client.STKPush(ctx, kp.STKPushRequest{
		TenantID: "typo", OrderReference: "ORD-1", Phone: "0712345678", AmountCents: 100000,
	})
	if err != nil {
		t.Fatal(err)
	}
	raw := []byte(`{"Body":{"stkCallback":{"CheckoutRequestID":"` + pay.CheckoutRequestID + `","ResultCode":0,"CallbackMetadata":{"Item":[{"Name":"Amount","Value":1000},{"Name":"MpesaReceiptNumber","Value":"R-TYPO"}]}}}}`)
	if _, _, err := client.HandleCallback(ctx, raw); err != nil {
		t.Fatal(err)
	}
	for _, provider := range []string{"mpesa", "MPESA", "mpsea", "mpesa_daraja"} {
		rep, err := client.Reconcile(ctx, "typo", provider, []kp.StatementLine{{ExternalRef: "R-TYPO", AmountCents: 100000}})
		if err != nil || rep.MatchedCount != 1 {
			t.Fatalf("provider %q: %+v err=%v", provider, rep, err)
		}
	}
	if _, err := client.Reconcile(ctx, "typo", "UNKNOWN", nil); err == nil {
		t.Fatal("unknown provider must be rejected")
	}
}

func TestAPIMisuseReturnsClientErrors(t *testing.T) {
	client, err := kp.NewMemoryClient()
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	mux := http.NewServeMux()
	if _, err := kp.Mount(mux, client.Hub, kp.MountOptions{Prefix: "/api"}); err != nil {
		t.Fatal(err)
	}
	if _, err := kp.Mount(mux, client.Hub, kp.MountOptions{Prefix: "/api"}); err == nil {
		t.Fatal("duplicate mount must return an error, not panic")
	}
	if _, err := kp.Mount(mux, client.Hub, kp.MountOptions{Prefix: "/api/{wildcard}"}); err == nil {
		t.Fatal("wildcard mount prefix must be rejected")
	}
	srv := httptest.NewServer(mux)
	defer srv.Close()

	checks := []struct {
		method, path, body string
		want               int
	}{
		{http.MethodGet, "/api/v1/payments?tenant_id=t&rail=nonsense", "", http.StatusBadRequest},
		{http.MethodGet, "/api/v1/payments?tenant_id=t&status=bogus", "", http.StatusBadRequest},
		{http.MethodGet, "/api/v1/payments?tenant_id=t&status=completed", "", http.StatusOK},
		{http.MethodGet, "/api/v1/payments?tenant_id=t&rail=MPESA_STK", "", http.StatusOK},
		{http.MethodGet, "/api/v1/payments", "", http.StatusBadRequest},
		{http.MethodGet, "/api/v1/ledger/balance?account=merchant_revenue", "", http.StatusBadRequest},
		{http.MethodGet, "/api/v1/audit", "", http.StatusBadRequest},
		{http.MethodPost, "/api/v1/payments", `{"tenant_id":"t"}`, http.StatusMethodNotAllowed},
		{http.MethodPost, "/api/v1/payments/stk-push", `{"tenant_id":"t","amount_cent":1000}`, http.StatusBadRequest},
		{http.MethodPost, "/api/v1/payments/stk-push", `{}`, http.StatusBadRequest},
		{http.MethodGet, "/api/v1/webhooks/airtel", `{}`, http.StatusMethodNotAllowed},
	}
	for _, c := range checks {
		var req *http.Request
		if c.body != "" {
			req, _ = http.NewRequest(c.method, srv.URL+c.path, strings.NewReader(c.body))
		} else {
			req, _ = http.NewRequest(c.method, srv.URL+c.path, nil)
		}
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != c.want {
			t.Errorf("%s %s: got %d, want %d", c.method, c.path, resp.StatusCode, c.want)
		}
	}
}

func TestRailAndStatusWhitespaceAndTypos(t *testing.T) {
	// Whitespace-only behaves like empty (the documented default), not an
	// "unknown rail" error.
	if got, err := kp.NormalizeRail("  "); err != nil || got != kp.RailMpesaSTK {
		t.Fatalf("NormalizeRail(whitespace) = %q, %v", got, err)
	}
	if got, err := kp.NormalizeStatus(" "); err != nil || got != "" {
		t.Fatalf("NormalizeStatus(whitespace) = %q, %v", got, err)
	}
	// Misspellings resolve the same way provider names do.
	for raw, want := range map[string]kp.PaymentRail{
		"mpsea": kp.RailMpesaSTK, "STKPush": kp.RailMpesaSTK, "airte": kp.RailAirtelMoney,
	} {
		if got, err := kp.NormalizeRail(raw); err != nil || got != want {
			t.Fatalf("NormalizeRail(%q) = %q, %v want %q", raw, got, err, want)
		}
	}
	// Payout rails are not collection rails and must not silently become STK.
	for _, raw := range []string{"mpesa_b2c", "b2b"} {
		if _, err := kp.NormalizeRail(raw); err == nil {
			t.Fatalf("NormalizeRail(%q) must be rejected", raw)
		}
	}
	if got, err := kp.NormalizeStatus("settled"); err != nil || got != kp.StatusSucceeded {
		t.Fatalf("NormalizeStatus(settled) = %q, %v", got, err)
	}
}

func TestNilHubHandlerFailsClosed(t *testing.T) {
	rec := httptest.NewRecorder()
	kp.Handler(nil).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "not configured") {
		t.Fatalf("nil hub handler: %d %s", rec.Code, rec.Body.String())
	}
}
