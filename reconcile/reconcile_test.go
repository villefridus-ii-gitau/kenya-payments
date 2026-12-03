package reconcile

import (
	"context"
	"testing"
	"time"

	"github.com/villefridus-ii-gitau/kenya-payments/audit"
	"github.com/villefridus-ii-gitau/kenya-payments/store"
	"github.com/villefridus-ii-gitau/kenya-payments/store/nosql"
)

func TestReconcileDetectsMatchesAndDiscrepancies(t *testing.T) {
	ctx := context.Background()
	st := nosql.NewMemoryStore()
	aud := audit.NewLogger(st)
	rec := NewService(st, aud)
	now := time.Now().UTC()

	_ = st.SavePayment(ctx, &store.PaymentIntent{ID: "p1", TenantID: "gck", Provider: "mpesa", ExternalRef: "MPE101", AmountCents: 150000, Status: store.StatusSucceeded, CreatedAt: now})
	_ = st.SavePayment(ctx, &store.PaymentIntent{ID: "p2", TenantID: "gck", Provider: "mpesa", ExternalRef: "MPE102", AmountCents: 200000, Status: store.StatusSucceeded, CreatedAt: now})

	rep, err := rec.Reconcile(ctx, "gck", "mpesa", []StatementLine{
		{ExternalRef: "MPE101", AmountCents: 150000},
		{ExternalRef: "MPE102", AmountCents: 190000}, // amount mismatch
		{ExternalRef: "MPE999", AmountCents: 50000},  // missing in vault
	})
	if err != nil {
		t.Fatal(err)
	}
	if rep.MatchedCount != 1 || rep.MismatchCount != 1 || rep.MissingInVault != 1 {
		t.Fatalf("unexpected reconciliation summary: %+v", rep)
	}
}
