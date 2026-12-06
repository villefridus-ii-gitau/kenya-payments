package ledger_test

import (
	"context"
	"errors"
	"testing"

	"github.com/villefridus-ii-gitau/kenya-payments/ledger"
	"github.com/villefridus-ii-gitau/kenya-payments/store"
	"github.com/villefridus-ii-gitau/kenya-payments/store/nosql"
)

func TestUnknownAccountIsNotFoundAndEmptyTrialBalanceIsFlagged(t *testing.T) {
	ctx := context.Background()
	st := nosql.NewMemoryStore()
	defer st.Close()
	svc := ledger.NewService(st)

	tb, err := svc.GetTrialBalance(ctx, "t", "KES")
	if err != nil || tb.Balanced != true || tb.HasPostings {
		t.Fatalf("empty trial balance = %+v err=%v", tb, err)
	}
	if _, err := svc.GetAccountBalance(ctx, "t", "missing_account", "KES"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing account must return ErrNotFound, got %v", err)
	}

	_, err = svc.PostJournal(ctx, "t", "test", "j1", "opening", []store.LedgerLine{
		{Account: "mpesa_clearing", Currency: "KES", DebitCents: 1000},
		{Account: "merchant_revenue", Currency: "KES", CreditCents: 1000},
	})
	if err != nil {
		t.Fatal(err)
	}
	ab, err := svc.GetAccountBalance(ctx, "t", "MPESA_CLEARING", "kes")
	if err != nil || !ab.Exists || ab.DebitsCents != 1000 {
		t.Fatalf("case-insensitive balance = %+v err=%v", ab, err)
	}
	tb, err = svc.GetTrialBalance(ctx, "t", "KES")
	if err != nil || !tb.HasPostings {
		t.Fatalf("postings not flagged: %+v err=%v", tb, err)
	}
}

func TestJournalRejectsCrossCurrencyImbalance(t *testing.T) {
	service := ledger.NewService(nosql.NewMemoryStore())
	lines := []store.LedgerLine{
		{Account: "asset", Currency: "KES", DebitCents: 100},
		{Account: "income", Currency: "USD", CreditCents: 100},
	}
	if _, err := service.PostJournal(t.Context(), "tenant", "test", "1", "", lines); !errors.Is(err, ledger.ErrUnbalancedJournal) {
		t.Fatalf("cross-currency posting = %v", err)
	}
	lines = append(lines, store.LedgerLine{Account: "income", Currency: " kes ", CreditCents: 100},
		store.LedgerLine{Account: "asset", Currency: "usd", DebitCents: 100})
	if _, err := service.PostJournal(t.Context(), "tenant", "test", "2", "", lines); err != nil {
		t.Fatalf("balanced posting = %v", err)
	}
}

func TestMisuseEmptyTenantAndBadCurrencyRejected(t *testing.T) {
	ctx := context.Background()
	svc := ledger.NewService(nosql.NewMemoryStore())
	// Seed another tenant so an (incorrect) all-tenant aggregation would
	// visibly merge its money into the result.
	if _, err := svc.PostJournal(ctx, "victim", "test", "j1", "", []store.LedgerLine{
		{Account: "a", Currency: "KES", DebitCents: 500},
		{Account: "b", Currency: "KES", CreditCents: 500},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.GetTrialBalance(ctx, "", "KES"); err == nil {
		t.Fatal("empty tenant trial balance must be rejected, not aggregate all tenants")
	}
	if _, err := svc.GetTrialBalance(ctx, "  ", "KES"); err == nil {
		t.Fatal("whitespace tenant trial balance must be rejected")
	}
	if _, err := svc.GetAccountBalance(ctx, "", "a", "KES"); err == nil {
		t.Fatal("empty tenant balance must be rejected")
	}
	for _, bad := range []string{"XXX1", "K ES", "KE", "K€S"} {
		if _, err := svc.GetTrialBalance(ctx, "victim", bad); err == nil {
			t.Fatalf("currency %q must be rejected", bad)
		}
	}
	if _, err := svc.PostJournal(ctx, "victim", "test", "bad-cur", "", []store.LedgerLine{
		{Account: "a", Currency: "KE S", DebitCents: 100},
		{Account: "b", Currency: "KE S", CreditCents: 100},
	}); err == nil {
		t.Fatal("journal with malformed currency must be rejected")
	}
	// Padded tenant is stored trimmed, so it is visible under the plain name.
	if _, err := svc.PostJournal(ctx, " victim ", "test", "j2", "", []store.LedgerLine{
		{Account: " a ", Currency: "KES", DebitCents: 100},
		{Account: "b", Currency: "KES", CreditCents: 100},
	}); err != nil {
		t.Fatal(err)
	}
	ab, err := svc.GetAccountBalance(ctx, "victim", " A ", "KES")
	if err != nil || ab.DebitsCents != 600 {
		t.Fatalf("padded tenant/account must canonicalize: %+v err=%v", ab, err)
	}
}

func TestMisusePostJournalCopiesCallerLines(t *testing.T) {
	ctx := context.Background()
	svc := ledger.NewService(nosql.NewMemoryStore())
	lines := []store.LedgerLine{
		{Account: "a", Currency: "KES", DebitCents: 100},
		{Account: "b", Currency: "KES", CreditCents: 100},
	}
	je, err := svc.PostJournal(ctx, "t", "test", "j1", "", lines)
	if err != nil {
		t.Fatal(err)
	}
	lines[0].DebitCents = 999999
	if je.Lines[0].DebitCents != 100 || je.TotalDebits != 100 {
		t.Fatalf("returned journal aliases caller slice: %+v", je.Lines[0])
	}
	tb, err := svc.GetTrialBalance(nil, "t", "KES") // nil ctx must not panic
	if err != nil || tb.TotalDebits != 100 {
		t.Fatalf("nil-context trial balance = %+v err=%v", tb, err)
	}
}

func TestJournalOverflowIsRejected(t *testing.T) {
	st := nosql.NewMemoryStore()
	defer st.Close()
	svc := ledger.NewService(st)
	_, err := svc.PostJournal(context.Background(), "t", "test", "j1", "overflow", []store.LedgerLine{
		{Account: "a", Currency: "KES", DebitCents: 1<<63 - 1},
		{Account: "b", Currency: "KES", DebitCents: 1},
		{Account: "c", Currency: "KES", CreditCents: 1<<63 - 1},
		{Account: "d", Currency: "KES", CreditCents: 1},
	})
	if !errors.Is(err, ledger.ErrUnbalancedJournal) {
		t.Fatalf("overflowing journal must be rejected, got %v", err)
	}
}
