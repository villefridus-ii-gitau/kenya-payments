package kenyapayments_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	kp "github.com/villefridus-ii-gitau/kenya-payments"
	"github.com/villefridus-ii-gitau/kenya-payments/api"
	"github.com/villefridus-ii-gitau/kenya-payments/routes"
)

func TestHakikishaThroughPublicClientAndHTTP(t *testing.T) {
	var providerLookups atomic.Int32
	daraja := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oauth/v1/generate":
			_, _ = io.WriteString(w, `{"access_token":"fixture","expires_in":"3599"}`)
		case "/mpesa/b2c/hakikisha/v1/hakikisha":
			providerLookups.Add(1)
			var req struct {
				Header struct{ RequestID string }
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Error(err)
			}
			_, _ = fmt.Fprintf(w, `{"header":{"requestID":%q,"status":200},"body":{"firstName":"Amani","lastName":"K***"}}`, req.Header.RequestID)
		case "/sfcverify/v1/query/info":
			providerLookups.Add(1)
			_, _ = io.WriteString(w, `{"ResponseCode":0,"OrganizationShortCode":"600001","OrganizationName":"Example Store"}`)
		default:
			t.Errorf("unexpected provider operation %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer daraja.Close()
	ctx := t.Context()
	client, err := kp.NewClientContext(ctx, kp.Config{
		APIAuthToken: "operator", AutoMigrate: true, AllowUnauthenticatedMutations: true,
		Mpesa: &kp.MpesaConfig{
			BaseURL: daraja.URL, ConsumerKey: "key", ConsumerSecret: "secret", ShortCode: "174379",
			B2CHakikishaShortCode: "600002", EnableB2BHakikisha: true,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	customer, err := client.B2CHakikisha(ctx, kp.B2CHakikishaRequest{TenantID: "demo", Phone: "0712345678"})
	if err != nil || customer == nil || customer.DisplayName != "Amani K***" {
		t.Fatalf("Go client lookup = %+v, %v", customer, err)
	}
	org, err := client.B2BHakikisha(ctx, kp.B2BHakikishaRequest{TenantID: "demo", Identifier: "600001", IdentifierType: kp.MpesaIdentifierShortCode})
	if err != nil || org == nil || org.OrganizationName != "Example Store" {
		t.Fatalf("Go client organization lookup = %+v, %v", org, err)
	}

	handler := client.Handler()
	const b2c = `{"tenant_id":"demo","phone":"0712345678"}`
	const b2b = `{"tenant_id":"demo","identifier_type":"4","identifier":"600001"}`
	for _, tc := range []struct {
		name, path, body, token string
		scope                   bool
		want                    int
		content                 string
	}{
		{"anonymous", routes.PathMpesaB2CHakikisha, b2c, "", false, 401, "unauthorized"},
		{"tenant", routes.PathMpesaB2CHakikisha, b2c, "", true, 403, "operator"},
		{"B2C operator", routes.PathMpesaB2CHakikisha, b2c, "operator", false, 200, "Amani K***"},
		{"B2B operator", routes.PathMpesaB2BHakikisha, b2b, "operator", false, 200, "Example Store"},
		{"invalid phone", routes.PathMpesaB2CHakikisha, `{"tenant_id":"demo","phone":"private-input"}`, "operator", false, 422, "invalid Kenyan"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
			if tc.token != "" {
				req.Header.Set("Authorization", "Bearer "+tc.token)
			}
			if tc.scope {
				req = api.WithAuthenticatedTenant(req, "demo")
			}
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != tc.want || !strings.Contains(rec.Body.String(), tc.content) || rec.Header().Get("Cache-Control") != "no-store" ||
				strings.Contains(rec.Body.String(), "private-input") {
				t.Fatalf("route returned %d %s, want %d with %q", rec.Code, rec.Body, tc.want, tc.content)
			}
		})
	}
	if got := providerLookups.Load(); got != 4 {
		t.Fatalf("Daraja received %d lookups, want 4", got)
	}
	filter := kp.Filter{TenantID: "demo"}
	if journals, err := client.Hub.Store.ListJournals(ctx, filter); err != nil || len(journals) != 0 {
		t.Fatalf("Hakikisha created ledger entries: %+v, %v", journals, err)
	}
	if entries, err := client.Hub.Store.ListAudit(ctx, filter); err != nil || len(entries) != 0 {
		t.Fatalf("Hakikisha persisted audit entries: %+v, %v", entries, err)
	}
}

func TestMemoryClientDoesNotMockHakikisha(t *testing.T) {
	client, err := kp.NewMemoryClient()
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	_, err = client.B2CHakikisha(t.Context(), kp.B2CHakikishaRequest{TenantID: "demo", Phone: "0712345678"})
	if !errors.Is(err, kp.ErrHakikishaUnavailable) {
		t.Fatalf("unconfigured client = %v, want unavailable", err)
	}
	req := httptest.NewRequest(http.MethodPost, routes.PathMpesaB2CHakikisha, strings.NewReader(`{"tenant_id":"demo","phone":"0712345678"}`))
	rec := httptest.NewRecorder()
	client.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "operator middleware") {
		t.Fatalf("development client bypassed Hakikisha auth: %d %s", rec.Code, rec.Body)
	}
}
