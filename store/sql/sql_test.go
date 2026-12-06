package sql_test

import (
	"context"
	"strings"
	"testing"

	"github.com/villefridus-ii-gitau/kenya-payments/store"
	sqlstore "github.com/villefridus-ii-gitau/kenya-payments/store/sql"
	_ "github.com/villefridus-ii-gitau/kenya-payments/store/sql/drivers"
)

func TestOpenReportsMissingDriverClearly(t *testing.T) {
	_, err := sqlstore.Open(sqlstore.DialectSQLServer, "unused-dsn", sqlstore.Options{})
	if err == nil {
		t.Fatal("expected an error for an unregistered SQL Server driver")
	}
	if !strings.Contains(err.Error(), "not registered") || !strings.Contains(err.Error(), "sqlserver") {
		t.Fatalf("unhelpful driver error: %v", err)
	}
}

func TestNilZeroSQLStoreAndDialectValidation(t *testing.T) {
	ctx := context.Background()
	var ns *sqlstore.Store
	if err := ns.SavePayment(ctx, &store.PaymentIntent{TenantID: "t", ID: "p1"}); err == nil {
		t.Error("nil sql store must error")
	}
	if err := ns.Close(); err == nil {
		t.Error("nil sql store Close must error")
	}
	if got := ns.DriverInfo(); got != "sql:nil" {
		t.Errorf("nil DriverInfo = %q", got)
	}
	if err := ns.Transact(ctx, nil); err == nil {
		t.Error("Transact with nil callback must error before opening a transaction")
	}
	zero := &sqlstore.Store{}
	if _, err := zero.GetPayment(ctx, "t", "p1"); err == nil {
		t.Error("zero sql store must error")
	}
	// Dialect is trimmed; empty dialect and non-Postgres schema fail fast.
	st, err := sqlstore.Open(" sqlite ", ":memory:", sqlstore.Options{})
	if err != nil {
		t.Fatalf("padded dialect should be trimmed: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Errorf("second Close must be idempotent: %v", err)
	}
	if _, err := sqlstore.Open("", ":memory:", sqlstore.Options{}); err == nil || !strings.Contains(err.Error(), "dialect is required") {
		t.Fatalf("empty dialect err = %v", err)
	}
	if _, err := sqlstore.Open(sqlstore.DialectSQLite, ":memory:", sqlstore.Options{SchemaName: "payments"}); err == nil || !strings.Contains(err.Error(), "only supported for Postgres") {
		t.Fatalf("sqlite schema err = %v", err)
	}
	// Two journals with empty business references must both save (NULL ref).
	mem, err := sqlstore.Open(sqlstore.DialectSQLite, ":memory:", sqlstore.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer mem.Close()
	if err := mem.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"j1", "j2"} {
		if err := mem.SaveJournal(ctx, &store.JournalEntry{ID: id, TenantID: "t"}); err != nil {
			t.Fatalf("empty-ref journal %s: %v", id, err)
		}
	}
	// Nil context must not panic.
	if err := mem.SavePayment(nil, &store.PaymentIntent{TenantID: "t", ID: "p1"}); err != nil {
		t.Fatalf("nil ctx with SQL store: %v", err)
	}
}

func TestOpenRejectsUnsupportedDialect(t *testing.T) {
	_, err := sqlstore.Open(sqlstore.Dialect("mongodb"), "dsn", sqlstore.Options{})
	if err == nil || !strings.Contains(err.Error(), "unsupported dialect") {
		t.Fatalf("expected unsupported dialect error, got %v", err)
	}
}
