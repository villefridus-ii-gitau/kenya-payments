package api_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/villefridus-ii-gitau/kenya-payments/api"
	"github.com/villefridus-ii-gitau/kenya-payments/gateway"
	"github.com/villefridus-ii-gitau/kenya-payments/payments"
	"github.com/villefridus-ii-gitau/kenya-payments/routes"
)

func TestHTTPAuthTenantAndFilterMatrix(t *testing.T) {
	hub, err := payments.New(payments.Config{
		AutoMigrate:         true,
		APIAuthToken:        "admin",
		MpesaWebhookSecret:  "mpesa-secret",
		AirtelWebhookSecret: "airtel-secret",
		Card:                &gateway.CardConfig{WebhookSecret: "card-secret"},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer hub.Close()
	h := api.NewServer(hub)

	bodies := []string{
		`{}`,
		`{"tenant_id":"t","provider":"mpsea","rail":"AIRTEL_MONEY","status":"succeeded"}`,
		`{"tenant_id":"t","amount_cents":10000,"phone":"0712345678","order_reference":"O1"}`,
		`not-json`,
	}
	auth := []string{"", "Bearer wrong", "Bearer admin"}
	tenants := []string{"", "t"}

	for _, route := range routes.AllRoutes() {
		for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodPut} {
			for _, token := range auth {
				for _, tenant := range tenants {
					for _, body := range bodies {
						target := route.Path
						if tenant != "" && strings.HasPrefix(route.Path, "/v1/") {
							target += "?tenant_id=" + tenant + "&rail=mpesa&status=succeeded&category=mpse"
						}
						req := httptest.NewRequest(method, target, strings.NewReader(body))
						if token != "" {
							req.Header.Set("Authorization", token)
						}
						rec := httptest.NewRecorder()
						func() {
							defer func() {
								if r := recover(); r != nil {
									t.Fatalf("panic on %s %s: %v", method, route.Path, r)
								}
							}()
							h.ServeHTTP(rec, req)
						}()
						if rec.Code < 200 || rec.Code > 599 {
							t.Fatalf("invalid status %d on %s %s", rec.Code, method, route.Path)
						}
						if rec.Header().Get("Cache-Control") != "no-store" {
							t.Fatalf("missing no-store on %s", route.Path)
						}
						if rec.Code >= 400 && !json.Valid(stripHTML(rec.Body.Bytes())) {
							t.Fatalf("invalid error body on %s %s: %s", method, route.Path, rec.Body.String())
						}
					}
				}
			}
		}
	}
}

// stripHTML tolerates net/http's HTML error pages for malformed method/path
// combinations while still validating our own JSON errors.
func stripHTML(b []byte) []byte {
	if strings.Contains(string(b), "<html>") {
		return []byte(`{}`)
	}
	return b
}
