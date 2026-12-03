package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/villefridus-ii-gitau/kenya-payments/gateway"
	"github.com/villefridus-ii-gitau/kenya-payments/payments"
	"github.com/villefridus-ii-gitau/kenya-payments/routes"
)

type failingSTK struct{ status int }

func (f failingSTK) Name() string { return "failing" }
func (f failingSTK) InitiateSTKPush(context.Context, gateway.STKRequest) (*gateway.STKResponse, error) {
	return nil, &gateway.ProviderError{Provider: "mpesa", Endpoint: "/stk", StatusCode: f.status, Code: "1", Message: "provider down"}
}

func TestProviderErrorsUseGatewayStatusCodes(t *testing.T) {
	if got := providerStatus(&gateway.ProviderError{StatusCode: 503}); got != http.StatusBadGateway {
		t.Fatalf("503 mapped to %d", got)
	}
	if got := providerStatus(&gateway.ProviderError{StatusCode: 504}); got != http.StatusGatewayTimeout {
		t.Fatalf("504 mapped to %d", got)
	}
	if got := providerStatus(context.DeadlineExceeded); got != 0 {
		t.Fatalf("non-provider error mapped to %d", got)
	}

	for _, tc := range []struct {
		upstream int
		want     int
	}{
		{503, http.StatusBadGateway},
		{504, http.StatusGatewayTimeout},
	} {
		hub, err := payments.New(payments.Config{AllowUnauthenticatedMutations: true, AutoMigrate: true, STKProvider: failingSTK{status: tc.upstream}})
		if err != nil {
			t.Fatal(err)
		}
		h := NewServer(hub)
		body := `{"tenant_id":"t","order_reference":"O1","phone":"0712345678","amount_cents":10000}`
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, routes.PathPaymentsSTK, strings.NewReader(body)))
		_ = hub.Close()
		if rec.Code != tc.want {
			t.Errorf("upstream %d => HTTP %d, want %d (%s)", tc.upstream, rec.Code, tc.want, rec.Body.String())
		}
	}
}
