package kenyapayments_test

import (
	"context"
	"encoding/json"
	"testing"

	kp "github.com/villefridus-ii-gitau/kenya-payments"
)

func TestSingleImportFullRailSurface(t *testing.T) {
	ctx := context.Background()
	client, err := kp.NewMemoryClient()
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	// M-Pesa extended functions.
	if _, err := client.QuerySTKPush(ctx, "root", "ws_CO_1"); err != nil {
		t.Fatal(err)
	}
	reg, err := client.RegisterC2BURLs(ctx, kp.C2BRegisterRequest{TenantID: "root", ShortCode: "174379"})
	if err != nil || reg.ResponseCode != "0" {
		t.Fatalf("RegisterC2BURLs: %+v err=%v", reg, err)
	}
	sim, err := client.SimulateC2B(ctx, kp.C2BSimulateRequest{TenantID: "root", MSISDN: "0712345678", AmountCents: 10000})
	if err != nil || sim.ResponseCode != "0" {
		t.Fatalf("SimulateC2B: %+v err=%v", sim, err)
	}
	b2b, err := client.InitiateB2B(ctx, kp.B2BRequest{TenantID: "root", RecipientShortCode: "600000", AmountCents: 20000})
	if err != nil || b2b.ResponseCode != "0" {
		t.Fatalf("InitiateB2B: %+v err=%v", b2b, err)
	}
	sts, err := client.TransactionStatus(ctx, kp.TransactionStatusRequest{TenantID: "root", TransactionID: "T1"})
	if err != nil || sts.ResponseCode != "0" {
		t.Fatalf("TransactionStatus: %+v err=%v", sts, err)
	}
	bal, err := client.AccountBalance(ctx, kp.AccountBalanceRequest{TenantID: "root"})
	if err != nil || bal.ResponseCode != "0" {
		t.Fatalf("AccountBalance: %+v err=%v", bal, err)
	}

	// C2B settlement via a single-import callback parser + handler.
	cb, _ := json.Marshal(map[string]any{
		"TransactionType": "CustomerPayBillOnline", "TransID": "ROOT-C2B-1",
		"TransAmount": "1000.00", "BillRefNumber": "INV-ROOT-C2B",
	})
	parsed, err := kp.ParseC2BCallback(cb)
	if err != nil || parsed.AmountCents != 100000 {
		t.Fatalf("ParseC2BCallback: %+v err=%v", parsed, err)
	}
	pay, _, err := client.HandleC2BCallback(ctx, "root", cb)
	if err != nil || pay.Status != kp.StatusSucceeded {
		t.Fatalf("HandleC2BCallback: %+v err=%v", pay, err)
	}
	rev, err := client.ReversePayment(ctx, kp.ReversalRequest{
		TenantID: "root", TransactionID: "ROOT-C2B-1", ReversalType: kp.ReversalFull,
	})
	if err != nil || rev.Status != kp.StatusReversed {
		t.Fatalf("ReversePayment: %+v err=%v", rev, err)
	}

	// Airtel money flows.
	airPay, err := client.AirtelSTKPush(ctx, kp.STKPushRequest{
		TenantID: "root", OrderReference: "AIR-ROOT-1", Phone: "0712345678", AmountCents: 50000,
	})
	if err != nil || airPay.Rail != kp.RailAirtelMoney {
		t.Fatalf("AirtelSTKPush: %+v err=%v", airPay, err)
	}
	airCallback, _ := json.Marshal(map[string]any{"transaction": map[string]any{
		"id": "AIR-ROOT-1", "status": "SUCCESSFUL", "amount": "500.00",
	}})
	settled, _, err := client.HandleAirtelCallback(ctx, "root", airCallback)
	if err != nil || settled.Status != kp.StatusSucceeded {
		t.Fatalf("HandleAirtelCallback: %+v err=%v", settled, err)
	}
	po, err := client.AirtelPayout(ctx, kp.AirtelPayoutRequest{
		TenantID: "root", PayoutID: "air-po-1", RecipientID: "CG-1", MSISDN: "0722112233", AmountCents: 50000,
	})
	if err != nil || po.Status != kp.StatusSucceeded {
		t.Fatalf("AirtelPayout: %+v err=%v", po, err)
	}
	refunded, err := client.AirtelRefund(ctx, kp.AirtelRefundRequest{
		TenantID: "root", OriginalTransactionID: "AIR-ROOT-1", AmountCents: 50000,
	})
	if err != nil || refunded.Status != kp.StatusRefunded {
		t.Fatalf("AirtelRefund: %+v err=%v", refunded, err)
	}
	if _, err := client.AirtelTransactionStatus(ctx, "root", "0712345678", "AIR-ROOT-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := client.AirtelBalance(ctx, "root", "0712345678"); err != nil {
		t.Fatal(err)
	}

	tb, err := client.TrialBalance(ctx, "root", "KES")
	if err != nil || !tb.Balanced {
		t.Fatalf("trial balance: %+v err=%v", tb, err)
	}
	if !kp.VerifyAirtelWebhookSignature("s", []byte("{}"), kp.SignWebhook("s", []byte("{}"))) {
		t.Fatal("Airtel signature verification failed")
	}
}
