package kenyapayments_test

import (
	"context"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"

	kp "github.com/villefridus-ii-gitau/kenya-payments"
)

// TestPublicMisuseMatrix is a compact adversarial sweep of the package-level
// entry points. Every case must return normally (with a sane value or error)
// rather than panicking on malformed, empty, extreme or typo'd input.
func TestPublicMisuseMatrix(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name string
		run  func()
	}{
		{"empty phone", func() { _, _ = kp.NormalizePhone("") }},
		{"unicode phone digits", func() { _, _ = kp.NormalizePhone("2547٧١٢٣") }},
		{"NaN amount", func() { _ = kp.FromMajor(math.NaN()) }},
		{"infinite amount", func() { _ = kp.FromMajor(math.Inf(1)) }},
		{"min int format", func() { _ = kp.Format(math.MinInt64, "KES") }},
		{"max int VAT", func() { _, _ = kp.CalculateVAT(math.MaxInt64, false) }},
		{"negative fee bps", func() { _, _ = kp.SplitAmount(math.MaxInt64, -5) }},
		{"unknown provider", func() { _, _ = kp.NormalizeProvider("stripe") }},
		{"unknown rail", func() { _, _ = kp.NormalizeRail("nonsense") }},
		{"unknown status", func() { _, _ = kp.NormalizeStatus("bogus") }},
		{"unknown category", func() { _, _ = kp.ResolveRoutes("nonsense") }},
		{"typo category", func() { _, _ = kp.ResolveRoutes("mpse") }},
		{"nil callback", func() { _, _ = kp.ParseSTKCallback(nil) }},
		{"malformed callback", func() { _, _ = kp.ParseAirtelCallback([]byte(`{"transaction":{"amount":"abc"}}`)) }},
		{"empty webhook signature", func() { _ = kp.VerifyWebhookSignature("", nil, "") }},
		{"nil client", func() {
			var c *kp.Client
			_, _, _ = c.HandleCallback(ctx, nil)
		}},
		{"nil client airtel stk", func() {
			var c *kp.Client
			_, _ = c.AirtelSTKPush(ctx, kp.STKPushRequest{})
		}},
		{"uninitialized client", func() {
			c := &kp.Client{}
			_, _ = c.ListPayments(ctx, kp.Filter{})
		}},
		{"nil hub handler", func() {
			kp.Handler(nil).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/health", nil))
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			defer func() {
				if r := recover(); r != nil {
					t.Fatalf("panic: %v", r)
				}
			}()
			tc.run()
		})
	}

	if got := kp.FromMajor(math.NaN()); got != 0 {
		t.Errorf("NaN amount = %d", got)
	}
	if _, err := kp.NormalizeProvider("mpsea"); err != nil {
		t.Errorf("provider typo rejected: %v", err)
	}
}
