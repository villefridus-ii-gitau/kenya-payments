package sql_test

import (
	"strings"
	"testing"

	sqlstore "github.com/villefridus-ii-gitau/kenya-payments/store/sql"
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

func TestOpenRejectsUnsupportedDialect(t *testing.T) {
	_, err := sqlstore.Open(sqlstore.Dialect("mongodb"), "dsn", sqlstore.Options{})
	if err == nil || !strings.Contains(err.Error(), "unsupported dialect") {
		t.Fatalf("expected unsupported dialect error, got %v", err)
	}
}
