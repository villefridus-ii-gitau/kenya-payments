package gateway

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestDarajaAirtelAndCardGateways(t *testing.T) {
	ctx := context.Background()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/oauth/v1/generate":
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "daraja_tok_1"})
		case "/mpesa/stkpush/v1/processrequest":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"MerchantRequestID": "MR1", "CheckoutRequestID": "ws_CO_TEST_1", "ResponseCode": "0",
			})
		case "/mpesa/b2c/v3/paymentrequest":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ConversationID": "AG_1", "OriginatorConversationID": "pay_out_1", "ResponseCode": "0",
			})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"authorization_url": "https://pay.ke/1"})
		}
	}))
	defer srv.Close()

	mp := NewMpesaDaraja(MpesaConfig{
		BaseURL: srv.URL, ConsumerKey: "ck", ConsumerSecret: "cs", ShortCode: "174379", Passkey: "pk", CallbackURL: "https://cb.ke",
	})
	stk, err := mp.InitiateSTKPush(ctx, STKRequest{MSISDN: "0712345678", AmountKES: 500, AccountRef: "INV1", Description: "Care"})
	if err != nil || stk.CheckoutRequestID != "ws_CO_TEST_1" {
		t.Fatalf("STK Push failed: %+v err=%v", stk, err)
	}
	b2c, err := mp.SendB2C(ctx, B2CRequest{PayoutID: "pay_out_1", MSISDN: "0722112233", AmountKES: 1200, Remarks: "Shift"})
	if err != nil || b2c.ConversationID != "AG_1" {
		t.Fatalf("B2C failed: %+v err=%v", b2c, err)
	}

	rawCB := []byte(`{"Body":{"stkCallback":{"MerchantRequestID":"MR1","CheckoutRequestID":"ws_CO_TEST_1","ResultCode":0,"ResultDesc":"Success","CallbackMetadata":{"Item":[{"Name":"Amount","Value":500},{"Name":"MpesaReceiptNumber","Value":"QWE8812AB"},{"Name":"PhoneNumber","Value":254712345678}]}}}}`)
	parsed, err := ParseSTKCallback(rawCB)
	if err != nil || parsed.MpesaReceipt != "QWE8812AB" || parsed.ResultCode != 0 {
		t.Fatalf("ParseSTKCallback failed: %+v err=%v", parsed, err)
	}

	air := NewAirtelMoney(AirtelConfig{BaseURL: srv.URL, Token: "t"})
	if r, err := air.InitiateSTKPush(ctx, STKRequest{PaymentID: "p2", MSISDN: "0733112233", AmountKES: 100}); err != nil || r.Provider != "airtel_money_ke" {
		t.Fatalf("Airtel failed: %+v err=%v", r, err)
	}

	sig := SignCardWebhookHMAC256("cardsec", []byte(`{"event":"charge.success"}`))
	if !VerifyCardWebhookSignature("cardsec", []byte(`{"event":"charge.success"}`), sig) || VerifyCardWebhookSignature("cardsec", []byte(`{}`), "deadbeef") {
		t.Fatalf("Card HMAC check failed")
	}
}
