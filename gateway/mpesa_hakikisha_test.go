package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/villefridus-ii-gitau/kenya-payments/money"
)

func TestDarajaHakikishaWireContracts(t *testing.T) {
	var tokenRequests atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/oauth/v1/generate" {
			tokenRequests.Add(1)
			user, secret, ok := r.BasicAuth()
			if r.Method != http.MethodGet || r.URL.Query().Get("grant_type") != "client_credentials" ||
				!ok || user != "consumer" || secret != "secret" {
				t.Error("unexpected OAuth request")
			}
			_, _ = io.WriteString(w, `{"access_token":"test-token","expires_in":"3599"}`)
			return
		}
		if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer test-token" ||
			r.Header.Get("Content-Type") != "application/json" {
			t.Error("unexpected lookup authentication or HTTP method")
		}
		switch r.URL.Path {
		case "/mpesa/b2c/hakikisha/v1/hakikisha":
			var got map[string]map[string]string
			if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
				t.Error(err)
			}
			id := got["header"]["requestID"]
			_, timestampErr := strconv.ParseInt(got["header"]["timestamp"], 10, 64)
			if len(id) != 36 || timestampErr != nil || len(got) != 2 || len(got["header"]) != 2 || len(got["body"]) != 2 ||
				got["body"]["msisdn"] != "254712345678" || got["body"]["shortcode"] != "600001" {
				t.Errorf("unexpected B2C wire payload: %v", got)
			}
			_, _ = fmt.Fprintf(w, `{"header":{"requestID":%q,"status":"200"},"body":{"firstName":"Amani","middleName":"M***","lastName":"K***"}}`, id)
		case "/sfcverify/v1/query/info":
			var got map[string]string
			if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
				t.Error(err)
			}
			if len(got) != 2 || got["IdentifierType"] != "2" || got["Identifier"] != "060000" {
				t.Errorf("unexpected B2B wire payload: %v", got)
			}
			_, _ = io.WriteString(w, `{"ResponseCode":"4000","OrganizationShortCode":"600000","OrganizationName":"Example Retail","ChargeProfileID":"20013","ConversationID":"org-lookup"}`)
		default:
			t.Errorf("unexpected Daraja path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer upstream.Close()
	mpesa := NewMpesaDaraja(MpesaConfig{
		BaseURL: upstream.URL, ConsumerKey: "consumer", ConsumerSecret: "secret", ShortCode: "174379",
		B2CHakikishaShortCode: "600001", EnableB2BHakikisha: true,
	})
	customer, err := mpesa.B2CHakikisha(t.Context(), B2CHakikishaRequest{Phone: "0712 345 678"})
	if err != nil || customer == nil || customer.DisplayName != "Amani M*** K***" || customer.LastName != "K***" {
		t.Fatalf("B2C lookup = %+v, %v", customer, err)
	}
	org, err := mpesa.B2BHakikisha(t.Context(), B2BHakikishaRequest{IdentifierType: MpesaIdentifierTill, Identifier: "060000"})
	if err != nil || org == nil || org.OrganizationName != "Example Retail" || org.OrganizationShortCode != "600000" || org.ChargeProfileID != "20013" {
		t.Fatalf("B2B lookup = %+v, %v", org, err)
	}
	if n := tokenRequests.Load(); n != 1 {
		t.Fatalf("lookups sent %d OAuth requests, want 1", n)
	}
}

func TestHakikishaRejectsUnverifiedAndRedactsFailures(t *testing.T) {
	for _, tc := range []struct {
		name string
		b2b  bool
		http int
		body string
	}{
		{"wrong request ID", false, 200, `{"header":{"requestID":"wrong","status":200},"body":{"firstName":"private-data"}}`},
		{"B2C rejection", false, 200, `{"header":{"requestID":%q,"status":"400"},"body":{"firstName":"private-data"}}`},
		{"blank name", false, 200, `{"header":{"requestID":%q,"status":"200"},"body":{"firstName":" "}}`},
		{"gateway rejection", false, 403, `{"errorCode":"254712345678","errorMessage":"private-data"}`},
		{"malformed", false, 200, `{"body":"private-data"`},
		{"B2B rejection", true, 200, `{"ResponseCode":"1","OrganizationShortCode":"600000","OrganizationName":"private-data"}`},
		{"wrong Paybill", true, 200, `{"ResponseCode":"4000","OrganizationShortCode":"600001","OrganizationName":"private-data"}`},
		{"missing status", true, 200, `{"OrganizationShortCode":"600000","OrganizationName":"private-data"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/oauth/v1/generate" {
					_, _ = io.WriteString(w, `{"access_token":"test-token","expires_in":3599}`)
					return
				}
				body := tc.body
				if strings.Contains(body, "%q") {
					var req struct {
						Header struct{ RequestID string }
					}
					if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
						t.Error(err)
					}
					body = fmt.Sprintf(body, req.Header.RequestID)
				}
				w.WriteHeader(tc.http)
				_, _ = io.WriteString(w, body)
			}))
			defer upstream.Close()
			mpesa := NewMpesaDaraja(MpesaConfig{
				BaseURL: upstream.URL, B2CHakikishaShortCode: "600001", EnableB2BHakikisha: true,
			})
			var lookupErr error
			if tc.b2b {
				res, err := mpesa.B2BHakikisha(t.Context(), B2BHakikishaRequest{IdentifierType: MpesaIdentifierShortCode, Identifier: "600000"})
				if res != nil {
					t.Fatal("unverified response returned an organization")
				}
				lookupErr = err
			} else {
				res, err := mpesa.B2CHakikisha(t.Context(), B2CHakikishaRequest{Phone: "0712345678"})
				if res != nil {
					t.Fatal("unverified response returned a customer")
				}
				lookupErr = err
			}
			var providerErr *ProviderError
			if !errors.As(lookupErr, &providerErr) {
				t.Fatalf("lookup error = %v, want ProviderError", lookupErr)
			}
			if msg := providerErr.Error(); strings.Contains(msg, "private-data") || strings.Contains(msg, "254712345678") {
				t.Fatalf("lookup error disclosed provider fields: %s", msg)
			}
		})
	}
}

func TestHakikishaDisabledAndInvalidInputs(t *testing.T) {
	mpesa := NewMpesaDaraja(MpesaConfig{})
	if _, err := mpesa.B2CHakikisha(t.Context(), B2CHakikishaRequest{Phone: "0712345678"}); !errors.Is(err, ErrHakikishaUnavailable) {
		t.Fatalf("disabled B2C = %v", err)
	}
	if _, err := mpesa.B2BHakikisha(t.Context(), B2BHakikishaRequest{IdentifierType: "4", Identifier: "600000"}); !errors.Is(err, ErrHakikishaUnavailable) {
		t.Fatalf("disabled B2B = %v", err)
	}
	mpesa = NewMpesaDaraja(MpesaConfig{B2CHakikishaShortCode: "600001", EnableB2BHakikisha: true})
	if _, err := mpesa.B2CHakikisha(t.Context(), B2CHakikishaRequest{Phone: "+44 7700 900 123"}); !errors.Is(err, money.ErrInvalidKenyanPhone) {
		t.Fatalf("invalid phone = %v", err)
	}
	for _, req := range []B2BHakikishaRequest{
		{IdentifierType: "1", Identifier: "600000"},
		{IdentifierType: "4", Identifier: "600a00"},
		{IdentifierType: "2", Identifier: "600 000"},
	} {
		if _, err := mpesa.B2BHakikisha(t.Context(), req); !errors.Is(err, ErrInvalidHakikishaIdentifier) {
			t.Fatalf("invalid identifier = %v", err)
		}
	}
}

func TestDarajaOAuthSharesRefreshAcrossCanceledCaller(t *testing.T) {
	var calls atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			close(started)
		}
		<-release
		_, _ = io.WriteString(w, `{"access_token":"shared","expires_in":"3599"}`)
	}))
	defer upstream.Close()
	mpesa := NewMpesaDaraja(MpesaConfig{BaseURL: upstream.URL})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	canceled := make(chan error, 1)
	go func() {
		_, err := mpesa.getOAuthToken(ctx)
		canceled <- err
	}()
	<-started
	cancel()
	err := <-canceled
	close(release)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("first caller = %v, want cancellation", err)
	}
	const followers = 12
	results := make(chan error, followers)
	for range followers {
		go func() {
			token, err := mpesa.getOAuthToken(t.Context())
			if err == nil && token != "shared" {
				err = errors.New("wrong cached token")
			}
			results <- err
		}()
	}
	for range followers {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	if n := calls.Load(); n != 1 {
		t.Fatalf("concurrent callers made %d OAuth requests, want 1", n)
	}
}
