package engine

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/villefridus-ii-gitau/kenya-payments/audit"
	"github.com/villefridus-ii-gitau/kenya-payments/gateway"
	"github.com/villefridus-ii-gitau/kenya-payments/ledger"
	"github.com/villefridus-ii-gitau/kenya-payments/money"
	"github.com/villefridus-ii-gitau/kenya-payments/store"
	"github.com/villefridus-ii-gitau/kenya-payments/store/nosql"
)

func TestSTKPushCallbackReplayLedgerInvoiceAndB2C(t *testing.T) {
	ctx := context.Background()
	st := nosql.NewMemoryStore()
	led := ledger.NewService(st)
	aud := audit.NewLogger(st)
	mk := gateway.NewMockGateway()
	eng := New(st, led, aud, mk, mk, mk)

	// 1. CBK limit blocks > KES 250,000
	if _, err := eng.InitiateSTKPush(ctx, STKPushRequest{
		TenantID: "gck", OrderReference: "O-BIG", Phone: "0712345678", AmountCents: 26000000,
	}); !errors.Is(err, money.ErrInvalidAmount) {
		t.Fatalf("expected ErrInvalidAmount, got %v", err)
	}

	// 2. Medical VAT-exempt invoice + STK Push + idempotency
	inv, err := eng.CreateInvoice(ctx, CreateInvoiceRequest{
		TenantID: "gck", CustomerID: "P1", CustomerName: "Jane Wanjiku",
		Lines: []store.InvoiceLine{{Description: "Home nursing care", Quantity: 1, UnitPriceCents: 100000, VATExempt: true}},
	})
	if err != nil || inv.VATCents != 0 || inv.TotalCents != 100000 {
		t.Fatalf("unexpected invoice: %+v err=%v", inv, err)
	}

	pi, err := eng.InitiateSTKPush(ctx, STKPushRequest{
		TenantID: "gck", OrderReference: "ORD-100", InvoiceID: inv.ID, Phone: "0712345678",
		AmountCents: 100000, PlatformFeeBps: 500, BeneficiaryAccount: "escrow:CG-1", IdempotencyKey: "stk-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	dup, _ := eng.InitiateSTKPush(ctx, STKPushRequest{
		TenantID: "gck", OrderReference: "ORD-100", Phone: "0712345678", AmountCents: 100000, IdempotencyKey: "stk-1",
	})
	if dup.ID != pi.ID {
		t.Fatalf("expected idempotent STK replay")
	}

	// 3. Daraja callback + duplicate replay check (ledger must NOT double-post!)
	cbRaw, _ := json.Marshal(map[string]any{
		"Body": map[string]any{"stkCallback": map[string]any{
			"MerchantRequestID": pi.MerchantRequestID, "CheckoutRequestID": pi.CheckoutRequestID,
			"ResultCode": 0, "ResultDesc": "Success",
			"CallbackMetadata": map[string]any{"Item": []map[string]any{
				{"Name": "Amount", "Value": 1000},
				{"Name": "MpesaReceiptNumber", "Value": "RKT990011"},
			}},
		}},
	})
	settled, replayed, err := eng.HandleMpesaSTKCallback(ctx, cbRaw)
	if err != nil || replayed || settled.Status != store.StatusSucceeded {
		t.Fatalf("HandleMpesaSTKCallback failed: replayed=%v status=%s err=%v", replayed, settled.Status, err)
	}
	_, replayed2, err := eng.HandleMpesaSTKCallback(ctx, cbRaw)
	if err != nil || !replayed2 {
		t.Fatalf("expected replay=true on second webhook, got %v err=%v", replayed2, err)
	}

	updatedInv, _ := st.GetInvoice(ctx, "gck", inv.ID)
	if updatedInv.Status != "paid" {
		t.Fatalf("expected invoice marked paid, got %s", updatedInv.Status)
	}

	// 4. B2C caregiver payout of beneficiary share (KES 950.00)
	if _, err := eng.InitiateB2CPayout(ctx, PayoutRequest{
		TenantID: "gck", RecipientID: "CG-1", RecipientName: "Nurse Grace",
		Phone: "0722112233", SourceAccount: "escrow:CG-1", AmountCents: 95000, Remarks: "Shift payout",
	}); err != nil {
		t.Fatal(err)
	}

	tb, err := led.GetTrialBalance(ctx, "gck", "KES")
	if err != nil || !tb.Balanced || tb.TotalDebits != 195000 || tb.TotalCredits != 195000 {
		t.Fatalf("unexpected TrialBalance: %+v err=%v", tb, err)
	}
}
