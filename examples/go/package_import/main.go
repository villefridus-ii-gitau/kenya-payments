// Command package_import demonstrates using Kenya Payments as a single-import
// Go package: only the module root is imported.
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

	// Stateless functions.
	phone, err := kp.NormalizePhone("+254 712 345 678")
	if err != nil {
		log.Fatal(err)
	}
	amount := kp.FromMajor(1500) // M-Pesa sends whole shillings
	if err := kp.ValidateAmount(amount); err != nil {
		log.Fatal(err)
	}
	fee, beneficiary := kp.SplitAmount(amount, 500)
	fmt.Printf("%s -> %s (fee=%d beneficiary=%d)\n", phone, kp.Format(amount, "KES"), fee, beneficiary)

	// Stateful client from the same import.
	client, err := kp.NewMemoryClient()
	if err != nil {
		log.Fatal(err)
	}
	defer client.Close()

	pay, err := client.STKPush(ctx, kp.STKPushRequest{
		TenantID: "example", OrderReference: "ORD-PKG-1", Phone: phone,
		AmountCents: amount, PlatformFeeBps: 500, BeneficiaryAccount: "escrow:CG-1",
	})
	if err != nil {
		log.Fatal(err)
	}
	callback, _ := json.Marshal(map[string]any{"Body": map[string]any{"stkCallback": map[string]any{
		"CheckoutRequestID": pay.CheckoutRequestID, "ResultCode": 0,
		"CallbackMetadata": map[string]any{"Item": []map[string]any{
			{"Name": "Amount", "Value": 1500},
			{"Name": "MpesaReceiptNumber", "Value": "PKGEX1"},
		}},
	}}})
	settled, replay, err := client.HandleCallback(ctx, callback)
	if err != nil {
		log.Fatal(err)
	}
	tb, err := client.TrialBalance(ctx, "example", "KES")
	if err != nil {
		log.Fatal(err)
	}
	chain, err := client.VerifyAuditChain(ctx, "example")
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("payment=%s status=%s replay=%v balanced=%v audit_valid=%v\n",
		settled.ID, settled.Status, replay, tb.Balanced, chain.Valid)
}
