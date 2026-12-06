package gateway

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestNilAndZeroGatewayAdaptersNeverPanic(t *testing.T) {
	ctx := context.Background()
	var mp *MpesaDaraja
	if _, err := mp.InitiateSTKPush(ctx, STKRequest{AmountKES: 100, MSISDN: "0712345678"}); err == nil {
		t.Fatal("nil MpesaDaraja must error")
	}
	if _, err := mp.QuerySTKPush(ctx, "ws_1"); err == nil {
		t.Fatal("nil MpesaDaraja query must error")
	}
	if _, ts := mp.Password(time.Now()); ts == "" {
		t.Fatal("nil MpesaDaraja Password must still format the timestamp")
	}
	// Zero-value adapter used to panic inside the token-refresh goroutine
	// (nil *http.Client); it must now return an error.
	if _, err := (&MpesaDaraja{}).InitiateSTKPush(ctx, STKRequest{AmountKES: 100, MSISDN: "0712345678", PaymentID: "p1"}); err == nil {
		t.Fatal("zero MpesaDaraja must error, not panic or succeed")
	}
	var ag *AirtelMoney
	if _, err := ag.InitiateSTKPush(ctx, STKRequest{AmountKES: 100, MSISDN: "0712345678"}); err == nil {
		t.Fatal("nil AirtelMoney must error")
	}
	if ag.VerifyCallback([]byte("x"), "sig") {
		t.Fatal("nil AirtelMoney must not verify callbacks")
	}
	var cg *CardGateway
	if _, err := cg.InitCheckout(ctx, CardCheckoutRequest{AmountCents: 100}); err == nil {
		t.Fatal("nil CardGateway must error")
	}
	if name := cg.Name(); name != "card_gateway" {
		t.Fatalf("nil CardGateway Name = %q", name)
	}
	var mock *MockGateway
	if _, err := mock.InitiateSTKPush(ctx, STKRequest{}); err == nil {
		t.Fatal("nil MockGateway must error")
	}
	var pe *ProviderError
	if pe.Error() == "" {
		t.Fatal("nil ProviderError.Error must be non-empty")
	}
	var verifier *PaystackWebhookVerifier
	if verifier.Verify([]byte("x"), "sig", "", time.Now()) {
		t.Fatal("nil Paystack verifier must reject")
	}
	// Nil contexts must not panic any adapter entry point.
	mpesa := NewMpesaDaraja(MpesaConfig{BaseURL: "https://api.example.com", ConsumerKey: "k", ConsumerSecret: "s", ShortCode: "174379"})
	if _, err := mpesa.InitiateSTKPush(nil, STKRequest{AmountKES: 0}); err == nil {
		t.Fatal("invalid amount must still error with nil ctx")
	}
	if _, err := mpesa.QuerySTKPush(nil, " "); err == nil {
		t.Fatal("blank checkout ID must error with nil ctx")
	}
	airtel := NewAirtelMoney(AirtelConfig{Token: "tok", BaseURL: "https://api.example.com"})
	if _, err := airtel.InitiateSTKPush(nil, STKRequest{AmountKES: -1, MSISDN: "0712345678"}); err == nil {
		t.Fatal("invalid Airtel amount must error with nil ctx")
	}
}

func TestCallbackIntegrityHardening(t *testing.T) {
	// STK: NaN/Inf amounts, duplicates with differing values, oversized.
	nanCB := []byte(`{"Body":{"stkCallback":{"CheckoutRequestID":"W1","ResultCode":0,"CallbackMetadata":{"Item":[{"Name":"Amount","Value":"NaN"}]}}}}`)
	if _, err := ParseSTKCallback(nanCB); err == nil {
		t.Fatal("NaN STK amount must be rejected by the parser")
	}
	dupCB := []byte(`{"Body":{"stkCallback":{"CheckoutRequestID":"W1","ResultCode":0,"CallbackMetadata":{"Item":[{"Name":"Amount","Value":100},{"Name":" amount ","Value":999}]}}}}`)
	if _, err := ParseSTKCallback(dupCB); err == nil {
		t.Fatal("conflicting duplicate Amount items must be rejected")
	}
	okCB := []byte(`{"Body":{"stkCallback":{"CheckoutRequestID":" W1 ","ResultCode":0,"CallbackMetadata":{"Item":[{"Name":"Amount","Value":"1,500.00"},{"Name":"MpesaReceiptNumber","Value":"R1"}]}}}}`)
	cb, err := ParseSTKCallback(okCB)
	if err != nil || !cb.AmountPresent || cb.AmountKES != 1500 || cb.CheckoutRequestID != "W1" {
		t.Fatalf("grouped amount/trimmed ID = %+v err=%v", cb, err)
	}
	noAmountCB := []byte(`{"Body":{"stkCallback":{"CheckoutRequestID":"W1","ResultCode":0,"CallbackMetadata":{"Item":[{"Name":"MpesaReceiptNumber","Value":"R1"}]}}}}`)
	cb, err = ParseSTKCallback(noAmountCB)
	if err != nil || cb.AmountPresent {
		t.Fatalf("absent amount must be tracked, got %+v err=%v", cb, err)
	}
	huge := append([]byte(`{"Body":{"stkCallback":{"CheckoutRequestID":"`), []byte(strings.Repeat("x", (1<<20)+1))...)
	if _, err := ParseSTKCallback(huge); err == nil {
		t.Fatal("oversized STK callback must be rejected")
	}
	// Result params: duplicate conflicting keys and case-variant amounts.
	dupRes := []byte(`{"Result":{"ConversationID":"C1","ResultCode":0,"ResultParameters":{"ResultParameter":[{"Key":"TransactionAmount","Value":"100"},{"Key":" transactionamount ","Value":"999"}]}}}`)
	if _, err := ParseResultCallback(dupRes); err == nil {
		t.Fatal("conflicting duplicate result parameters must be rejected")
	}
	lowerRes := []byte(`{"Result":{"ConversationID":"C1","ResultCode":0,"ResultParameters":{"ResultParameter":[{"Key":"transactionamount","Value":"100.00"}]}}}`)
	res, err := ParseResultCallback(lowerRes)
	if err != nil {
		t.Fatal(err)
	}
	if cents, present, err := res.AmountCents("TransactionAmount"); err != nil || !present || cents != 10000 {
		t.Fatalf("case-variant amount lookup = %d %v %v", cents, present, err)
	}
	// C2B: bogus callback type, conflicting amount aliases, non-KES.
	if _, err := ParseC2BCallback([]byte(`{"CallbackType":"Bogus","TransID":"T1","TransAmount":"100.00"}`)); err == nil {
		t.Fatal("bogus C2B CallbackType must not settle as Confirmation")
	}
	if _, err := ParseC2BCallback([]byte(`{"TransID":"T1","TransAmount":"100.00","TransAmountNumeric":"999.99"}`)); err == nil {
		t.Fatal("conflicting C2B amount aliases must be rejected")
	}
	if _, err := ParseC2BCallback([]byte(`{"TransID":"T1","TransAmount":"100.00","Currency":"USD"}`)); err == nil {
		t.Fatal("non-KES C2B currency must be rejected")
	}
	// Airtel: bool/object IDs are not identifiers; amount presence tracked;
	// unknown statuses are neither success nor failure.
	if _, err := ParseAirtelCallback([]byte(`{"transactionId":true,"status":"SUCCESS"}`)); err == nil {
		t.Fatal("boolean Airtel transaction ID must be rejected")
	}
	acb, err := ParseAirtelCallback([]byte(`{"transaction":{"id":"AT1","status":"SUCCESFUL"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if acb.AmountPresent || acb.Succeeded() || acb.Failed() {
		t.Fatalf("unknown status must be neither succeeded nor failed: %+v", acb)
	}
	failed, _ := ParseAirtelCallback([]byte(`{"transaction":{"id":"AT1","status":"TF"}}`))
	if !failed.Failed() || failed.Succeeded() {
		t.Fatalf("TF must be a recognized failure: %+v", failed)
	}
}

func TestDirectGatewayValidationAndStrictResponses(t *testing.T) {
	ctx := context.Background()
	// Local validation must fire before any network call.
	mp := NewMpesaDaraja(MpesaConfig{BaseURL: "https://api.example.com", ConsumerKey: "k", ConsumerSecret: "s", ShortCode: "174379"})
	if _, err := mp.SendB2B(ctx, B2BRequest{RecipientShortCode: "600000", AmountCents: 100000, CommandID: "BusinessPaymen"}); err == nil || !strings.Contains(err.Error(), "invalid B2B command ID") {
		t.Fatalf("bad B2B command err = %v", err)
	}
	if _, err := mp.SimulateC2B(ctx, C2BSimulateRequest{MSISDN: "0712345678", AmountCents: 150050}); err == nil {
		t.Fatal("fractional-cent C2B simulation must be rejected")
	}
	if _, err := mp.SendB2C(ctx, B2CRequest{AmountKES: 100, MSISDN: "0712345678", CommandID: "Whatever"}); err == nil {
		t.Fatal("unknown B2C command must be rejected")
	}
	card := NewCardGateway(CardConfig{Endpoint: "https://gateway.example.com/checkout", SecretKey: "sk"})
	if _, err := card.InitCheckout(ctx, CardCheckoutRequest{Email: "not-an-email", AmountCents: 100, Reference: "r1"}); err == nil {
		t.Fatal("bad card email must be rejected before network")
	}
	if _, err := card.InitCheckout(ctx, CardCheckoutRequest{Email: "a@b.co", AmountCents: 100, Reference: "r1", CallbackURL: "http://evil.example.com/cb"}); err == nil {
		t.Fatal("non-HTTPS card callback URL must be rejected")
	}

	// Strict response handling against a local Daraja/Airtel double.
	mode := "badresult"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(r.URL.Path, "/oauth/"):
			_, _ = w.Write([]byte(`{"access_token":"tok","expires_in":3599}`))
		case strings.Contains(r.URL.Path, "stkpushquery"):
			_, _ = w.Write([]byte(`{"ResponseCode":"0","ResultCode":"abc","CheckoutRequestID":"ws_1"}`))
		case strings.Contains(r.URL.Path, "registerurl"):
			_, _ = w.Write([]byte(`{}`))
		case strings.Contains(r.URL.Path, "paymentrequest"):
			_, _ = w.Write([]byte(`{}`))
		case strings.Contains(r.URL.Path, "/balance"):
			_, _ = w.Write([]byte(`{"currency":"KES"}`))
		case strings.Contains(r.URL.Path, "/transactions/"):
			_, _ = w.Write([]byte(`{"transaction":{"id":"AT1","status":"SUCCESSFUL","amount":"100.00"}}`))
		case strings.Contains(r.URL.Path, "disbursements"):
			if mode == "successfalse" {
				_, _ = w.Write([]byte(`{"success":false,"message":"Insufficient balance"}`))
				return
			}
			_, _ = w.Write([]byte(`{}`))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	defer srv.Close()
	local := NewMpesaDaraja(MpesaConfig{BaseURL: srv.URL, ConsumerKey: "k", ConsumerSecret: "s", ShortCode: "174379"})
	if _, err := local.QuerySTKPush(ctx, "ws_1"); err == nil || !strings.Contains(err.Error(), "ResultCode") {
		t.Fatalf("malformed ResultCode must error, got %v", err)
	}
	if _, err := local.RegisterC2BURLs(ctx, C2BRegisterRequest{ShortCode: "174379", ConfirmationURL: "https://cb.ke/confirm"}); err == nil {
		t.Fatal("empty Daraja acceptance must not be success")
	}
	if _, err := local.SendB2B(ctx, B2BRequest{RecipientShortCode: "600000", AmountCents: 100000}); err == nil {
		t.Fatal("empty B2B response must not be success")
	}
	air := NewAirtelMoney(AirtelConfig{BaseURL: srv.URL, Token: "static"})
	mode = "successfalse"
	if _, err := air.Disburse(ctx, AirtelPayoutRequest{PayoutID: "po1", MSISDN: "0712345678", AmountCents: 100000}); err == nil || !strings.Contains(err.Error(), "Insufficient balance") {
		t.Fatalf("success:false disbursement err = %v", err)
	}
	if _, err := air.QueryBalance(ctx, "0712345678"); err == nil {
		t.Fatal("missing Airtel balance field must error, not read as zero")
	}
	st, err := air.QueryTransaction(ctx, "0712345678", "AT1")
	if err != nil {
		t.Fatal(err)
	}
	if st.ResultCode != "" {
		t.Fatalf("missing Airtel resultCode = %q, want empty (not <nil>)", st.ResultCode)
	}
}

func TestCallbackParsersRejectMalformedFinancialData(t *testing.T) {
	if _, err := ParseC2BCallback([]byte(`{"TransID":"T1","TransAmount":"-100.00"}`)); err == nil {
		t.Fatal("negative C2B amount must be rejected")
	}
	if _, err := ParseC2BCallback([]byte(`{"TransID":"T1","TransAmount":1500}`)); err != nil {
		t.Fatalf("numeric C2B amount should be accepted: %v", err)
	}
	if _, err := ParseResultCallback([]byte(`{"ConversationID":"AG1","ResultCode":"not-a-number"}`)); err == nil {
		t.Fatal("malformed ResultCode must not be treated as success")
	}
	if _, err := ParseResultCallback([]byte(`{"ConversationID":"AG1"}`)); err == nil {
		t.Fatal("missing ResultCode must be rejected")
	}
	if _, err := ParseAirtelCallback([]byte(`{"transaction":{"id":"AT1","status":"SUCCESS","amount":"abc"}}`)); err == nil {
		t.Fatal("malformed Airtel amount must be rejected")
	}
	cb, err := ParseAirtelCallback([]byte(`{"transaction":{"id":"AT1","status":"SUCCESS","amount":"-5.00"}}`))
	if err == nil || cb != nil {
		t.Fatalf("negative Airtel amount must be rejected, got %+v %v", cb, err)
	}
}

func TestSTKCallbackMetadataIsCaseInsensitive(t *testing.T) {
	raw := []byte(`{"Body":{"stkCallback":{"CheckoutRequestID":"ws_CO_1","ResultCode":0.0,"CallbackMetadata":{"Item":[
		{"Name":"amount","Value":"1500.50"},
		{"Name":"mpesaReceiptNumber","Value":"RCPT1"}
	]}}}}`)
	cb, err := ParseSTKCallback(raw)
	if err != nil || cb.MpesaReceipt != "RCPT1" || cb.AmountKES != 1500.5 {
		t.Fatalf("callback = %+v, err=%v", cb, err)
	}
}

func TestExtendedEndpointsRejectTypeConfusedResponses(t *testing.T) {
	body := `{"ResponseCode":"0","ResultCode":"0","ConversationID":"AG1"}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	mp := NewMpesaDaraja(MpesaConfig{BaseURL: srv.URL, ConsumerKey: "k", ConsumerSecret: "s", ShortCode: "1"})
	mp.cachedTok, mp.tokExpires = "tok", time.Now().Add(time.Hour)
	air := NewAirtelMoney(AirtelConfig{BaseURL: srv.URL, Token: "tok"})

	calls := []struct {
		name string
		run  func() error
	}{
		{"stk query", func() error { _, err := mp.QuerySTKPush(context.Background(), "ws_CO_1"); return err }},
		{"c2b register", func() error {
			_, err := mp.RegisterC2BURLs(context.Background(), C2BRegisterRequest{ShortCode: "1", ConfirmationURL: "https://cb.ke"})
			return err
		}},
		{"c2b simulate", func() error {
			_, err := mp.SimulateC2B(context.Background(), C2BSimulateRequest{ShortCode: "1", MSISDN: "0712345678", AmountCents: 10000})
			return err
		}},
		{"b2b", func() error {
			_, err := mp.SendB2B(context.Background(), B2BRequest{RecipientShortCode: "2", AmountCents: 10000})
			return err
		}},
		{"reversal", func() error {
			_, err := mp.Reverse(context.Background(), ReversalRequest{TransactionID: "T1", ReversalType: ReversalFull})
			return err
		}},
		{"status", func() error {
			_, err := mp.TransactionStatus(context.Background(), TransactionStatusRequest{TransactionID: "T1"})
			return err
		}},
		{"balance", func() error { _, err := mp.AccountBalance(context.Background(), AccountBalanceRequest{}); return err }},
		{"airtel status", func() error {
			_, err := air.QueryTransaction(context.Background(), "0712345678", "AT1")
			return err
		}},
		{"airtel balance", func() error { _, err := air.QueryBalance(context.Background(), "0712345678"); return err }},
	}
	for _, malformed := range []string{`null`, `[]`, `{"ResponseCode":123}`, `{"ResultCode":{"x":1}}`, `{"ResponseCode":"1","ResponseDescription":"bad"}`} {
		body = malformed
		for _, call := range calls {
			func() {
				defer func() {
					if rec := recover(); rec != nil {
						t.Fatalf("%s with %s panicked: %v", call.name, malformed, rec)
					}
				}()
				_ = call.run()
			}()
		}
	}
}

func TestCallbacksRejectMissingSuccessSignals(t *testing.T) {
	if _, err := ParseSTKCallback([]byte(`{"Body":{"stkCallback":{"CheckoutRequestID":"ws_CO_1"}}}`)); err == nil {
		t.Error("stkCallback without ResultCode must be rejected")
	}
	if _, err := ParseSTKCallback([]byte(`{"Body":{"stkCallback":{"CheckoutRequestID":"ws_CO_1","ResultCode":null}}}`)); err == nil {
		t.Error("stkCallback with null ResultCode must be rejected")
	}
	airtel, err := ParseAirtelCallback([]byte(`{"transaction":{"id":"AT1","resultCode":"0","amount":"1000.00"}}`))
	if err != nil || !airtel.Succeeded() {
		t.Fatalf("Airtel resultCode 0 should mean success: %+v err=%v", airtel, err)
	}
}

func TestProviderErrorKeepsTypedCodes(t *testing.T) {
	err := parseProviderError("mpesa", "/stk", 400, []byte(`{"ResponseCode":1,"ResponseDescription":"bad\nrequest"}`))
	pe, ok := err.(*ProviderError)
	if !ok {
		t.Fatalf("expected *ProviderError, got %T", err)
	}
	if pe.Code != "1" || pe.Message != "bad request" {
		t.Fatalf("typed provider code lost: %+v", pe)
	}
	err = parseProviderError("airtel", "/pay", 503, []byte(`{"resultCode":0,"resultDesc":"offline"}`))
	pe, ok = err.(*ProviderError)
	if !ok || pe.Code != "0" || pe.Message != "offline" {
		t.Fatalf("result code lost: %+v", err)
	}
}

func TestProviderHelpersHandleBadInputs(t *testing.T) {
	if got := parseKESAmountToCentsMustFail("-0.50"); got != -50 {
		t.Fatalf("negative decimal amount = %d, want -50", got)
	}
	if _, err := parseKESAmountToCents("100000000000000000"); err == nil {
		t.Fatal("overflowing provider amount must be rejected")
	}
	if got := amountStringFromCents(-1); got != "-0.01" {
		t.Fatalf("amountStringFromCents(-1) = %q", got)
	}
	if got := amountStringFromCents(minInt64()); got != "-92233720368547758.08" {
		t.Fatalf("amountStringFromCents(MinInt64) = %q", got)
	}
	if n, err := jsonIntStrict("not-a-number"); err == nil || n != 0 {
		t.Fatalf("jsonIntStrict accepted junk: %d %v", n, err)
	}
}

func parseKESAmountToCentsMustFail(raw string) int64 {
	got, err := parseKESAmountToCents(raw)
	if err != nil {
		panic(err)
	}
	return got
}

func minInt64() int64 { return -1 << 63 }

func TestHTTPClientSurvivesReplacedDefaultTransport(t *testing.T) {
	original := http.DefaultTransport
	defer func() { http.DefaultTransport = original }()
	http.DefaultTransport = &recordingTransport{}
	client := newHTTPClient(0)
	if client == nil || client.Transport == nil {
		t.Fatal("newHTTPClient returned no usable transport")
	}
}

type recordingTransport struct{}

func (recordingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: 200, Body: http.NoBody}, nil
}

func TestWebhookSignaturePrefixCaseInsensitive(t *testing.T) {
	body := []byte(`{"event":"charge.success"}`)
	sig := SignCardWebhookHMAC256("secret", body)
	if !VerifyCardWebhookSignature("secret", body, "SHA256="+sig) {
		t.Fatal("upper-case SHA256 prefix must be accepted")
	}
	if !VerifyCardWebhookSignature("secret", body, "Sha256= "+sig+" ") {
		t.Fatal("mixed-case prefix with whitespace must be accepted")
	}
	if VerifyCardWebhookSignature("", body, sig) {
		t.Fatal("empty secret must fail closed")
	}
	if !bytes.Equal(body, []byte(`{"event":"charge.success"}`)) {
		t.Fatal("body mutated")
	}
}
