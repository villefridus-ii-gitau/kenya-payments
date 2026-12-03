package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/villefridus-ii-gitau/kenya-payments/audit"
	"github.com/villefridus-ii-gitau/kenya-payments/gateway"
	"github.com/villefridus-ii-gitau/kenya-payments/store"
	sqlstore "github.com/villefridus-ii-gitau/kenya-payments/store/sql"
	_ "github.com/villefridus-ii-gitau/kenya-payments/store/sql/drivers"
)

func TestConcurrentRefundAndPayoutAcrossSQLStores(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "kp.db")
	st1, err := sqlstore.Open(sqlstore.DialectSQLite, dbPath, sqlstore.Options{TablePrefix: "kp_"})
	if err != nil {
		t.Fatal(err)
	}
	st2, err := sqlstore.Open(sqlstore.DialectSQLite, dbPath, sqlstore.Options{TablePrefix: "kp_"})
	if err != nil {
		t.Fatal(err)
	}
	defer st1.Close()
	defer st2.Close()
	if err := st1.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	e1, e2 := New(st1, nil, nil, nil, nil, nil), New(st2, nil, nil, nil, nil, nil)

	// Concurrent payouts with one idempotency key must yield one payout and
	// one journal.
	payoutReq := PayoutRequest{
		TenantID: "t", RecipientID: "CG-1", Phone: "0722112233",
		SourceAccount: "escrow:CG-1", AmountCents: 50000, IdempotencyKey: "po-key",
	}
	var payoutIDs [2]string
	payoutErrs := make([]error, 2)
	var wg sync.WaitGroup
	for i, e := range []*Engine{e1, e2} {
		wg.Add(1)
		go func(i int, e *Engine) {
			defer wg.Done()
			po, err := e.InitiateB2CPayout(ctx, payoutReq)
			payoutErrs[i] = err
			if po != nil {
				payoutIDs[i] = po.ID
			}
		}(i, e)
	}
	wg.Wait()
	for i, err := range payoutErrs {
		if err != nil {
			t.Fatalf("concurrent payout %d: %v", i, err)
		}
	}
	if payoutIDs[0] != payoutIDs[1] {
		t.Fatalf("two payouts for one idempotency key: %q != %q", payoutIDs[0], payoutIDs[1])
	}
	payouts, err := st1.ListPayouts(ctx, store.Filter{TenantID: "t"})
	if err != nil || len(payouts) != 1 {
		t.Fatalf("expected one payout, got %d err=%v", len(payouts), err)
	}
	journals, err := st1.ListJournals(ctx, store.Filter{TenantID: "t"})
	if err != nil || len(journals) != 1 {
		t.Fatalf("expected one payout journal, got %d err=%v", len(journals), err)
	}

	// Concurrent refunds of one payment must be idempotent.
	pi, err := e1.InitiateSTKPush(ctx, STKPushRequest{
		TenantID: "t", OrderReference: "ORD-REFUND", Phone: "0712345678", AmountCents: 100000,
	})
	if err != nil {
		t.Fatal(err)
	}
	cb, _ := json.Marshal(map[string]any{"Body": map[string]any{"stkCallback": map[string]any{
		"CheckoutRequestID": pi.CheckoutRequestID, "ResultCode": 0,
		"CallbackMetadata": map[string]any{"Item": []map[string]any{{"Name": "Amount", "Value": 1000}, {"Name": "MpesaReceiptNumber", "Value": "R-REFUND"}}},
	}}})
	if _, _, err := e1.HandleMpesaSTKCallback(ctx, cb); err != nil {
		t.Fatal(err)
	}
	refundErrs := make([]error, 2)
	for i, e := range []*Engine{e1, e2} {
		wg.Add(1)
		go func(i int, e *Engine) {
			defer wg.Done()
			_, refundErrs[i] = e.RefundPayment(ctx, "t", pi.ID, "duplicate")
		}(i, e)
	}
	wg.Wait()
	for i, err := range refundErrs {
		if err != nil {
			t.Fatalf("concurrent refund %d: %v", i, err)
		}
	}
	journals, err = st1.ListJournals(ctx, store.Filter{TenantID: "t"})
	if err != nil || len(journals) != 3 {
		t.Fatalf("expected settlement + payout + one refund journal, got %d err=%v", len(journals), err)
	}
	got, err := st1.GetPayment(ctx, "t", pi.ID)
	if err != nil || got.Status != store.StatusRefunded {
		t.Fatalf("payment not refunded: %+v err=%v", got, err)
	}
}

func TestConcurrentSettlementPostsOneJournal(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "kp.db")
	st1, err := sqlstore.Open(sqlstore.DialectSQLite, dbPath, sqlstore.Options{TablePrefix: "kp_"})
	if err != nil {
		t.Fatal(err)
	}
	st2, err := sqlstore.Open(sqlstore.DialectSQLite, dbPath, sqlstore.Options{TablePrefix: "kp_"})
	if err != nil {
		t.Fatal(err)
	}
	defer st1.Close()
	defer st2.Close()
	if err := st1.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	e1, e2 := New(st1, nil, nil, nil, nil, nil), New(st2, nil, nil, nil, nil, nil)
	pi, err := e1.InitiateSTKPush(ctx, STKPushRequest{
		TenantID: "t", OrderReference: "ORD-SETTLE", Phone: "0712345678", AmountCents: 100000,
	})
	if err != nil {
		t.Fatal(err)
	}
	cb, _ := json.Marshal(map[string]any{"Body": map[string]any{"stkCallback": map[string]any{
		"CheckoutRequestID": pi.CheckoutRequestID, "ResultCode": 0,
		"CallbackMetadata": map[string]any{"Item": []map[string]any{
			{"Name": "Amount", "Value": 1000}, {"Name": "MpesaReceiptNumber", "Value": "R-SETTLE"},
		}},
	}}})

	errs := make([]error, 2)
	var wg sync.WaitGroup
	for i, e := range []*Engine{e1, e2} {
		wg.Add(1)
		go func(i int, e *Engine) {
			defer wg.Done()
			_, _, errs[i] = e.HandleMpesaSTKCallback(ctx, cb)
		}(i, e)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("concurrent settlement %d failed: %v", i, err)
		}
	}
	journals, err := st1.ListJournals(ctx, store.Filter{TenantID: "t"})
	if err != nil || len(journals) != 1 || journals[0].TotalDebits != 100000 {
		t.Fatalf("expected exactly one settlement journal: %+v err=%v", journals, err)
	}
}

func TestConcurrentEnginesShareIdempotencyAcrossSQLStores(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "kp.db")
	st1, err := sqlstore.Open(sqlstore.DialectSQLite, dbPath, sqlstore.Options{TablePrefix: "kp_"})
	if err != nil {
		t.Fatal(err)
	}
	st2, err := sqlstore.Open(sqlstore.DialectSQLite, dbPath, sqlstore.Options{TablePrefix: "kp_"})
	if err != nil {
		t.Fatal(err)
	}
	defer st1.Close()
	defer st2.Close()
	if err := st1.Migrate(ctx); err != nil {
		t.Fatal(err)
	}

	provider := &countingSTK{STKProvider: gateway.NewMockGateway()}
	e1 := New(st1, nil, nil, provider, nil, nil)
	e2 := New(st2, nil, nil, provider, nil, nil)
	req := STKPushRequest{
		TenantID: "t", OrderReference: "ORD-CONCURRENT", Phone: "0712345678",
		AmountCents: 100000, IdempotencyKey: "shared-key",
	}
	results := make([]*struct {
		id  string
		err error
	}, 2)
	var wg sync.WaitGroup
	for i, e := range []*Engine{e1, e2} {
		wg.Add(1)
		go func(i int, e *Engine) {
			defer wg.Done()
			pi, err := e.InitiateSTKPush(ctx, req)
			id := ""
			if pi != nil {
				id = pi.ID
			}
			results[i] = &struct {
				id  string
				err error
			}{id: id, err: err}
		}(i, e)
	}
	wg.Wait()
	if results[0].err != nil || results[1].err != nil {
		t.Fatalf("concurrent idempotent calls must both succeed: %v / %v", results[0].err, results[1].err)
	}
	if results[0].id != results[1].id {
		t.Fatalf("two payments persisted for one idempotency key: %s != %s", results[0].id, results[1].id)
	}
	if got := provider.calls.Load(); got != 1 {
		t.Fatalf("provider called %d times for one idempotency key", got)
	}
	payments, err := st1.ListPayments(ctx, store.Filter{TenantID: "t"})
	if err != nil || len(payments) != 1 {
		t.Fatalf("expected one payment, got %d err=%v", len(payments), err)
	}
}

type countingSTK struct {
	gateway.STKProvider
	calls atomic.Int64
}

func (p *countingSTK) InitiateSTKPush(ctx context.Context, req gateway.STKRequest) (*gateway.STKResponse, error) {
	p.calls.Add(1)
	return p.STKProvider.InitiateSTKPush(ctx, req)
}

func TestSettlementRollsBackInvoiceJournalAndAudit(t *testing.T) {
	ctx := t.Context()
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "rollback.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	st, err := sqlstore.NewFromStdDB(db, sqlstore.Options{Dialect: sqlstore.DialectSQLite})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	e := New(st, nil, audit.NewLogger(st), nil, nil, nil)
	in, err := e.CreateInvoice(ctx, CreateInvoiceRequest{
		TenantID: "tenant", CustomerID: "customer", CustomerName: "Test Customer",
		Lines: []store.InvoiceLine{{Description: "Item", Quantity: 1, UnitPriceCents: 10000, VATExempt: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	pi, err := e.InitiateSTKPush(ctx, STKPushRequest{
		TenantID: "tenant", InvoiceID: in.ID, OrderReference: "order", Phone: "0712345678", AmountCents: 10000,
		PlatformFeeBps: 10000, IdempotencyKey: "settlement-test",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `CREATE TRIGGER fail_settlement BEFORE UPDATE ON kp_payments
		BEGIN SELECT RAISE(FAIL, 'test storage failure'); END`); err != nil {
		t.Fatal(err)
	}
	callback, err := json.Marshal(map[string]any{"Body": map[string]any{"stkCallback": map[string]any{
		"CheckoutRequestID": pi.CheckoutRequestID, "ResultCode": 0,
		"CallbackMetadata": map[string]any{"Item": []map[string]any{
			{"Name": "Amount", "Value": 100}, {"Name": "MpesaReceiptNumber", "Value": "TEST-RECEIPT"},
		}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.HandleMpesaSTKCallback(ctx, callback); err == nil {
		t.Fatal("expected the injected storage failure")
	}
	invoice, err := st.GetInvoice(ctx, "tenant", in.ID)
	if err != nil || invoice.PaidCents != 0 {
		t.Fatalf("invoice changed after rollback: %+v, %v", invoice, err)
	}
	if _, err := st.GetJournalByReference(ctx, "tenant", "payment", pi.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("settlement journal exists after rollback: %v", err)
	}
	last, err := st.LastAudit(ctx, "tenant")
	if err != nil || last.Action != "payment.stk.initiated" {
		t.Fatalf("audit advanced after rollback: %+v, %v", last, err)
	}
	if _, err := db.ExecContext(ctx, `DROP TRIGGER fail_settlement`); err != nil {
		t.Fatal(err)
	}
	if paid, replayed, err := e.HandleMpesaSTKCallback(ctx, callback); err != nil || replayed || paid.Status != store.StatusSucceeded {
		t.Fatalf("retry did not settle: %+v, replayed=%v, %v", paid, replayed, err)
	}
	invoice, err = st.GetInvoice(ctx, "tenant", in.ID)
	if err != nil || invoice.PaidCents != pi.AmountCents {
		t.Fatalf("invoice amount after retry: %+v, %v", invoice, err)
	}
}
