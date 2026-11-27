package sql

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/kenya-payments/kenya-payments/store"
	_ "github.com/kenya-payments/kenya-payments/store/sql/drivers"
)

func TestAtomicUpsertStatementForEverySupportedDialect(t *testing.T) {
	cases := []struct {
		dialect Dialect
		want    []string
	}{
		{DialectSQLite, []string{"ON CONFLICT (id) DO UPDATE"}},
		{DialectPostgres, []string{"ON CONFLICT (id) DO UPDATE", "$1"}},
		{DialectMySQL, []string{"ON DUPLICATE KEY UPDATE"}},
		{DialectSQLServer, []string{"MERGE INTO", "@p1", "WHEN NOT MATCHED THEN INSERT"}},
		{DialectOracle, []string{"MERGE INTO", ":1", "FROM dual", "WHEN NOT MATCHED THEN INSERT"}},
	}
	for _, tc := range cases {
		s := &Store{opts: Options{Dialect: tc.dialect, TablePrefix: "kp_"}}
		stmt, ok := s.atomicUpsertStatement("payments")
		if !ok {
			t.Fatalf("%s: no atomic upsert statement", tc.dialect)
		}
		for _, fragment := range tc.want {
			if !strings.Contains(stmt, fragment) {
				t.Errorf("%s: statement %q missing %q", tc.dialect, stmt, fragment)
			}
		}
		if strings.Contains(stmt, "UPDATE kp_payments SET") {
			t.Errorf("%s: fell back to the racy UPDATE-then-INSERT path", tc.dialect)
		}
	}
}

func TestIdempotencyKeyIsUniqueAcrossProcesses(t *testing.T) {
	ctx := context.Background()
	st, err := Open(DialectSQLite, ":memory:", Options{TablePrefix: "kp_"})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	p1 := &store.PaymentIntent{ID: "p1", TenantID: "t", IdempotencyKey: "same-key"}
	if err := st.SavePayment(ctx, p1); err != nil {
		t.Fatal(err)
	}
	p2 := &store.PaymentIntent{ID: "p2", TenantID: "t", IdempotencyKey: "same-key"}
	if err := st.SavePayment(ctx, p2); !errors.Is(err, store.ErrAlreadyExists) {
		t.Fatalf("duplicate idempotency key must map to ErrAlreadyExists, got %v", err)
	}
	// Payments without a key are still independent.
	if err := st.SavePayment(ctx, &store.PaymentIntent{ID: "p3", TenantID: "t"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SavePayment(ctx, &store.PaymentIntent{ID: "p4", TenantID: "t"}); err != nil {
		t.Fatal(err)
	}
	// A different tenant may reuse the key.
	if err := st.SavePayment(ctx, &store.PaymentIntent{ID: "p5", TenantID: "other", IdempotencyKey: "same-key"}); err != nil {
		t.Fatal(err)
	}
}

func TestNormalizeOptionsRejectsMisspelledDialect(t *testing.T) {
	_, err := normalizeOptions(Options{Dialect: "postgress"})
	if err == nil {
		t.Fatal("misspelled dialect must be rejected")
	}
	opts, err := normalizeOptions(Options{Dialect: "SQLITE"})
	if err != nil || opts.Dialect != DialectSQLite {
		t.Fatalf("normalized dialect = %q, err=%v", opts.Dialect, err)
	}
}
