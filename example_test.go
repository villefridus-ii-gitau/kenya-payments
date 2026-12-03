package kenyapayments_test

import (
	"context"
	"fmt"
	"log"

	kp "github.com/villefridus-ii-gitau/kenya-payments"
)

// Example shows the intended single-import usage of the module.
func Example() {
	ctx := context.Background()

	// One import, one client, no configuration required for an in-memory store.
	client, err := kp.NewMemoryClient()
	if err != nil {
		log.Fatal(err)
	}
	defer client.Close()

	phone, err := kp.NormalizePhone("0712345678")
	if err != nil {
		log.Fatal(err)
	}
	payment, err := client.STKPush(ctx, kp.STKPushRequest{
		TenantID: "demo", OrderReference: "ORD-1", Phone: phone,
		AmountCents: kp.FromMajor(1500),
	})
	if err != nil {
		log.Fatal(err)
	}

	fmt.Println(kp.Format(payment.AmountCents, payment.Currency), payment.Status)
	// Output: KES 1500.00 pending
}

// ExampleCalculateVAT demonstrates the stateless helpers.
func ExampleCalculateVAT() {
	vat, total := kp.CalculateVAT(kp.FromMajor(1000), false)
	fmt.Println(vat, total)
	// Output: 16000 116000
}
