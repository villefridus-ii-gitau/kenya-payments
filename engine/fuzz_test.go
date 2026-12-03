package engine

import (
	"context"
	"testing"

	"github.com/villefridus-ii-gitau/kenya-payments/store"
)

func FuzzEngineRequests(f *testing.F) {
	for _, tenant := range []string{"", "t", "  ", "🤯"} {
		f.Add(tenant, "", "0712345678", int64(10000), "mpesa")
	}
	f.Fuzz(func(t *testing.T, tenant, order, phone string, amount int64, rail string) {
		ctx := context.Background()
		e := New(nil, nil, nil, nil, nil, nil)
		_, _ = e.InitiateSTKPush(ctx, STKPushRequest{
			TenantID: tenant, OrderReference: order, Phone: phone, AmountCents: amount,
			Rail: store.PaymentRail(rail), PlatformFeeBps: int(amount % 10001),
		})
		_, _ = e.InitiateCardCheckout(ctx, CardInitRequest{
			TenantID: tenant, Email: phone, OrderReference: order, AmountCents: amount,
		})
		_, _ = e.CreateInvoice(ctx, CreateInvoiceRequest{
			TenantID: tenant, CustomerID: phone, DueInDays: int(amount % 4000),
			Lines: []store.InvoiceLine{{Description: order, Quantity: amount % 5, UnitPriceCents: amount}},
		})
		_, _ = e.RefundPayment(ctx, tenant, order, order)
		_, _ = e.GetLedgerTrialBalance(ctx, tenant)
		_, _ = e.GetAuditVerifier(ctx, tenant)
	})
}
