// Package drivers registers the pure-Go SQL drivers used by Kenya Payments.
//
// Import it for its side effects when you call sql.Open with DialectPostgres,
// DialectMySQL or DialectSQLite:
//
//	import _ "github.com/villefridus-ii-gitau/kenya-payments/store/sql/drivers"
//
// SQL Server and Oracle are supported by the SQL store's dialect-aware query
// generation, but their drivers are intentionally not bundled: import the
// driver of your choice (for example microsoft/go-mssqldb or sijms/go-ora/v2)
// yourself. All bundled drivers are pure Go, so no C toolchain or CGO is
// required on Linux, macOS or Windows.
package drivers

import (
	_ "github.com/go-sql-driver/mysql"
	_ "github.com/lib/pq"
	_ "modernc.org/sqlite"
)
