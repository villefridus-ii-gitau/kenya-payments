package api_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/villefridus-ii-gitau/kenya-payments/api"
	"github.com/villefridus-ii-gitau/kenya-payments/payments"
	"github.com/villefridus-ii-gitau/kenya-payments/routes"
)

func TestMutatingEndpointsFailClosedByDefault(t *testing.T) {
	hub, err := payments.New(payments.Config{AutoMigrate: true, AllowUnauthenticatedWebhooks: true})
	if err != nil {
		t.Fatal(err)
	}
	defer hub.Close()
	h := api.NewServer(hub)
	body := `{"tenant_id":"t","order_reference":"O1","phone":"0712345678","amount_cents":10000}`

	for _, path := range []string{
		routes.PathPaymentsSTK, routes.PathPaymentsCard, routes.PathPayoutsB2C,
		routes.PathInvoices, routes.PathReconcile, routes.PathVerifyRun,
		routes.PathMpesaB2B, routes.PathAirtelSTK,
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, strings.NewReader(body)))
		if rec.Code != http.StatusServiceUnavailable {
			t.Errorf("POST %s unauthenticated = %d, want 503 (%s)", path, rec.Code, rec.Body.String())
		}
	}
}

func TestHostMiddlewareCanAuthorizeMutations(t *testing.T) {
	hub, err := payments.New(payments.Config{AutoMigrate: true})
	if err != nil {
		t.Fatal(err)
	}
	defer hub.Close()
	h := api.NewServerWithOptions(hub, api.ServerOptions{Middleware: func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, api.WithAuthenticated(r))
		})
	}})
	body := `{"tenant_id":"t","order_reference":"O1","phone":"0712345678","amount_cents":10000}`
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, routes.PathPaymentsSTK, strings.NewReader(body)))
	if rec.Code != http.StatusCreated {
		t.Fatalf("host-authenticated mutation = %d (%s)", rec.Code, rec.Body.String())
	}
}

func TestMutatingEndpointsAcceptConfiguredBearerToken(t *testing.T) {
	hub, err := payments.New(payments.Config{AutoMigrate: true, APIAuthToken: "admin-token"})
	if err != nil {
		t.Fatal(err)
	}
	defer hub.Close()
	h := api.NewServer(hub)
	body := `{"tenant_id":"t","order_reference":"O1","phone":"0712345678","amount_cents":10000}`

	post := func(token string) int {
		req := httptest.NewRequest(http.MethodPost, routes.PathPaymentsSTK, strings.NewReader(body))
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	if code := post(""); code != http.StatusUnauthorized {
		t.Fatalf("missing token = %d, want 401", code)
	}
	if code := post("wrong"); code != http.StatusUnauthorized {
		t.Fatalf("wrong token = %d, want 401", code)
	}
	if code := post("admin-token"); code != http.StatusCreated {
		t.Fatalf("valid token = %d, want 201", code)
	}
}

func TestFinancialReadsAndWritesUseAuthenticatedTenant(t *testing.T) {
	hub, err := payments.New(payments.Config{APIAuthToken: "operator"})
	if err != nil {
		t.Fatal(err)
	}
	defer hub.Close()
	plain := api.NewServer(hub)
	rec := httptest.NewRecorder()
	plain.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, routes.PathPayments+"?tenant_id=tenant-a", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated list = %d, want 401", rec.Code)
	}
	scoped := api.NewServerWithOptions(hub, api.ServerOptions{Middleware: func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, api.WithAuthenticatedTenant(r, "tenant-a"))
		})
	}})
	for _, tc := range []struct {
		method, path, body string
		want               int
	}{
		{http.MethodGet, routes.PathPayments + "?tenant_id=tenant-a", "", http.StatusOK},
		{http.MethodGet, routes.PathPayments + "?tenant_id=tenant-b", "", http.StatusForbidden},
		{http.MethodPost, routes.PathMpesaC2BRegister, `{"tenant_id":"tenant-a"}`, http.StatusForbidden},
		{http.MethodPost, routes.PathPaymentsSTK, `{"tenant_id":"tenant-b","order_reference":"ORD-1","phone":"0712345678","amount_cents":10000}`, http.StatusForbidden},
	} {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		req.Header.Set("Authorization", "Bearer operator")
		rec := httptest.NewRecorder()
		scoped.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Errorf("%s %s = %d, want %d", tc.method, tc.path, rec.Code, tc.want)
		}
	}
}
