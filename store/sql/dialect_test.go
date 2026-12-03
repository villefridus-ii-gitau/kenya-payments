package sql

import (
	"context"
	stdsql "database/sql"
	"database/sql/driver"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/villefridus-ii-gitau/kenya-payments/store"
)

var (
	recordMu     sync.Mutex
	registerMock sync.Once
	recordedSQL  []string
)

type mockDriver struct{}
type mockConn struct{}
type mockStmt struct{ query string }
type mockResult struct{}

func (mockDriver) Open(string) (driver.Conn, error) { return mockConn{}, nil }
func (mockConn) Prepare(query string) (driver.Stmt, error) {
	recordMu.Lock()
	recordedSQL = append(recordedSQL, query)
	recordMu.Unlock()
	return mockStmt{query: query}, nil
}
func (mockConn) Close() error              { return nil }
func (mockConn) Begin() (driver.Tx, error) { return mockResult{}, nil }
func (mockStmt) Close() error              { return nil }
func (mockStmt) NumInput() int             { return 4 } // MERGE must bind id, tenant, ref_key, payload
func (s mockStmt) Exec([]driver.Value) (driver.Result, error) {
	return mockResult{}, nil
}
func (s mockStmt) Query([]driver.Value) (driver.Rows, error) {
	return nil, errors.New("unexpected query in this test")
}
func (mockResult) LastInsertId() (int64, error) { return 0, nil }
func (mockResult) RowsAffected() (int64, error) { return 1, nil }
func (mockResult) Commit() error                { return nil }
func (mockResult) Rollback() error              { return nil }

func TestDialectSpecificUpsertExecutesAtomicStatement(t *testing.T) {
	registerMock.Do(func() {
		stdsql.Register("kp_mock_sqlserver", mockDriver{})
		stdsql.Register("kp_mock_oracle", mockDriver{})
	})
	for _, dialect := range []Dialect{DialectSQLServer, DialectOracle} {
		recordMu.Lock()
		recordedSQL = nil
		recordMu.Unlock()
		driverName := "kp_mock_" + string(dialect)
		db, err := stdsql.Open(driverName, "")
		if err != nil {
			t.Fatal(err)
		}
		st, err := NewFromStdDB(db, Options{Dialect: dialect, TablePrefix: "kp_"})
		if err != nil {
			t.Fatal(err)
		}
		if err := st.SavePayment(context.Background(), &store.PaymentIntent{
			ID: "p1", TenantID: "t", IdempotencyKey: "k1",
		}); err != nil {
			t.Fatalf("%s: SavePayment: %v", dialect, err)
		}
		recordMu.Lock()
		statements := append([]string(nil), recordedSQL...)
		recordMu.Unlock()
		found := false
		for _, stmt := range statements {
			if strings.Contains(stmt, "MERGE INTO kp_payments") && strings.Contains(stmt, "WHEN NOT MATCHED THEN INSERT") {
				found = true
			}
			if strings.Contains(stmt, "UPDATE kp_payments SET") {
				t.Fatalf("%s used the racy UPDATE-then-INSERT fallback: %s", dialect, stmt)
			}
			if strings.Contains(stmt, "?") {
				t.Fatalf("%s emitted a placeholder unsupported by its dialect: %s", dialect, stmt)
			}
		}
		if !found {
			t.Fatalf("%s did not execute a MERGE statement: %v", dialect, statements)
		}
		_ = st.Close()
	}
}
