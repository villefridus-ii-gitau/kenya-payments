package main

import (
	"context"
	"encoding/json"
	"fmt"

	sdk "github.com/villefridus-ii-gitau/kenya-payments/sdk/go"
)

func main() {
	hub, _ := sdk.NewHub(sdk.Config{AutoMigrate: true})
	defer hub.Close()
	ctx := context.Background()

	// Invoice combining medical VAT-exempt line & 16% VAT supply line
	inv, err := hub.Engine.CreateInvoice(ctx, sdk.CreateInvoiceRequest{
		TenantID: "gck", CustomerID: "P100", CustomerName: "Jane Wanjiku", SupplierKRAPIN: "P051234567X",
		Lines: []sdk.InvoiceLine{
			{Description: "Home Nursing Care (Exempt)", Quantity: 1, UnitPriceCents: 100000, VATExempt: true},
			{Description: "Wound Care Supplies (16% VAT)", Quantity: 1, UnitPriceCents: 100000, VATExempt: false},
		},
	})
	if err != nil {
		panic(err)
	}
	fmt.Printf("1. Invoice %s subtotal=%d vat=%d total=%d\n", inv.InvoiceNumber, inv.SubtotalCents, inv.VATCents, inv.TotalCents)

	pi, _ := hub.Engine.InitiateSTKPush(ctx, sdk.STKPushRequest{
		TenantID: "gck", OrderReference: inv.InvoiceNumber, InvoiceID: inv.ID, Phone: "0712345678", AmountCents: inv.TotalCents,
	})
	cb, _ := json.Marshal(map[string]any{"Body": map[string]any{"stkCallback": map[string]any{
		"CheckoutRequestID": pi.CheckoutRequestID, "ResultCode": 0,
		"CallbackMetadata": map[string]any{"Item": []map[string]any{{"Name": "MpesaReceiptNumber", "Value": "REC771122"}}},
	}}})
	_, _, _ = hub.Engine.HandleMpesaSTKCallback(ctx, cb)

	rep, _ := hub.Reconcile.Reconcile(ctx, "gck", "mpesa", []sdk.StatementLine{
		{ExternalRef: "REC771122", AmountCents: inv.TotalCents},
		{ExternalRef: "UNTRACKED_01", AmountCents: 50000},
	})
	fmt.Printf("2. Reconciliation: matched=%d missingInVault=%d\n", rep.MatchedCount, rep.MissingInVault)
}
