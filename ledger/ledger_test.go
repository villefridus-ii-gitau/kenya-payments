package ledger

import (
	"context"
	"errors"
	"testing"

	"github.com/villefridus-ii-gitau/kenya-payments/store"
	"github.com/villefridus-ii-gitau/kenya-payments/store/nosql"
)

func TestDoubleEntryGuardAndTrialBalance(t *testing.T) {
	ctx := context.Background()
	svc := NewService(nosql.NewMemoryStore())

	if _, err := svc.PostJournal(ctx, "gck", "payment", "p1", "Unbalanced", []store.LedgerLine{
		{Account: "mpesa_clearing", Currency: "KES", DebitCents: 10000},
		{Account: "platform_fee", Currency: "KES", CreditCents: 9000},
	}); !errors.Is(err, ErrUnbalancedJournal) {
		t.Fatalf("expected ErrUnbalancedJournal, got %v", err)
	}

	if _, err := svc.PostJournal(ctx, "gck", "payment", "p1", "Patient collection", []store.LedgerLine{
		{Account: "mpesa_clearing", Currency: "KES", DebitCents: 100000},
		{Account: "platform_fee", Currency: "KES", CreditCents: 5000},
		{Account: "beneficiary:CG-1", Currency: "KES", CreditCents: 95000},
	}); err != nil {
		t.Fatal(err)
	}

	tb, err := svc.GetTrialBalance(ctx, "gck", "KES")
	if err != nil || !tb.Balanced || tb.TotalDebits != 100000 || tb.TotalCredits != 100000 {
		t.Fatalf("TrialBalance mismatch: %+v err=%v", tb, err)
	}
}
