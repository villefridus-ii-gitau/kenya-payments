package payments_test

import (
	"strings"
	"testing"

	"github.com/kenya-payments/kenya-payments/gateway"
	"github.com/kenya-payments/kenya-payments/payments"
)

func TestNewRejectsMisconfiguredGateways(t *testing.T) {
	cases := []struct {
		name string
		cfg  payments.Config
		want string
	}{
		{"mpesa without base URL", payments.Config{AllowUnauthenticatedMutations: true, Mpesa: &gateway.MpesaConfig{ConsumerKey: "k", ConsumerSecret: "s", ShortCode: "1"}}, "BaseURL"},
		{"airtel without base URL", payments.Config{AllowUnauthenticatedMutations: true, Airtel: &gateway.AirtelConfig{ClientID: "id", ClientSecret: "sec"}}, "BaseURL"},
		{"card with credentials but no endpoint", payments.Config{AllowUnauthenticatedMutations: true, Card: &gateway.CardConfig{SecretKey: "sk"}}, "Endpoint"},
	}
	for _, tc := range cases {
		_, err := payments.New(tc.cfg)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %v, want error containing %q", tc.name, err, tc.want)
		}
	}
	// Webhook-only card config remains valid.
	hub, err := payments.New(payments.Config{AllowUnauthenticatedMutations: true, Card: &gateway.CardConfig{WebhookSecret: "secret"}})
	if err != nil {
		t.Fatalf("webhook-only card config rejected: %v", err)
	}
	_ = hub.Close()
}
