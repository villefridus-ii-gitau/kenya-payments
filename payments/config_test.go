package payments_test

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/villefridus-ii-gitau/kenya-payments/gateway"
	"github.com/villefridus-ii-gitau/kenya-payments/payments"
	sqlstore "github.com/villefridus-ii-gitau/kenya-payments/store/sql"
	_ "github.com/villefridus-ii-gitau/kenya-payments/store/sql/drivers"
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

func TestNewToleratesNilContextAndTypedNilConfigs(t *testing.T) {
	hub, err := payments.NewContext(nil, payments.Config{
		Mpesa:  (*gateway.MpesaConfig)(nil),
		Airtel: (*gateway.AirtelConfig)(nil),
		Card:   (*gateway.CardConfig)(nil),
	})
	if err != nil {
		t.Fatalf("typed-nil configs must be treated as absent: %v", err)
	}
	if err := hub.Close(); err != nil {
		t.Fatal(err)
	}
	// Double Close is idempotent, and a hand-built hub with a typed-nil
	// store closes without panicking.
	if err := hub.Close(); err != nil {
		t.Fatalf("second Close = %v", err)
	}
	manual := &payments.PaymentHub{}
	if err := manual.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestProductionOpensConfiguredDatabase(t *testing.T) {
	ctx := t.Context()
	t.Run("dedicated", func(t *testing.T) {
		hub, err := payments.NewContext(ctx, payments.Config{
			Production: true, Dialect: sqlstore.DialectSQLite,
			DSN: filepath.Join(t.TempDir(), "payments.db"), AutoMigrate: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = hub.Close() })
		if !strings.HasPrefix(hub.Store.DriverInfo(), "sql:sqlite") {
			t.Fatalf("production store = %s", hub.Store.DriverInfo())
		}
	})
	t.Run("shared", func(t *testing.T) {
		db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "shared.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		hub, err := payments.NewContext(ctx, payments.Config{
			Production: true, Dialect: sqlstore.DialectSQLite, SharedSQLDB: db, AutoMigrate: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := hub.Close(); err != nil {
			t.Fatal(err)
		}
		if err := db.PingContext(ctx); err != nil {
			t.Fatalf("hub closed the host database: %v", err)
		}
	})
	t.Run("missing", func(t *testing.T) {
		if _, err := payments.New(payments.Config{Production: true}); err == nil {
			t.Fatal("production accepted an in-memory fallback")
		}
	})
	t.Run("canceled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := payments.NewContext(ctx, payments.Config{}); !errors.Is(err, context.Canceled) {
			t.Fatalf("startup error = %v", err)
		}
	})
}
