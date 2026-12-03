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
