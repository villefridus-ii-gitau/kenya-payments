package audit

import (
	"context"
	"testing"

	"github.com/villefridus-ii-gitau/kenya-payments/store/nosql"
)

func TestFinancialAuditChain(t *testing.T) {
	ctx := context.Background()
	st := nosql.NewMemoryStore()
	aud := NewLogger(st)
	e1, err := aud.Record(ctx, Event{
		TenantID: "gck", ActorID: "sys", Action: "payment.settled", ResourceType: "payment", ResourceID: "p1",
		Details: map[string]any{"passkey": "secret", "amount_cents": 150000},
	})
	if err != nil || e1.RedactedDetails["passkey"] != "[REDACTED]" {
		t.Fatalf("unexpected entry: %+v err=%v", e1, err)
	}
	if ver, err := aud.VerifyChain(ctx, "gck"); err != nil || !ver.Valid || ver.EntryCount != 1 {
		t.Fatalf("expected valid chain, got %+v err=%v", ver, err)
	}
	e1.Action = "tampered"
	_ = st.AppendAudit(ctx, e1)
	if bad, _ := aud.VerifyChain(ctx, "gck"); bad.Valid {
		t.Fatalf("expected tamper detection")
	}
}
