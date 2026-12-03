package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/villefridus-ii-gitau/kenya-payments/money"
)

func TestMpesaFullEndpointSurface(t *testing.T) {
	ctx := context.Background()
	paths := make(chan string, 64)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case paths <- r.URL.Path:
		default:
		}
		w.Header().Set("Content-Type", "application/json")
		checkFields := func(want map[string]string) {
			t.Helper()
			var body map[string]string
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
				return
			}
			for key, expected := range want {
				if got, ok := body[key]; !ok || got != expected {
					t.Errorf("%s %s = %q, want %q", r.URL.Path, key, got, expected)
				}
			}
		}
		switch r.URL.Path {
		case "/oauth/v1/generate":
			_, _ = w.Write([]byte(`{"access_token":"tok","expires_in":3599}`))
		case "/mpesa/stkpushquery/v1/query":
			_, _ = w.Write([]byte(`{"ResponseCode":"0","ResultCode":"0","CheckoutRequestID":"ws_CO_X"}`))
		case "/mpesa/c2b/v1/registerurl":
			_, _ = w.Write([]byte(`{"ConversationID":"AG_C2B","ResponseCode":"0"}`))
		case "/mpesa/c2b/v1/simulate":
			_, _ = w.Write([]byte(`{"ConversationID":"AG_SIM","ResponseCode":"0"}`))
		case "/mpesa/b2b/v1/paymentrequest":
			checkFields(map[string]string{
				"Initiator": "init", "CommandID": "BusinessPayBill", "PartyB": "600000",
				"SenderIdentifierType": "4", "RecieverIdentifierType": "4", "AccountReference": "INV-B2B",
			})
			_, _ = w.Write([]byte(`{"ConversationID":"AG_B2B","OriginatorConverstionID":"b2b-1","ResponseCode":"0"}`))
		case "/mpesa/reversal/v1/request":
			_, _ = w.Write([]byte(`{"ConversationID":"AG_REV","ResponseCode":"0"}`))
		case "/mpesa/transactionstatus/v1/query":
			checkFields(map[string]string{
				"Initiator": "init", "IdentifierType": "4", "TransactionID": "", "OriginalConversationID": "AG_B2B",
			})
			_, _ = w.Write([]byte(`{"ConversationID":"AG_STS","ResponseCode":"0"}`))
		case "/mpesa/accountbalance/v1/query":
			checkFields(map[string]string{"Initiator": "init", "IdentifierType": "4", "PartyA": "174379"})
			_, _ = w.Write([]byte(`{"ConversationID":"AG_BAL","ResponseCode":"0"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"errorCode":"NOT_FOUND","errorMessage":"unknown"}`))
		}
	}))
	defer srv.Close()

	mp := NewMpesaDaraja(MpesaConfig{
		BaseURL: srv.URL, ConsumerKey: "ck", ConsumerSecret: "cs", ShortCode: "174379",
		Passkey: "pk", InitiatorName: "init", SecurityCredential: "sec",
		B2CResultURL: "https://cb.ke/result", B2CTimeoutURL: "https://cb.ke/timeout",
	})

	q, err := mp.QuerySTKPush(ctx, "ws_CO_X")
	if err != nil || !q.Settled || q.ResultCode != 0 {
		t.Fatalf("QuerySTKPush: %+v err=%v", q, err)
	}
	reg, err := mp.RegisterC2BURLs(ctx, C2BRegisterRequest{ShortCode: "174379", ConfirmationURL: "https://cb.ke/confirm"})
	if err != nil || reg.ResponseCode != "0" {
		t.Fatalf("RegisterC2BURLs: %+v err=%v", reg, err)
	}
	sim, err := mp.SimulateC2B(ctx, C2BSimulateRequest{MSISDN: "0712345678", AmountCents: 150000, BillRefNumber: "INV-1"})
	if err != nil || sim.ResponseCode != "0" {
		t.Fatalf("SimulateC2B: %+v err=%v", sim, err)
	}
	b2b, err := mp.SendB2B(ctx, B2BRequest{
		OriginatorConversationID: "b2b-1", RecipientShortCode: "600000", AmountCents: 50000,
		CommandID: "BusinessPayBill", AccountReference: "INV-B2B",
	})
	if err != nil || b2b.ConversationID != "AG_B2B" || b2b.OriginatorConversationID != "b2b-1" {
		t.Fatalf("SendB2B: %+v err=%v", b2b, err)
	}
	rev, err := mp.Reverse(ctx, ReversalRequest{TransactionID: "RKT1", ReversalType: ReversalFull})
	if err != nil || rev.ConversationID != "AG_REV" {
		t.Fatalf("Reverse: %+v err=%v", rev, err)
	}
	sts, err := mp.TransactionStatus(ctx, TransactionStatusRequest{OriginalConversationID: "AG_B2B"})
	if err != nil || sts.ConversationID != "AG_STS" {
		t.Fatalf("TransactionStatus: %+v err=%v", sts, err)
	}
	bal, err := mp.AccountBalance(ctx, AccountBalanceRequest{})
	if err != nil || bal.ConversationID != "AG_BAL" {
		t.Fatalf("AccountBalance: %+v err=%v", bal, err)
	}

	want := map[string]bool{
		"/oauth/v1/generate": false, "/mpesa/stkpushquery/v1/query": false,
		"/mpesa/c2b/v1/registerurl": false, "/mpesa/c2b/v1/simulate": false,
		"/mpesa/b2b/v1/paymentrequest": false, "/mpesa/reversal/v1/request": false,
		"/mpesa/transactionstatus/v1/query": false, "/mpesa/accountbalance/v1/query": false,
	}
	close(paths)
	for p := range paths {
		if _, ok := want[p]; ok {
			want[p] = true
		}
	}
	for p, seen := range want {
		if !seen {
			t.Errorf("endpoint %s was not called", p)
		}
	}
}

func TestAirtelFullEndpointSurface(t *testing.T) {
	ctx := context.Background()
	paths := make(chan string, 32)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case paths <- r.URL.Path:
		default:
		}
		if strings.HasSuffix(r.URL.Path, "/auth/v1/token") {
			_, _ = w.Write([]byte(`{"access_token":"airtel_tok","expires_in":3600}`))
			return
		}
		if strings.Contains(r.URL.Path, "/balance") {
			_, _ = w.Write([]byte(`{"balance":"1234.50","currency":"KES"}`))
			return
		}
		if strings.Contains(r.URL.Path, "/transactions/") {
			_, _ = w.Write([]byte(`{"transaction":{"id":"AT123","status":"SUCCESSFUL","amount":"1000.00","currency":"KES"}}`))
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	air := NewAirtelMoney(AirtelConfig{
		BaseURL: srv.URL, ClientID: "cid", ClientSecret: "secret", WebhookSecret: "whsec",
	})
	stk, err := air.InitiateSTKPush(ctx, STKRequest{PaymentID: "p1", MSISDN: "0712345678", AmountKES: 1000, AccountRef: "ORD-1"})
	if err != nil || stk.Provider != "airtel_money_ke" {
		t.Fatalf("Airtel STK: %+v err=%v", stk, err)
	}
	po, err := air.Disburse(ctx, AirtelPayoutRequest{PayoutID: "po1", MSISDN: "0722112233", AmountCents: 100000})
	if err != nil || po.TransactionID != "po1" {
		t.Fatalf("Disburse: %+v err=%v", po, err)
	}
	refund, err := air.Refund(ctx, AirtelRefundRequest{OriginalTransactionID: "AT123", AmountCents: 50000})
	if err != nil || refund.Status != "pending" {
		t.Fatalf("Refund: %+v err=%v", refund, err)
	}
	status, err := air.QueryTransaction(ctx, "0712345678", "AT123")
	if err != nil || status.AmountCents != 100000 || status.Status != "SUCCESSFUL" {
		t.Fatalf("QueryTransaction: %+v err=%v", status, err)
	}
	balance, err := air.QueryBalance(ctx, "0712345678")
	if err != nil || balance.BalanceCents != 123450 {
		t.Fatalf("QueryBalance: %+v err=%v", balance, err)
	}

	close(paths)
	var seen []string
	for p := range paths {
		seen = append(seen, p)
	}
	joined := strings.Join(seen, " ")
	for _, want := range []string{"/auth/v1/token", "/merchant/v1/payments/", "/payments/v1/disbursements/", "/merchant/v1/refund/", "/transactions/AT123", "/balance"} {
		if !strings.Contains(joined, want) {
			t.Errorf("Airtel endpoint %s not called; saw %s", want, joined)
		}
	}
}

func TestProviderErrorNormalization(t *testing.T) {
	err := parseProviderError("mpesa", "/stk", 400, []byte(`{"ResponseCode":"1","ResponseDescription":"Invalid request"}`))
	pe, ok := err.(*ProviderError)
	if !ok || pe.Code != "1" || pe.Message != "Invalid request" || pe.StatusCode != 400 {
		t.Fatalf("normalized error = %+v", err)
	}
	if !strings.Contains(err.Error(), "Invalid request") {
		t.Fatalf("error text = %q", err.Error())
	}
}

func TestAmountHelpersExact(t *testing.T) {
	cases := map[string]int64{
		"1500": 150000, "1500.5": 150050, "1,500.50": 150050, "0.07": 7,
	}
	for raw, want := range cases {
		got, err := parseKESAmountToCents(raw)
		if err != nil || got != want {
			t.Errorf("parseKESAmountToCents(%q) = %d, %v; want %d", raw, got, err, want)
		}
	}
	if got := amountStringFromCents(150050); got != "1500.50" {
		t.Fatalf("amountStringFromCents = %q", got)
	}
	if _, err := parseKESAmountToCents("1500.555"); err == nil {
		t.Fatal("expected error for >2 decimal places")
	}
}

func TestParseCallbacks(t *testing.T) {
	c2b, err := ParseC2BCallback([]byte(`{"TransactionType":"CustomerPayBillOnline","TransID":"RKT9","TransAmount":"1500.50","BillRefNumber":"INV-9","MSISDN":"254712345678"}`))
	if err != nil || c2b.AmountCents != 150050 || c2b.TransactionID != "RKT9" {
		t.Fatalf("ParseC2BCallback: %+v err=%v", c2b, err)
	}
	res, err := ParseB2CResult([]byte(`{"Result":{"OriginatorConversationID":"O1","ConversationID":"AG1","TransactionID":"T1","ResultCode":0,"ResultDesc":"Success","ResultParameters":{"ResultParameter":[{"Key":"TransactionAmount","Value":1000}]}}}`))
	if err != nil || !res.Succeeded() || res.Param("TransactionAmount") != "1000" || res.Kind != "b2c" {
		t.Fatalf("ParseB2CResult: %+v err=%v", res, err)
	}
	airtel, err := ParseAirtelCallback([]byte(`{"transaction":{"id":"AT9","status":"SUCCESSFUL","amount":"1000.00","currency":"KES"}}`))
	if err != nil || !airtel.Succeeded() || airtel.AmountCents != 100000 {
		t.Fatalf("ParseAirtelCallback: %+v err=%v", airtel, err)
	}
	if _, err := ParseC2BCallback([]byte(`{}`)); err == nil {
		t.Fatal("expected error for empty C2B callback")
	}
}

func TestRateCacheAndValidation(t *testing.T) {
	air := NewAirtelMoney(AirtelConfig{BaseURL: "http://example.ke", Token: "static"})
	tok, err := air.getOAuthToken(context.Background())
	if err != nil || tok != "static" {
		t.Fatalf("static token: %q %v", tok, err)
	}
	if _, err := air.QueryTransaction(context.Background(), "0712345678", ""); err == nil {
		t.Fatal("expected validation error for empty transaction ID")
	}
	if _, err := NewMpesaDaraja(MpesaConfig{}).RegisterC2BURLs(context.Background(), C2BRegisterRequest{ResponseType: "Bogus"}); err == nil {
		t.Fatal("expected validation error for invalid response type")
	}
	if _, err := NewMpesaDaraja(MpesaConfig{}).Reverse(context.Background(), ReversalRequest{TransactionID: "T", ReversalType: ReversalPartial}); err == nil {
		t.Fatal("expected validation error for partial reversal without amount")
	}
	if parsed, err := money.NormalizeKenyanMSISDN("0712345678"); err != nil || parsed != "254712345678" {
		t.Fatalf("phone normalization: %q %v", parsed, err)
	}
	_ = fmt.Sprint(json.Number("1"))
}
