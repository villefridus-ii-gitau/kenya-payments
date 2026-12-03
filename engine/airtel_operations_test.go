package engine

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/villefridus-ii-gitau/kenya-payments/gateway"
	"github.com/villefridus-ii-gitau/kenya-payments/money"
	"github.com/villefridus-ii-gitau/kenya-payments/store"
)

type pendingAirtel struct{}

func (pendingAirtel) Name() string { return "airtel-fixture" }

func (pendingAirtel) Refund(_ context.Context, req gateway.AirtelRefundRequest) (*gateway.AirtelRefundResponse, error) {
	return &gateway.AirtelRefundResponse{ReferenceID: req.ReferenceID, Status: "pending", AmountCents: req.AmountCents}, nil
}

func (pendingAirtel) Disburse(_ context.Context, req gateway.AirtelPayoutRequest) (*gateway.AirtelPayoutResponse, error) {
	return &gateway.AirtelPayoutResponse{ReferenceID: req.PayoutID, TransactionID: req.PayoutID, Status: "pending"}, nil
}

func TestAirtelPostsOnlyAfterVerifiedFinalResult(t *testing.T) {
	ctx := t.Context()
	st := openOperationStore(t, filepath.Join(t.TempDir(), "airtel.db"))
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	const tenant = "merchant"
	pi := &store.PaymentIntent{ID: "payment", TenantID: tenant, Status: store.StatusSucceeded,
		Rail: store.RailAirtelMoney, Currency: "KES", AmountCents: 10000, ExternalRef: "collection"}
	if err := st.SavePayment(ctx, pi); err != nil {
		t.Fatal(err)
	}
	provider := pendingAirtel{}
	e := NewWithCapabilities(st, nil, nil, nil, nil, nil, Capabilities{Production: true, Refund: provider, Disbursement: provider})
	refunding, err := e.RefundAirtel(ctx, gateway.AirtelRefundRequest{
		TenantID: tenant, OriginalTransactionID: pi.ExternalRef, IdempotencyKey: "refund",
	})
	if err != nil || refunding.PendingReversalID == "" || refunding.ReversedCents != 0 {
		t.Fatalf("refund after acceptance = %+v, %v", refunding, err)
	}
	op, err := e.GetProviderOperation(ctx, tenant, refunding.PendingReversalID)
	if err != nil || op.Status != store.StatusPending {
		t.Fatalf("refund operation = %+v, %v", op, err)
	}
	payout, err := e.InitiateAirtelPayout(ctx, gateway.AirtelPayoutRequest{
		TenantID: tenant, RecipientID: "recipient", MSISDN: "0712345678", AmountCents: 12000, IdempotencyKey: "payout",
	})
	if err != nil || payout.Status != store.StatusPending {
		t.Fatalf("payout after acceptance = %+v, %v", payout, err)
	}
	if journals, err := st.ListJournals(ctx, store.Filter{TenantID: tenant}); err != nil || len(journals) != 0 {
		t.Fatalf("posted before confirmation = %+v, %v", journals, err)
	}
	refund := AirtelConfirmation{ReferenceID: op.OriginatorConversationID, TransactionID: "refund-receipt", Status: store.StatusSucceeded, AmountCents: 10000, Currency: "KES"}
	for i := range 2 {
		confirmed, replay, err := e.ConfirmAirtelRefund(ctx, tenant, op.ID, refund)
		if err != nil || confirmed.Status != store.StatusSucceeded || replay != (i == 1) {
			t.Fatalf("refund confirmation %d = %+v, replay %t, %v", i, confirmed, replay, err)
		}
	}
	result := AirtelConfirmation{ReferenceID: payout.OriginatorConversationID, TransactionID: "payout-receipt", Status: store.StatusSucceeded, AmountCents: 12001, Currency: "KES"}
	if _, _, err := e.ConfirmAirtelPayout(ctx, tenant, payout.ID, result); !errors.Is(err, money.ErrAmountMismatch) {
		t.Fatalf("payout amount mismatch = %v", err)
	}
	result.AmountCents = 12000
	if confirmed, replay, err := e.ConfirmAirtelPayout(ctx, tenant, payout.ID, result); err != nil || replay || confirmed.Status != store.StatusSucceeded {
		t.Fatalf("payout confirmation = %+v, replay %t, %v", confirmed, replay, err)
	}
	if journals, err := st.ListJournals(ctx, store.Filter{TenantID: tenant}); err != nil || len(journals) != 2 {
		t.Fatalf("confirmed journals = %+v, %v", journals, err)
	}
}
