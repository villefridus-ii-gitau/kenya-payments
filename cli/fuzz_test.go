package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func FuzzServeAuth(f *testing.F) {
	for _, seed := range []string{"", "Bearer secret", "Bearer wrong", "secret", "🤯"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, header string) {
		next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
		h := bearerAuth("secret", nil)(next)
		req := httptest.NewRequest(http.MethodGet, "/health", nil)
		if header != "" {
			req.Header.Set("Authorization", header)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK && rec.Code != http.StatusUnauthorized {
			t.Fatalf("unexpected status %d", rec.Code)
		}
		if rec.Code == http.StatusOK && header != "Bearer secret" {
			t.Fatalf("unauthorized header %q accepted", header)
		}
	})
}
