package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/villefridus-ii-gitau/kenya-payments/api"
	"github.com/villefridus-ii-gitau/kenya-payments/payments"
	"github.com/villefridus-ii-gitau/kenya-payments/routes"
)

func newMisuseHub(t *testing.T) (*payments.PaymentHub, http.Handler) {
	t.Helper()
	hub, err := payments.New(payments.Config{AllowUnauthenticatedMutations: true, AutoMigrate: true, AllowUnauthenticatedWebhooks: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { hub.Close() })
	return hub, api.NewServer(hub)
}

func doGet(h http.Handler, path string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec
}

func TestStrictQueryParameters(t *testing.T) {
	_, h := newMisuseHub(t)
	cases := []struct {
		path string
		want int
		sub  string
	}{
		{routes.PathPayments + "?tenant_id=t&statsu=failed", 400, "did you mean"},
		{routes.PathPayments + "?tenantId=t", 400, "unknown query parameter"},
		{routes.PathPayments + "?tenant_id=a&tenant_id=b", 400, "duplicate"},
		{routes.PathPayments + "?tenant_id=t&limit=-1", 400, "limit"},
		{routes.PathPayments + "?tenant_id=t&limit=abc", 400, "limit"},
		{routes.PathPayments + "?tenant_id=t&limit=99999", 400, "limit"},
		{routes.PathPayments + "?tenant_id=t&offset=-5", 400, "offset"},
		{routes.PathPayments + "?tenant_id=t&status=bogus", 400, ""},
		{routes.PathPayments + "?tenant_id=t&status=%20", 200, ""},
		{routes.PathLedgerBalance + "?tenant_id=t", 400, "account is required"},
		{routes.PathLedgerBalance + "?tenant_id=t&account=x&currency=USDD", 400, "three-letter"},
		{routes.PathLedgerTrialBal + "?tenant_id=t&currency=KE", 400, "three-letter"},
		{routes.PathLedgerTrialBal + "?tenant_id=t&currency=kes", 200, ""},
		{routes.PathInvoices + "/", 400, "tenant_id is required"},
		{routes.PathInvoices + "/a/b?tenant_id=t", 400, "invoice id required"},
	}
	// Invoice item paths need tenant_id; the no-tenant case fails tenant
	// validation first for /a/b, so handle it via tenant-scoped variant.
	for _, tc := range cases {
		rec := doGet(h, tc.path)
		if rec.Code != tc.want {
			t.Errorf("GET %s = %d, want %d (%s)", tc.path, rec.Code, tc.want, rec.Body.String())
			continue
		}
		if tc.sub != "" && !strings.Contains(rec.Body.String(), tc.sub) {
			t.Errorf("GET %s body %q missing %q", tc.path, rec.Body.String(), tc.sub)
		}
	}
	rec := doGet(h, routes.PathInvoices+"/a/b?tenant_id=t")
	if rec.Code != 400 {
		t.Errorf("multi-segment invoice id = %d, want 400", rec.Code)
	}
	// Empty list renders [] not null, with pagination metadata.
	rec = doGet(h, routes.PathPayments+"?tenant_id=fresh")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"payments":[]`) {
		t.Fatalf("empty payments = %d %s", rec.Code, rec.Body.String())
	}
}

func TestPaginationBoundsListResponses(t *testing.T) {
	hub, h := newMisuseHub(t)
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		body := `{"tenant_id":"page","order_reference":"ORD-P` + string(rune('0'+i)) + `","phone":"0712345678","amount_cents":10000}`
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, routes.PathPaymentsSTK, strings.NewReader(body)))
		if rec.Code != http.StatusCreated {
			t.Fatalf("seed %d: %d %s", i, rec.Code, rec.Body.String())
		}
	}
	_ = hub
	_ = ctx
	rec := doGet(h, routes.PathPayments+"?tenant_id=page&limit=2&offset=0")
	var page struct {
		Payments []any `json:"payments"`
		Limit    int   `json:"limit"`
		Offset   int   `json:"offset"`
		Count    int   `json:"count"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Payments) != 2 || page.Limit != 2 || page.Count != 2 {
		t.Fatalf("first page = %+v", page)
	}
	rec = doGet(h, routes.PathPayments+"?tenant_id=page&limit=2&offset=2")
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Payments) != 1 {
		t.Fatalf("second page = %+v", page)
	}
}

func TestDuplicateJSONKeysRejected(t *testing.T) {
	_, h := newMisuseHub(t)
	body := `{"tenant_id":"attacker","tenant_id":"victim","order_reference":"O","phone":"0712345678","amount_cents":10000}`
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, routes.PathPaymentsSTK, strings.NewReader(body)))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "duplicate key") {
		t.Fatalf("duplicate keys = %d %s", rec.Code, rec.Body.String())
	}
	// Deep nesting must not crash the duplicate scanner.
	deep := strings.Repeat("[", 200000)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, routes.PathPaymentsSTK, strings.NewReader(deep)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("deep nesting = %d, want 400", rec.Code)
	}
}

func TestZeroValueServerAndNilMiddlewareNeverPanic(t *testing.T) {
	var zero api.Server
	rec := httptest.NewRecorder()
	zero.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("zero server = %d, want 503", rec.Code)
	}
	if api.WithAuthenticated(nil) != nil || api.WithAuthenticatedTenant(nil, "t") != nil {
		t.Fatal("nil request helpers must return nil, not panic")
	}
	hub, err := payments.New(payments.Config{AllowUnauthenticatedMutations: true, AutoMigrate: true})
	if err != nil {
		t.Fatal(err)
	}
	defer hub.Close()
	srv := api.NewServerWithOptions(hub, api.ServerOptions{
		Middleware: func(next http.Handler) http.Handler { return nil },
	})
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("nil-returning middleware must fall back to the mux: %d %s", rec.Code, rec.Body.String())
	}
	// Nil request/response writers are no-ops, not panics.
	srv.ServeHTTP(nil, nil)
	srv.ServeHTTP(httptest.NewRecorder(), nil)
}
