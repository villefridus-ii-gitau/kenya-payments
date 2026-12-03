package api_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/villefridus-ii-gitau/kenya-payments/api"
	"github.com/villefridus-ii-gitau/kenya-payments/payments"
)

func FuzzHTTPSurface(f *testing.F) {
	for _, seed := range []string{
		"GET /health {}", "POST /v1/payments/stk-push {\"tenant_id\":\"t\"}",
		"DELETE /v1/audit {}", "POST /v1/webhooks/mpesa/stk not-json",
		"GET /v1/payments?rail=🤯 {}", "POST /v1/verify/run [1,2,3]",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, request string) {
		hub, err := payments.New(payments.Config{
			AutoMigrate: true, APIAuthToken: "token",
			AllowUnauthenticatedWebhooks: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		defer hub.Close()
		h := api.NewServer(hub)

		parts := strings.SplitN(request, " ", 3)
		method, target, body := http.MethodGet, "/health", ""
		if len(parts) > 0 && parts[0] != "" {
			method = parts[0]
		}
		if len(parts) > 1 {
			target = parts[1]
		}
		if len(parts) > 2 {
			body = parts[2]
		}
		if !strings.HasPrefix(target, "/") {
			target = "/" + target
		}
		req, err := http.NewRequest(method, target, strings.NewReader(body))
		if err != nil {
			return // invalid request line is rejected by net/http, not our API
		}
		req.Header.Set("Authorization", "Bearer token")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code < 100 || rec.Code > 599 {
			t.Fatalf("invalid status %d for %q", rec.Code, request)
		}
		if rec.Header().Get("Cache-Control") != "no-store" || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Fatalf("security headers missing for %q: %v", request, rec.Header())
		}
		if rec.Code >= 300 && rec.Code < 400 {
			return // ServeMux path-cleaning redirects legitimately use HTML
		}
		if req.URL.Path != "/" && !strings.HasPrefix(req.URL.Path, "/ui/") &&
			!strings.HasPrefix(rec.Header().Get("Content-Type"), "application/json") {
			t.Fatalf("non-JSON response for %q: %s", request, rec.Header().Get("Content-Type"))
		}
	})
}
