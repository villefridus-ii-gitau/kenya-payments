package api_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/villefridus-ii-gitau/kenya-payments/api"
	"github.com/villefridus-ii-gitau/kenya-payments/payments"
	"github.com/villefridus-ii-gitau/kenya-payments/routes"
)

func TestTenantScopedReadsRequireTenantAndDoNotLeak(t *testing.T) {
	hub, err := payments.New(payments.Config{AllowUnauthenticatedMutations: true, AutoMigrate: true, AllowUnauthenticatedWebhooks: true})
	if err != nil {
		t.Fatal(err)
	}
	defer hub.Close()
	h := api.NewServer(hub)

	for _, tenant := range []string{"tenant-a", "tenant-b"} {
		body := `{"tenant_id":"` + tenant + `","order_reference":"ORD-` + tenant + `","phone":"0712345678","amount_cents":10000}`
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, routes.PathPaymentsSTK, strings.NewReader(body)))
		if rec.Code != http.StatusCreated {
			t.Fatalf("STK push for %s: %d %s", tenant, rec.Code, rec.Body.String())
		}
	}

	for _, path := range []string{
		routes.PathPayments, routes.PathInvoices, routes.PathPayouts,
		routes.PathLedgerJournals, routes.PathLedgerBalance, routes.PathLedgerTrialBal,
		routes.PathAudit, routes.PathAuditVerify,
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("GET %s without tenant_id = %d, want 400", path, rec.Code)
		}
	}

	recUnknownAccount := httptest.NewRecorder()
	h.ServeHTTP(recUnknownAccount, httptest.NewRequest(http.MethodGet, routes.PathLedgerBalance+"?tenant_id=tenant-a&account=does_not_exist", nil))
	if recUnknownAccount.Code != http.StatusNotFound {
		t.Errorf("unknown ledger account = %d, want 404", recUnknownAccount.Code)
	}

	for _, tc := range []struct {
		method, path, allow string
	}{
		{http.MethodPost, routes.PathPayments + "/pay_x?tenant_id=tenant-a", http.MethodGet},
		{http.MethodGet, routes.PathPayments + "/pay_x/refund?tenant_id=tenant-a", http.MethodPost},
	} {
		recMethod := httptest.NewRecorder()
		h.ServeHTTP(recMethod, httptest.NewRequest(tc.method, tc.path, nil))
		if recMethod.Code != http.StatusMethodNotAllowed || recMethod.Header().Get("Allow") != tc.allow {
			t.Errorf("%s %s = %d Allow=%q, want 405 Allow=%q", tc.method, tc.path, recMethod.Code, recMethod.Header().Get("Allow"), tc.allow)
		}
	}

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, routes.PathPayments+"?tenant_id=tenant-a", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("scoped list = %d %s", rec.Code, rec.Body.String())
	}
	var out struct {
		Payments []struct {
			TenantID string `json:"tenant_id"`
		} `json:"payments"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Payments) != 1 || out.Payments[0].TenantID != "tenant-a" {
		t.Fatalf("cross-tenant leak: %+v", out.Payments)
	}
}
