package gateway

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func FuzzExtendedEndpoints(f *testing.F) {
	for _, seed := range []string{
		`{}`, `null`, `[]`, `{"ResponseCode":"0","ResultCode":"0","ConversationID":"AG1"}`,
		`{"ResponseCode":123}`, `{"ResultCode":{"x":1}}`, `{"ResponseCode":"1","ResponseDescription":"bad"}`,
	} {
		f.Add(seed)
	}
	var body atomic.Value
	body.Store(`{"ResponseCode":"0","ResultCode":"0","ConversationID":"AG1"}`)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(body.Load().(string)))
	}))
	defer srv.Close()

	f.Fuzz(func(t *testing.T, raw string) {
		body.Store(raw)
		mp := NewMpesaDaraja(MpesaConfig{BaseURL: srv.URL, ConsumerKey: "k", ConsumerSecret: "s", ShortCode: "1"})
		mp.cachedTok, mp.tokExpires = "tok", time.Now().Add(time.Hour)
		air := NewAirtelMoney(AirtelConfig{BaseURL: srv.URL, Token: "tok"})
		ctx := context.Background()
		calls := []func() (any, error){
			func() (any, error) { return mp.QuerySTKPush(ctx, "ws_CO_1") },
			func() (any, error) {
				return mp.RegisterC2BURLs(ctx, C2BRegisterRequest{ShortCode: "1", ConfirmationURL: "https://cb.ke"})
			},
			func() (any, error) {
				return mp.SimulateC2B(ctx, C2BSimulateRequest{ShortCode: "1", MSISDN: "0712345678", AmountCents: 10000})
			},
			func() (any, error) { return mp.SendB2B(ctx, B2BRequest{RecipientShortCode: "2", AmountCents: 10000}) },
			func() (any, error) {
				return mp.Reverse(ctx, ReversalRequest{TransactionID: "T1", ReversalType: ReversalFull})
			},
			func() (any, error) { return mp.TransactionStatus(ctx, TransactionStatusRequest{TransactionID: "T1"}) },
			func() (any, error) { return mp.AccountBalance(ctx, AccountBalanceRequest{}) },
			func() (any, error) { return air.QueryTransaction(ctx, "0712345678", "AT1") },
			func() (any, error) { return air.QueryBalance(ctx, "0712345678") },
		}
		for _, call := range calls {
			res, err := call()
			if err == nil && res == nil {
				t.Fatalf("nil response with nil error for %q", raw)
			}
		}
	})
}

func FuzzCallbackParsers(f *testing.F) {
	for _, seed := range []string{
		"", "{}", "null", `{"Body":{"stkCallback":{"CheckoutRequestID":"ws","ResultCode":0}}}`,
		`{"TransID":"T","TransAmount":"1500.50"}`, `{"transaction":{"id":"AT","status":"SUCCESS","amount":"10.00"}}`,
		`{"Result":{"ConversationID":"AG","ResultCode":"not-a-number"}}`,
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		b := []byte(raw)
		if cb, err := ParseSTKCallback(b); err == nil && cb == nil {
			t.Fatal("ParseSTKCallback returned nil, nil")
		}
		if cb, err := ParseC2BCallback(b); err == nil && cb == nil {
			t.Fatal("ParseC2BCallback returned nil, nil")
		}
		if cb, err := ParseResultCallback(b); err == nil && cb == nil {
			t.Fatal("ParseResultCallback returned nil, nil")
		}
		if cb, err := ParseAirtelCallback(b); err == nil && cb == nil {
			t.Fatal("ParseAirtelCallback returned nil, nil")
		}
		if c, err := parseKESAmountToCents(raw); err == nil && c < 0 && !strings.HasPrefix(strings.TrimSpace(raw), "-") {
			t.Fatalf("unexpected negative amount %d from %q", c, raw)
		}
		_ = amountStringFromCents(int64(len(raw)))
		_ = VerifyCardWebhookSignature("secret", b, raw)
	})
}
