package sdk_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/villefridus-ii-gitau/kenya-payments/gateway"
	sdk "github.com/villefridus-ii-gitau/kenya-payments/sdk/go"
	"github.com/villefridus-ii-gitau/kenya-payments/store/nosql"
	"github.com/villefridus-ii-gitau/kenya-payments/verify"
)

func TestTypedNilSDKConfigsFallBackSafely(t *testing.T) {
	hub, err := sdk.NewHub(sdk.Config{
		Store: (*nosql.Store)(nil), STKProvider: (*gateway.MockGateway)(nil), AutoMigrate: true,
	})
	if err != nil || hub == nil {
		t.Fatalf("typed-nil SDK config rejected: %v", err)
	}
	defer hub.Close()
}

func TestKenyaPaymentsGoSDK(t *testing.T) {
	ctx := context.Background()
	hub, err := sdk.NewHub(sdk.Config{AllowUnauthenticatedMutations: true, AutoMigrate: true, AllowUnauthenticatedWebhooks: true})
	if err != nil {
		t.Fatal(err)
	}
	defer hub.Close()

	if _, err := hub.Engine.InitiateSTKPush(ctx, sdk.STKPushRequest{
		TenantID: "gck", OrderReference: "O1", Phone: "0712345678", AmountCents: 30000000,
	}); !errors.Is(err, sdk.ErrInvalidAmount) {
		t.Fatalf("expected ErrInvalidAmount, got %v", err)
	}

	mux := http.NewServeMux()
	if _, err := sdk.Mount(mux, hub, sdk.MountOptions{Prefix: "/api/payments"}); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(mux)
	defer srv.Close()

	rep, err := sdk.NewVerifier(verify.Options{
		BaseURL: srv.URL + "/api/payments", Hub: hub, TenantID: "sdk-kp",
	}).RunAll(ctx)
	if err != nil || !rep.Passed {
		t.Fatalf("SDK verifier failed: %v\n%s", err, rep.FormatText())
	}
}
