package api_test

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/villefridus-ii-gitau/kenya-payments/api"
	"github.com/villefridus-ii-gitau/kenya-payments/engine"
	"github.com/villefridus-ii-gitau/kenya-payments/gateway"
	"github.com/villefridus-ii-gitau/kenya-payments/payments"
	"github.com/villefridus-ii-gitau/kenya-payments/routes"
	"github.com/villefridus-ii-gitau/kenya-payments/store"
	sqlstore "github.com/villefridus-ii-gitau/kenya-payments/store/sql"
	_ "github.com/villefridus-ii-gitau/kenya-payments/store/sql/drivers"
)

func TestPaystackCheckoutAndSignedSettlement(t *testing.T) {
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Amount    string `json:"amount"`
			Reference string `json:"reference"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Amount != "12345" || !strings.HasPrefix(req.Reference, "kp-pay-") {
			t.Errorf("unexpected checkout request: %+v (%v)", req, err)
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"status": true, "data": map[string]string{
			"authorization_url": "https://checkout.example.test/demo", "reference": req.Reference,
		}})
	}))
	t.Cleanup(provider.Close)
	hub, err := payments.NewContext(t.Context(), payments.Config{
		Production: true, Dialect: sqlstore.DialectSQLite, DSN: filepath.Join(t.TempDir(), "paystack.db"), AutoMigrate: true,
		Card: &gateway.CardConfig{
			Paystack: true, Endpoint: provider.URL, SecretKey: "sk_test_fixture",
			PaystackWebhookKeys: map[string]string{"whk_fixture": "whsec_fixture"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = hub.Close() })
	pi, err := hub.Engine.InitiateCardCheckout(t.Context(), engine.CardInitRequest{
		TenantID: "merchant", OrderReference: "ORDER", Email: "test@example.test", AmountCents: 12345, IdempotencyKey: "checkout",
	})
	if err != nil || pi.Status != store.StatusPending || pi.Provider != "paystack" {
		t.Fatalf("checkout = %+v, %v", pi, err)
	}
	handler := api.NewServerWithOptions(hub, api.ServerOptions{WebhookTenantID: "merchant"})
	send := func(t *testing.T, path string, amount int, at time.Time, key string) *httptest.ResponseRecorder {
		t.Helper()
		payload, err := json.Marshal(map[string]any{
			"event": "charge.success",
			"data":  map[string]any{"status": "success", "amount": amount, "currency": "KES", "reference": pi.CheckoutRequestID},
		})
		if err != nil {
			t.Fatal(err)
		}
		stamp := strconv.FormatInt(at.Unix(), 10)
		mac := hmac.New(sha512.New, []byte(key))
		_, _ = fmt.Fprint(mac, stamp+".")
		_, _ = mac.Write(payload)
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(payload))
		req.Header.Set("Paystack-Signature", "t="+stamp+",v1=whk_fixture:"+hex.EncodeToString(mac.Sum(nil)))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}
	now := time.Now()
	for _, tc := range []struct {
		name, query, key string
		amount           int
		at               time.Time
		want             int
	}{
		{"bad signature", "", "wrong", 12345, now, http.StatusUnauthorized},
		{"expired", "", "whsec_fixture", 12345, now.Add(-6 * time.Minute), http.StatusUnauthorized},
		{"wrong tenant", "?tenant_id=another", "whsec_fixture", 12345, now, http.StatusForbidden},
		{"wrong amount", "", "whsec_fixture", 12346, now, http.StatusUnprocessableEntity},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := send(t, routes.PathWebhookCard+tc.query, tc.amount, tc.at, tc.key)
			if rec.Code != tc.want {
				t.Fatalf("got %d, want %d (%s)", rec.Code, tc.want, rec.Body)
			}
		})
	}
	for i := range 2 {
		rec := send(t, routes.PathWebhookCard, 12345, now, "whsec_fixture")
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"processed":true`) ||
			!strings.Contains(rec.Body.String(), fmt.Sprintf(`"replayed":%t`, i == 1)) {
			t.Fatalf("callback %d = %d %s", i, rec.Code, rec.Body)
		}
	}
	current, err := hub.Store.GetPayment(t.Context(), pi.TenantID, pi.ID)
	if err != nil || current.Status != store.StatusSucceeded {
		t.Fatalf("payment = %+v, %v", current, err)
	}
	journals, err := hub.Store.ListJournals(t.Context(), store.Filter{TenantID: pi.TenantID, RefID: pi.ID})
	if err != nil || len(journals) != 1 || journals[0].TotalDebits != 12345 {
		t.Fatalf("journals = %+v, %v", journals, err)
	}
}
