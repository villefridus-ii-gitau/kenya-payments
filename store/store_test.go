package store_test

import (
	"context"
	stdsql "database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/villefridus-ii-gitau/kenya-payments/store"
	"github.com/villefridus-ii-gitau/kenya-payments/store/nosql"
	sqlstore "github.com/villefridus-ii-gitau/kenya-payments/store/sql"
	_ "github.com/villefridus-ii-gitau/kenya-payments/store/sql/drivers"
)

func runStoreSuite(t *testing.T, st store.Store) {
	t.Helper()
	ctx := context.Background()
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	now := time.Now().UTC()
	p := &store.PaymentIntent{
		ID: "pay_1", TenantID: "gck", IdempotencyKey: "idk_1", OrderReference: "ORD-1",
		Rail: store.RailMpesaSTK, Currency: "KES", AmountCents: 150000, CheckoutRequestID: "ws_CO_1",
		Status: store.StatusPending, CreatedAt: now, UpdatedAt: now,
	}
	if err := st.SavePayment(ctx, p); err != nil {
		t.Fatal(err)
	}
	if got, err := st.GetPaymentByCheckoutRequestID(ctx, "ws_CO_1"); err != nil || got.ID != "pay_1" {
		t.Fatalf("GetPaymentByCheckoutRequestID: %+v err=%v", got, err)
	}
	if err := st.SaveWebhookEvent(ctx, &store.WebhookRecord{ID: "wh1", TenantID: "gck", Provider: "mpesa", EventKey: "RKT123", ReceivedAt: now}); err != nil {
		t.Fatal(err)
	}
	if ok, _ := st.HasWebhookEvent(ctx, "mpesa", "RKT123"); !ok {
		t.Fatalf("expected HasWebhookEvent true")
	}
	if err := st.AppendAudit(ctx, &store.AuditEntry{Sequence: 1, ID: "a1", TenantID: "gck", Timestamp: now, Action: "pay.init", Outcome: "ok"}); err != nil {
		t.Fatal(err)
	}
}

func TestPaymentStoresSharedDedicatedSplitNoSQL(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()

	runStoreSuite(t, nosql.NewMemoryStore())

	hostDB, err := stdsql.Open("sqlite", filepath.Join(tmp, "app.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer hostDB.Close()
	_, _ = hostDB.ExecContext(ctx, `CREATE TABLE orders (id TEXT PRIMARY KEY)`)
	shared, _ := sqlstore.NewFromStdDB(hostDB, sqlstore.Options{Dialect: sqlstore.DialectSQLite, TablePrefix: "kp_"})
	runStoreSuite(t, shared)
	tables, _ := shared.DiscoverTables(ctx)
	if len(tables) != 10 {
		t.Fatalf("expected 10 tables (orders + 9 kp_*), got %v", tables)
	}

	ded, _ := sqlstore.Open(sqlstore.DialectSQLite, filepath.Join(tmp, "ded.db"), sqlstore.Options{})
	defer ded.Close()
	aud, _ := sqlstore.Open(sqlstore.DialectSQLite, filepath.Join(tmp, "aud.db"), sqlstore.Options{TablePrefix: "audit_"})
	defer aud.Close()
	runStoreSuite(t, &store.SplitStore{Primary: ded, Audit: aud})
}
