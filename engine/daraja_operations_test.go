package engine

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/villefridus-ii-gitau/kenya-payments/gateway"
	"github.com/villefridus-ii-gitau/kenya-payments/money"
	"github.com/villefridus-ii-gitau/kenya-payments/store"
	sqlstore "github.com/villefridus-ii-gitau/kenya-payments/store/sql"
	_ "github.com/villefridus-ii-gitau/kenya-payments/store/sql/drivers"
)

type pendingDaraja struct{ calls atomic.Int32 }

func (*pendingDaraja) Name() string { return "daraja-fixture" }

func (p *pendingDaraja) SendB2B(_ context.Context, req gateway.B2BRequest) (*gateway.B2BResponse, error) {
	p.calls.Add(1)
	return &gateway.B2BResponse{
		OriginatorConversationID: "provider-" + req.OriginatorConversationID,
		ConversationID:           "conversation-" + req.OriginatorConversationID, Status: "pending", ResponseCode: "0",
	}, nil
}

func (p *pendingDaraja) Reverse(_ context.Context, req gateway.ReversalRequest) (*gateway.ReversalResponse, error) {
	p.calls.Add(1)
	return &gateway.ReversalResponse{
		OriginatorConversationID: "provider-" + req.OriginatorConversationID,
		ConversationID:           "conversation-" + req.OriginatorConversationID, ResponseCode: "0",
	}, nil
}

func openOperationStore(t *testing.T, path string) *sqlstore.Store {
	t.Helper()
	st, err := sqlstore.OpenContext(t.Context(), sqlstore.DialectSQLite, path, sqlstore.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func darajaResult(t *testing.T, originator, conversation string, amount, code int) []byte {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"Result": map[string]any{
		"OriginatorConversationID": originator, "ConversationID": conversation,
		"TransactionID": "receipt-" + conversation, "ResultCode": code,
		"ResultParameters": map[string]any{"ResultParameter": []map[string]any{{"Key": "Amount", "Value": amount}}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestB2BPostsOnlyAfterCorrelatedConfirmation(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "b2b.db")
	first, second := openOperationStore(t, path), openOperationStore(t, path)
	if err := first.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	provider := &pendingDaraja{}
	caps := Capabilities{Production: true, B2B: provider}
	sender, receiver := NewWithCapabilities(first, nil, nil, nil, nil, nil, caps), NewWithCapabilities(second, nil, nil, nil, nil, nil, caps)
	req := gateway.B2BRequest{TenantID: "tenant", RecipientShortCode: "600000", AmountCents: 120000, IdempotencyKey: "transfer"}
	ack, err := sender.InitiateB2B(ctx, req)
	if err != nil || ack.Status != string(store.StatusPending) || ack.OperationID == "" {
		t.Fatalf("initiation = %+v, %v", ack, err)
	}
	if replay, err := receiver.InitiateB2B(ctx, req); err != nil || replay.OperationID != ack.OperationID || provider.calls.Load() != 1 {
		t.Fatalf("idempotent initiation = %+v, %v (calls %d)", replay, err, provider.calls.Load())
	}
	changed := req
	changed.AmountCents += 100
	if _, err := receiver.InitiateB2B(ctx, changed); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("key reuse with another amount = %v", err)
	}
	if journals, err := second.ListJournals(ctx, store.Filter{TenantID: req.TenantID}); err != nil || len(journals) != 0 {
		t.Fatalf("journals before confirmation = %+v, %v", journals, err)
	}
	bad := darajaResult(t, "", ack.ConversationID, 1201, 0)
	if _, _, err := receiver.HandleB2BResult(ctx, req.TenantID, bad); !errors.Is(err, money.ErrAmountMismatch) {
		t.Fatalf("mismatched result = %v", err)
	}
	good := darajaResult(t, "", ack.ConversationID, 1200, 0)
	if _, _, err := receiver.HandleB2BResult(ctx, "other", good); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("cross-tenant result = %v", err)
	}
	for i := range 2 {
		result, replay, err := receiver.HandleB2BResult(ctx, req.TenantID, good)
		if err != nil || result.Status != store.StatusSucceeded || replay != (i == 1) {
			t.Fatalf("result %d = %+v, replay %t, %v", i, result, replay, err)
		}
	}
	journal, err := second.GetJournalByReference(ctx, req.TenantID, "b2b", ack.OperationID)
	if err != nil || journal.TotalDebits != req.AmountCents {
		t.Fatalf("confirmed journal = %+v, %v", journal, err)
	}
}

func TestPartialReversalsReserveTheRemainingBalance(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "reversals.db")
	first, second := openOperationStore(t, path), openOperationStore(t, path)
	if err := first.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	pi := &store.PaymentIntent{ID: "payment", TenantID: "tenant", ExternalRef: "original", Status: store.StatusSucceeded,
		Rail: store.RailMpesaSTK, Currency: "KES", AmountCents: 300, PlatformFeeCents: 101}
	if err := first.SavePayment(ctx, pi); err != nil {
		t.Fatal(err)
	}
	provider := &pendingDaraja{}
	caps := Capabilities{Production: true, Reversal: provider}
	sender, receiver := NewWithCapabilities(first, nil, nil, nil, nil, nil, caps), NewWithCapabilities(second, nil, nil, nil, nil, nil, caps)
	var fees int64
	for i, key := range []string{"part-1", "part-2", "part-3"} {
		req := gateway.ReversalRequest{TenantID: pi.TenantID, TransactionID: pi.ExternalRef, ReversalType: gateway.ReversalPartial, AmountCents: 100, IdempotencyKey: key}
		pending, err := sender.ReversePayment(ctx, req)
		if err != nil || pending.PendingReversalID == "" || pending.ReversedCents != int64(i)*100 {
			t.Fatalf("pending part %d = %+v, %v", i, pending, err)
		}
		op, err := receiver.GetProviderOperation(ctx, pi.TenantID, pending.PendingReversalID)
		if err != nil || op.Status != store.StatusPending {
			t.Fatalf("reserved operation = %+v, %v", op, err)
		}
		other := req
		other.IdempotencyKey += "-second"
		if _, err := receiver.ReversePayment(ctx, other); !errors.Is(err, ErrOperationPending) {
			t.Fatalf("second reversal while pending = %v", err)
		}
		raw := darajaResult(t, op.ProviderOriginatorID, "", 1, 0)
		reversed, replay, err := receiver.HandleReversalResult(ctx, pi.TenantID, raw)
		if err != nil || replay || reversed.PendingReversalID != "" || reversed.ReversedCents != int64(i+1)*100 {
			t.Fatalf("confirmed part %d = %+v, replay %t, %v", i, reversed, replay, err)
		}
		if _, replay, err := receiver.HandleReversalResult(ctx, pi.TenantID, raw); err != nil || !replay {
			t.Fatalf("repeated result = replay %t, %v", replay, err)
		}
		journal, err := second.GetJournalByReference(ctx, pi.TenantID, "reversal", op.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range journal.Lines {
			if line.Account == "platform_fee_revenue" {
				fees += line.DebitCents
			}
		}
	}
	if fees != pi.PlatformFeeCents || provider.calls.Load() != 3 {
		t.Fatalf("reversed fees = %d, calls = %d", fees, provider.calls.Load())
	}
}
