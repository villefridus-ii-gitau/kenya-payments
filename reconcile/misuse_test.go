package reconcile

import (
	"context"
	"testing"
	"time"

	"github.com/villefridus-ii-gitau/kenya-payments/store"
	"github.com/villefridus-ii-gitau/kenya-payments/store/nosql"
)

func TestReconcileProviderTyposDoNotFabricateDiscrepancies(t *testing.T) {
	ctx := context.Background()
	st := nosql.NewMemoryStore()
	defer st.Close()
	rec := NewService(st, nil)
	now := time.Now().UTC()
	if err := st.SavePayment(ctx, &store.PaymentIntent{
		ID: "p1", TenantID: "gck", Provider: "mpesa_daraja", ExternalRef: "RCPT1",
		AmountCents: 150000, Status: store.StatusSucceeded, CreatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	lines := []StatementLine{{ExternalRef: "RCPT1", AmountCents: 150000}}

	for _, provider := range []string{"mpesa", "MPESA", "M-Pesa", "mpsea", "mpesa_stk", "mpesa_daraja"} {
		rep, err := rec.Reconcile(ctx, "gck", provider, lines)
		if err != nil {
			t.Fatalf("provider %q: %v", provider, err)
		}
		if rep.MatchedCount != 1 || rep.MissingInVault != 0 || rep.MissingInStatement != 0 {
			t.Fatalf("provider %q produced a bogus report: %+v", provider, rep)
		}
	}
	if _, err := rec.Reconcile(ctx, "gck", "stripe", lines); err == nil {
		t.Fatal("unknown provider must be rejected, not produce a fake report")
	}
	if _, err := rec.Reconcile(ctx, "", "mpesa", lines); err == nil {
		t.Fatal("empty tenant would reconcile every tenant's money")
	}
}

func TestReconcileRejectsCurrencyMismatch(t *testing.T) {
	ctx := context.Background()
	st := nosql.NewMemoryStore()
	defer st.Close()
	rec := NewService(st, nil)
	if err := st.SavePayment(ctx, &store.PaymentIntent{
		ID: "p1", TenantID: "gck", Provider: "mpesa", Currency: "KES", ExternalRef: "R1",
		AmountCents: 100000, Status: store.StatusSucceeded,
	}); err != nil {
		t.Fatal(err)
	}
	rep, err := rec.Reconcile(ctx, "gck", "mpesa", []StatementLine{{ExternalRef: "R1", AmountCents: 100000, Currency: "USD"}})
	if err != nil || rep.MatchedCount != 0 || rep.MismatchCount != 1 {
		t.Fatalf("currency mismatch not detected: %+v err=%v", rep, err)
	}
	rep, err = rec.Reconcile(ctx, "gck", "mpesa", []StatementLine{{ExternalRef: "R1", AmountCents: 100000, Currency: "kes"}})
	if err != nil || rep.MatchedCount != 1 {
		t.Fatalf("case-insensitive KES should match: %+v err=%v", rep, err)
	}
}

func TestMisuseProviderRequiredAndUnattributedExcluded(t *testing.T) {
	ctx := context.Background()
	st := nosql.NewMemoryStore()
	defer st.Close()
	rec := NewService(st, nil)
	now := time.Now().UTC()
	if err := st.SavePayment(ctx, &store.PaymentIntent{
		ID: "p1", TenantID: "gck", Provider: "mpsea_daraja", ExternalRef: " R1 ",
		AmountCents: 100000, Status: store.StatusSucceeded, CreatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	// A succeeded payment with no provider label must not match any
	// provider's statement.
	if err := st.SavePayment(ctx, &store.PaymentIntent{
		ID: "p2", TenantID: "gck", Provider: "", ExternalRef: "R2",
		AmountCents: 100000, Status: store.StatusSucceeded, CreatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	lines := []StatementLine{{ExternalRef: "R1", AmountCents: 100000}, {ExternalRef: "R2", AmountCents: 100000}}
	for _, provider := range []string{"", "  ", "card"} {
		rep, err := rec.Reconcile(ctx, "gck", provider, lines)
		if provider == "card" {
			// Both lines are unattributed to card: R1 is mpesa (missing
			// in vault for card), R2 has no provider at all.
			if err != nil || rep.MatchedCount != 0 || rep.MissingInVault != 2 {
				t.Fatalf("card reconcile must not match mpesa/unlabeled payments: %+v err=%v", rep, err)
			}
			continue
		}
		if err == nil {
			t.Fatalf("provider %q must be rejected, got %+v", provider, rep)
		}
	}
	rep, err := rec.Reconcile(ctx, "gck", "mpesa", lines)
	if err != nil || rep.MatchedCount != 1 || rep.Provider != "mpesa" {
		t.Fatalf("padded vault ref should match trimmed statement ref: %+v err=%v", rep, err)
	}
}

func TestReconcileRejectsEmptyStatement(t *testing.T) {
	ctx := context.Background()
	st := nosql.NewMemoryStore()
	defer st.Close()
	rec := NewService(st, nil)
	if _, err := rec.Reconcile(ctx, "gck", "mpesa", nil); err == nil {
		t.Fatal("empty statement must be rejected")
	}
}

func TestReconcileRejectsMalformedStatementsAndDuplicateRows(t *testing.T) {
	ctx := context.Background()
	st := nosql.NewMemoryStore()
	defer st.Close()
	rec := NewService(st, nil)
	if _, err := rec.Reconcile(ctx, "gck", "mpesa", []StatementLine{{ExternalRef: "", AmountCents: 100}}); err == nil {
		t.Fatal("statement line without external_ref must be rejected")
	}
	if _, err := rec.Reconcile(ctx, "gck", "mpesa", []StatementLine{{ExternalRef: "R1", AmountCents: -100}}); err == nil {
		t.Fatal("negative statement amount must be rejected")
	}
	rep, err := rec.Reconcile(ctx, "gck", "mpesa", []StatementLine{
		{ExternalRef: "R1", AmountCents: 100}, {ExternalRef: "R1", AmountCents: 100},
	})
	if err != nil || rep.MatchedCount != 0 || rep.MismatchCount != 1 {
		t.Fatalf("duplicate statement rows: %+v err=%v", rep, err)
	}
}
