package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestC2BHakikishaTokenAndLookup(t *testing.T) {
	const payload = `{"requestId":"lookup-1","timestamp":"1728897681","accountNumber":"INV-0001","shortcode":"600001"}`
	var resolved []string
	cfg := C2BHakikishaConfig{
		ShortCode: "600001", Username: "daraja-client", Password: "test-password", TokenKey: bytes.Repeat([]byte{42}, 32),
		ResolveAccountName: func(_ context.Context, account string) (string, error) {
			resolved = append(resolved, account)
			switch account {
			case "INV-0001":
				return "Amani Test", nil
			case "INV-error":
				return "", errors.New("private data from resolver")
			default:
				return "", nil
			}
		},
	}
	tokenServer, err := NewC2BHakikishaHandler(cfg)
	if err != nil {
		t.Fatal(err)
	}
	lookupReplica, err := NewC2BHakikishaHandler(cfg)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle("/safaricom/", http.StripPrefix("/safaricom", lookupReplica))

	generate := func(path, password string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, path, nil)
		req.SetBasicAuth(cfg.Username, password)
		rec := httptest.NewRecorder()
		tokenServer.ServeHTTP(rec, req)
		return rec
	}
	tokenURL := C2BHakikishaTokenPath + "?grant_type=client_credentials"
	if r := generate(tokenURL, "wrong"); r.Code != http.StatusUnauthorized || !strings.HasPrefix(r.Header().Get("WWW-Authenticate"), "Basic ") {
		t.Fatalf("wrong client credentials = %d %s", r.Code, r.Body)
	}
	for _, path := range []string{C2BHakikishaTokenPath, tokenURL + "&grant_type=client_credentials"} {
		if r := generate(path, cfg.Password); r.Code != http.StatusBadRequest {
			t.Fatalf("invalid grant = %d %s", r.Code, r.Body)
		}
	}
	rec := generate(tokenURL, cfg.Password)
	var token struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   string `json:"expires_in"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &token); err != nil || rec.Code != http.StatusOK || token.AccessToken == "" ||
		token.ExpiresIn != "300" || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("token response = %d, decoding error %v", rec.Code, err)
	}

	lookup := func(bearer, body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/safaricom"+C2BHakikishaLookupPath, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		resp := httptest.NewRecorder()
		mux.ServeHTTP(resp, req)
		return resp
	}
	tampered := []byte(token.AccessToken)
	if tampered[20] == 'A' {
		tampered[20] = 'B'
	} else {
		tampered[20] = 'A'
	}
	for _, tc := range []struct {
		name, bearer, body string
		code               int
	}{
		{"no bearer before parsing", "", "not JSON", http.StatusUnauthorized},
		{"tampered bearer", string(tampered), payload, http.StatusUnauthorized},
		{"other shortcode", token.AccessToken, strings.Replace(payload, "600001", "600002", 1), http.StatusBadRequest},
		{"missing timestamp", token.AccessToken, strings.Replace(payload, "1728897681", "", 1), http.StatusUnprocessableEntity},
		{"oversized body", token.AccessToken, strings.Repeat(" ", c2bHakikishaBodyLimit+1), http.StatusRequestEntityTooLarge},
		{"multiple JSON values", token.AccessToken, payload + "{}", http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := lookup(tc.bearer, tc.body); got.Code != tc.code || got.Header().Get("Cache-Control") != "no-store" {
				t.Fatalf("lookup = %d %s, want %d", got.Code, got.Body, tc.code)
			}
		})
	}
	if len(resolved) != 0 {
		t.Fatal("invalid lookup reached the account resolver")
	}

	rec = lookup(token.AccessToken, payload)
	var account map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &account); err != nil || rec.Code != http.StatusOK ||
		account["accountName"] != "Amani Test" || account["accountNumber"] != "INV-0001" ||
		account["requestId"] != "lookup-1" || account["timestamp"] != "1728897681" || account["shortcode"] != "600001" {
		t.Fatalf("lookup response = %d %s, error %v", rec.Code, rec.Body, err)
	}
	if len(resolved) != 1 || resolved[0] != "INV-0001" {
		t.Fatalf("resolved account numbers = %v", resolved)
	}
	if rec = lookup(token.AccessToken, strings.Replace(payload, "INV-0001", "INV-none", 1)); rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown account = %d %s", rec.Code, rec.Body)
	}
	if rec = lookup(token.AccessToken, strings.Replace(payload, "INV-0001", "INV-error", 1)); rec.Code != http.StatusInternalServerError ||
		strings.Contains(rec.Body.String(), "private data") {
		t.Fatalf("resolver failure = %d %s", rec.Code, rec.Body)
	}
}

func TestC2BHakikishaTokenExpiryAndScope(t *testing.T) {
	cfg := C2BHakikishaConfig{
		ShortCode: "600001", Username: "daraja-client", Password: "test-password", TokenKey: bytes.Repeat([]byte{31}, 32),
		TokenTTL:           2 * time.Minute,
		ResolveAccountName: func(context.Context, string) (string, error) { return "", nil },
	}
	h, err := newC2BHakikisha(cfg)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_728_897_681, 0)
	token, err := h.issueToken(now)
	if err != nil {
		t.Fatal(err)
	}
	if !h.validToken(token, now.Add(cfg.TokenTTL-time.Millisecond)) || h.validToken(token, now.Add(cfg.TokenTTL)) {
		t.Fatal("token expiry was not enforced at its deadline")
	}
	other := cfg
	other.ShortCode = "600002"
	rotated := cfg
	rotated.Password = "rotated"
	for _, modified := range []C2BHakikishaConfig{other, rotated} {
		instance, err := newC2BHakikisha(modified)
		if err != nil {
			t.Fatal(err)
		}
		if instance.validToken(token, now) {
			t.Fatal("token authorized a different shortcode or credentials")
		}
	}
}

func TestC2BHakikishaRequiresProvisioning(t *testing.T) {
	if _, err := NewC2BHakikishaHandler(C2BHakikishaConfig{}); err == nil {
		t.Fatal("empty config must fail")
	}
	cfg := C2BHakikishaConfig{
		ShortCode: "600001", Username: "daraja-client", Password: "test-password",
		ResolveAccountName: func(context.Context, string) (string, error) { return "", nil },
	}
	if _, err := NewC2BHakikishaHandler(cfg); err == nil {
		t.Fatal("missing signing key must fail")
	}
	cfg.TokenKey = bytes.Repeat([]byte{42}, 32)
	cfg.ResolveAccountName = nil
	if _, err := NewC2BHakikishaHandler(cfg); err == nil {
		t.Fatal("missing account resolver must fail")
	}
}
