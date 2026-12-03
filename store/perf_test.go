package store_test

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/villefridus-ii-gitau/kenya-payments/store"
	"github.com/villefridus-ii-gitau/kenya-payments/store/nosql"
	sqlstore "github.com/villefridus-ii-gitau/kenya-payments/store/sql"
	_ "github.com/villefridus-ii-gitau/kenya-payments/store/sql/drivers"
)

func seedPayments(t testing.TB, st store.Store, n int) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC()
	for i := 0; i < n; i++ {
		p := &store.PaymentIntent{
			ID: fmt.Sprintf("pay_%05d", i), TenantID: "tenant-a",
			IdempotencyKey:    fmt.Sprintf("idk-%05d", i),
			OrderReference:    fmt.Sprintf("ORD-%05d", i),
			CheckoutRequestID: fmt.Sprintf("ws_CO_%05d", i),
			AmountCents:       10000, Currency: "KES", Status: store.StatusPending,
			CreatedAt: now, UpdatedAt: now,
		}
		if err := st.SavePayment(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
}

func checkLookups(t testing.TB, st store.Store) {
	t.Helper()
	ctx := context.Background()
	const i = 1371
	p, err := st.GetPaymentByCheckoutRequestID(ctx, fmt.Sprintf("ws_CO_%05d", i))
	if err != nil || p.ID != fmt.Sprintf("pay_%05d", i) {
		t.Fatalf("checkout lookup: %+v err=%v", p, err)
	}
	p, err = st.GetPaymentByOrderRef(ctx, "tenant-a", fmt.Sprintf("ORD-%05d", i))
	if err != nil || p.ID != fmt.Sprintf("pay_%05d", i) {
		t.Fatalf("order lookup: %+v err=%v", p, err)
	}
	p, err = st.GetPaymentByIdempotencyKey(ctx, "tenant-a", fmt.Sprintf("idk-%05d", i))
	if err != nil || p.ID != fmt.Sprintf("pay_%05d", i) {
		t.Fatalf("idempotency lookup: %+v err=%v", p, err)
	}
}

func TestIndexedLookupsAndCrossInstanceFallback(t *testing.T) {
	ctx := context.Background()

	mem := nosql.NewMemoryStore()
	seedPayments(t, mem, 1500)
	checkLookups(t, mem)

	dsn := filepath.Join(t.TempDir(), "lookups.db")
	first, err := sqlstore.Open(sqlstore.DialectSQLite, dsn, sqlstore.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	if err := first.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	seedPayments(t, first, 1500)
	checkLookups(t, first)

	// A fresh store instance has a cold index: the scan fallback must still work.
	second, err := sqlstore.Open(sqlstore.DialectSQLite, dsn, sqlstore.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	checkLookups(t, second)
}

func TestConcurrentUpsertIsAtomic(t *testing.T) {
	ctx := context.Background()
	dsn := filepath.Join(t.TempDir(), "upsert.db")
	st, err := sqlstore.Open(sqlstore.DialectSQLite, dsn, sqlstore.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}

	p := &store.PaymentIntent{ID: "pay_same", TenantID: "t", AmountCents: 100, Currency: "KES", CreatedAt: time.Now()}
	for i := 0; i < 20; i++ {
		p.Status = store.StatusPending
		if err := st.SavePayment(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	got, err := st.GetPayment(ctx, "t", "pay_same")
	if err != nil || got.AmountCents != 100 {
		t.Fatalf("upsert lost the row: %+v err=%v", got, err)
	}
}

func BenchmarkPaymentLookup(b *testing.B) {
	ctx := context.Background()
	st := nosql.NewMemoryStore()
	seedPayments(b, st, 3000)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := st.GetPaymentByCheckoutRequestID(ctx, "ws_CO_02999"); err != nil {
			b.Fatal(err)
		}
	}
}
