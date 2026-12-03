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

	pi, err := hub.Engine.InitiateSTKPush(ctx, sdk.STKPushRequest{
		TenantID: "gck", OrderReference: "SHIFT-88", Phone: "0712345678",
		AmountCents: 200000, PlatformFeeBps: 500, BeneficiaryAccount: "escrow:CG-88",
	})
	if err != nil {
		panic(err)
	}

	cb, _ := json.Marshal(map[string]any{"Body": map[string]any{"stkCallback": map[string]any{
		"MerchantRequestID": pi.MerchantRequestID, "CheckoutRequestID": pi.CheckoutRequestID,
		"ResultCode": 0, "ResultDesc": "Success",
		"CallbackMetadata": map[string]any{"Item": []map[string]any{
			{"Name": "Amount", "Value": 2000}, {"Name": "MpesaReceiptNumber", "Value": "RKT889900"},
		}},
	}}})
	settled, _, err := hub.Engine.HandleMpesaSTKCallback(ctx, cb)
	if err != nil {
		panic(err)
	}
	fmt.Printf("1. Settled M-Pesa receipt=%s platformFee=%d beneficiary=%d\n", settled.ExternalRef, settled.PlatformFeeCents, settled.BeneficiaryCents)

	po, err := hub.Engine.InitiateB2CPayout(ctx, sdk.PayoutRequest{
		TenantID: "gck", RecipientID: "CG-88", RecipientName: "Nurse Grace",
		Phone: "0722112233", SourceAccount: "escrow:CG-88", AmountCents: settled.BeneficiaryCents, Remarks: "Shift payout",
	})
	if err != nil {
		panic(err)
	}
	tb, _ := hub.Ledger.GetTrialBalance(ctx, "gck", "KES")
	fmt.Printf("2. Disbursed B2C id=%s amount=%d status=%s | TrialBalance balanced=%v debits=%d\n", po.ID, po.AmountCents, po.Status, tb.Balanced, tb.TotalDebits)
}
