// Command full_rails demonstrates every M-Pesa and Airtel Money rail using the
// single-import public API. It runs against deterministic mock providers.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"

	kp "github.com/villefridus-ii-gitau/kenya-payments"
)

func main() {
	ctx := context.Background()
	client, err := kp.NewMemoryClient()
	if err != nil {
		log.Fatal(err)
	}
	defer client.Close()

	const tenant = "rails-demo"
	phone := "0712345678"

	// M-Pesa administrative & transaction endpoints.
	reg, err := client.RegisterC2BURLs(ctx, kp.C2BRegisterRequest{
		TenantID: tenant, ShortCode: "174379", ConfirmationURL: "https://cb.ke/confirm",
		ValidationURL: "https://cb.ke/validate", ResponseType: kp.ResponseTypeCompleted,
	})
	if err != nil {
		log.Fatal(err)
	}
	sim, err := client.SimulateC2B(ctx, kp.C2BSimulateRequest{
		TenantID: tenant, MSISDN: phone, AmountCents: 150000, BillRefNumber: "INV-1",
	})
	if err != nil {
		log.Fatal(err)
	}
	b2b, err := client.InitiateB2B(ctx, kp.B2BRequest{
		TenantID: tenant, RecipientShortCode: "600000", AmountCents: 50000,
	})
	if err != nil {
		log.Fatal(err)
	}
	sts, err := client.TransactionStatus(ctx, kp.TransactionStatusRequest{TenantID: tenant, TransactionID: "RKT1"})
	if err != nil {
		log.Fatal(err)
	}
	bal, err := client.AccountBalance(ctx, kp.AccountBalanceRequest{TenantID: tenant})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("mpesa: register=%s simulate=%s b2b=%s status=%s balance=%s\n",
		reg.ResponseCode, sim.ResponseCode, b2b.ResponseCode, sts.ResponseCode, bal.ResponseCode)

	// M-Pesa C2B settlement followed by a full reversal.
	c2b, _ := json.Marshal(map[string]any{
		"TransactionType": "CustomerPayBillOnline", "TransID": "RKT-C2B-DEMO",
		"TransAmount": "1500.00", "BillRefNumber": "INV-C2B-DEMO",
	})
	pay, _, err := client.HandleC2BCallback(ctx, tenant, c2b)
	if err != nil {
		log.Fatal(err)
	}
	rev, err := client.ReversePayment(ctx, kp.ReversalRequest{
		TenantID: tenant, TransactionID: "RKT-C2B-DEMO", ReversalType: kp.ReversalFull,
	})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("c2b: payment=%s status=%s -> reversal=%s\n", pay.ID, pay.Status, rev.Status)

	// Airtel Money collection, callback, payout and refund.
	airPay, err := client.AirtelSTKPush(ctx, kp.STKPushRequest{
		TenantID: tenant, OrderReference: "AIR-DEMO-1", Phone: phone, AmountCents: 100000,
	})
	if err != nil {
		log.Fatal(err)
	}
	airCB, _ := json.Marshal(map[string]any{"transaction": map[string]any{
		"id": "AIR-DEMO-1", "status": "SUCCESSFUL", "amount": "1000.00", "currency": "KES",
	}})
	settled, _, err := client.HandleAirtelCallback(ctx, tenant, airCB)
	if err != nil {
		log.Fatal(err)
	}
	po, err := client.AirtelPayout(ctx, kp.AirtelPayoutRequest{
		TenantID: tenant, PayoutID: "air-po-demo", RecipientID: "CG-1", MSISDN: "0722112233", AmountCents: 50000,
	})
	if err != nil {
		log.Fatal(err)
	}
	refunded, err := client.AirtelRefund(ctx, kp.AirtelRefundRequest{
		TenantID: tenant, OriginalTransactionID: "AIR-DEMO-1", AmountCents: 100000,
	})
	if err != nil {
		log.Fatal(err)
	}
	tb, err := client.TrialBalance(ctx, tenant, "KES")
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("airtel: payment=%s status=%s payout=%s refund=%s balanced=%v\n",
		airPay.ID, settled.Status, po.Status, refunded.Status, tb.Balanced)
}
