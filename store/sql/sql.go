// Package sql implements store.Store over relational SQL databases including
// PostgreSQL, MySQL/MariaDB, SQLite, SQL Server, and Oracle.
package sql

import (
	"context"
	stdsql "database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/villefridus-ii-gitau/kenya-payments/store"
)

type Dialect string

const (
	DialectPostgres  Dialect = "postgres"
	DialectMySQL     Dialect = "mysql"
	DialectSQLite    Dialect = "sqlite"
	DialectSQLServer Dialect = "sqlserver"
	DialectOracle    Dialect = "oracle"
)

type Options struct {
	Dialect     Dialect
	TablePrefix string // Defaults to "kp_" to coexist safely in shared host app DBs
	SchemaName  string // Optional PostgreSQL schema (e.g. "payments")
}

type Store struct {
	db     *stdsql.DB
	opts   Options
	ownsDB bool

	closeOnce sync.Once
	closeErr  error

	// Process-local secondary indexes. They avoid loading and unmarshalling
	// every payment for point lookups; a scan fallback keeps them correct when
	// rows were written by another process or by an older version.
	checkoutIndex sync.Map // checkoutRequestID -> "tenant::id"
	orderIndex    sync.Map // tenant+"\x00"+orderRef -> "tenant::id"
}

var errStoreNotConfigured = errors.New("sql store is not configured")

// ready guards every exported method against nil/zero receivers and
// typed-nil *sql.DB handles, which otherwise panic on first use.
func (s *Store) ready() error {
	if s == nil || s.db == nil {
		return errStoreNotConfigured
	}
	return nil
}

func ctxOrBackground(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

// validIDPart rejects empty, whitespace-padded, overlong, non-UTF-8 and
// control-character identifiers (see the nosql store for rationale).
func validIDPart(s string) bool {
	if s == "" || len(s) > 128 || strings.TrimSpace(s) != s || !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

func validRecordIDs(tenantID, id string) bool {
	return validIDPart(tenantID) && validIDPart(id)
}

func validatePage(f store.Filter) error {
	if f.Limit < 0 || f.Offset < 0 {
		return fmt.Errorf("limit and offset must be non-negative")
	}
	return nil
}

// paginate slices a filtered, sorted result set (see the nosql store).
func paginate[T any](items []*T, f store.Filter) []*T {
	if f.Offset > 0 {
		if f.Offset >= len(items) {
			return items[:0]
		}
		items = items[f.Offset:]
	}
	if f.Limit > 0 && f.Limit < len(items) {
		items = items[:f.Limit]
	}
	return items
}

// indexKey builds a collision-free composite key for the secondary indexes.
func indexKey(parts ...string) string {
	return strings.Join(parts, "\x00")
}

var safeIdent = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func normalizeOptions(opts Options) (Options, error) {
	opts.Dialect = Dialect(strings.ToLower(strings.TrimSpace(string(opts.Dialect))))
	if opts.Dialect == "" {
		return opts, fmt.Errorf("dialect is required (postgres, mysql, sqlite, sqlserver, or oracle)")
	}
	// Validate even in shared-DB mode: an unrecognized dialect would otherwise
	// silently generate wrong placeholders and non-atomic upserts.
	switch opts.Dialect {
	case "postgres", "postgresql":
		opts.Dialect = DialectPostgres
	case "mysql":
		opts.Dialect = DialectMySQL
	case "sqlite", "sqlite3":
		opts.Dialect = DialectSQLite
	case "sqlserver", "mssql":
		opts.Dialect = DialectSQLServer
	case "oracle":
		opts.Dialect = DialectOracle
	default:
		return opts, fmt.Errorf("unsupported dialect %q", opts.Dialect)
	}
	if opts.TablePrefix == "" {
		opts.TablePrefix = "kp_"
	}
	if len(opts.TablePrefix) > 32 || !safeIdent.MatchString(opts.TablePrefix) {
		return opts, fmt.Errorf("invalid table prefix %q", opts.TablePrefix)
	}
	if opts.SchemaName != "" {
		if opts.Dialect != DialectPostgres {
			return opts, fmt.Errorf("schema name is only supported for Postgres (dialect %q)", opts.Dialect)
		}
		if len(opts.SchemaName) > 63 || !safeIdent.MatchString(opts.SchemaName) {
			return opts, fmt.Errorf("invalid schema name %q", opts.SchemaName)
		}
	}
	return opts, nil
}

// NewFromStdDB wraps an existing host application *sql.DB (shared DB mode).
func NewFromStdDB(db *stdsql.DB, opts Options) (*Store, error) {
	if db == nil {
		return nil, fmt.Errorf("nil *sql.DB")
	}
	clean, err := normalizeOptions(opts)
	if err != nil {
		return nil, err
	}
	return &Store{db: db, opts: clean, ownsDB: false}, nil
}

// Open opens a dedicated financial vault database connection.
func Open(dialect Dialect, dsn string, opts Options) (*Store, error) {
	return OpenContext(context.Background(), dialect, dsn, opts)
}

// OpenContext opens a dedicated database and verifies the connection.
func OpenContext(ctx context.Context, dialect Dialect, dsn string, opts Options) (*Store, error) {
	opts.Dialect = dialect
	clean, err := normalizeOptions(opts)
	if err != nil {
		return nil, err
	}
	var drv string
	switch clean.Dialect {
	case DialectPostgres:
		drv = "postgres"
	case DialectMySQL:
		drv = "mysql"
	case DialectSQLite:
		drv = "sqlite"
	case DialectSQLServer:
		drv = "sqlserver"
	case DialectOracle:
		drv = "oracle"
	default:
		return nil, fmt.Errorf("unsupported dialect %q", dialect)
	}
	dsn = strings.TrimSpace(dsn)
	if dsn == "" {
		return nil, fmt.Errorf("DSN is required")
	}
	if !driverRegistered(drv) {
		return nil, fmt.Errorf("SQL driver %q for dialect %q is not registered: import github.com/villefridus-ii-gitau/kenya-payments/store/sql/drivers (postgres, mysql, sqlite) or your own database/sql driver before calling sql.Open", drv, dialect)
	}
	if clean.Dialect == DialectSQLite {
		dsn, err = sqliteDSN(dsn)
		if err != nil {
			return nil, err
		}
	}
	db, err := stdsql.Open(drv, dsn)
	if err != nil {
		return nil, err
	}
	if clean.Dialect == DialectSQLite {
		db.SetMaxOpenConns(1)
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	return &Store{db: db, opts: clean, ownsDB: true}, nil
}

func sqliteDSN(dsn string) (string, error) {
	path, query, _ := strings.Cut(dsn, "?")
	options, err := url.ParseQuery(query)
	if err != nil {
		return "", fmt.Errorf("invalid SQLite connection options: %w", err)
	}
	if !options.Has("_txlock") {
		options.Set("_txlock", "immediate")
	}
	hasBusyTimeout := options.Has("_busy_timeout")
	for _, pragma := range options["_pragma"] {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(pragma)), "busy_timeout") {
			hasBusyTimeout = true
			break
		}
	}
	if !hasBusyTimeout {
		options.Add("_pragma", "busy_timeout(2500)")
	}
	return path + "?" + options.Encode(), nil
}

// driverRegistered reports whether a database/sql driver has been imported.
func driverRegistered(name string) bool {
	for _, d := range stdsql.Drivers() {
		if d == name {
			return true
		}
	}
	return false
}

func (s *Store) Close() error {
	if s == nil {
		return errStoreNotConfigured
	}
	s.closeOnce.Do(func() {
		if s.ownsDB && s.db != nil {
			s.closeErr = s.db.Close()
		}
	})
	return s.closeErr
}

func (s *Store) DriverInfo() string {
	if s == nil || s.db == nil {
		return "sql:nil"
	}
	info := fmt.Sprintf("sql:%s(prefix=%s,shared=%v)", s.opts.Dialect, s.opts.TablePrefix, !s.ownsDB)
	if s.opts.SchemaName != "" {
		info += "(schema=" + s.opts.SchemaName + ")"
	}
	return info
}

func (s *Store) table(base string) string {
	name := s.opts.TablePrefix + base
	if s.opts.SchemaName != "" && s.opts.Dialect == DialectPostgres {
		return s.opts.SchemaName + "." + name
	}
	return name
}

func (s *Store) ph(i int) string {
	switch s.opts.Dialect {
	case DialectPostgres:
		return fmt.Sprintf("$%d", i)
	case DialectSQLServer:
		return fmt.Sprintf("@p%d", i)
	case DialectOracle:
		return fmt.Sprintf(":%d", i)
	default:
		return "?"
	}
}

func (s *Store) Migrate(ctx context.Context) error {
	if err := s.ready(); err != nil {
		return err
	}
	ctx = ctxOrBackground(ctx)
	if s.opts.SchemaName != "" && s.opts.Dialect == DialectPostgres {
		if _, err := s.db.ExecContext(ctx, "CREATE SCHEMA IF NOT EXISTS "+s.opts.SchemaName); err != nil {
			return err
		}
	}
	payloadType := "TEXT"
	switch s.opts.Dialect {
	case DialectMySQL:
		payloadType = "MEDIUMTEXT"
	case DialectSQLServer:
		payloadType = "NVARCHAR(MAX)"
	case DialectOracle:
		payloadType = "CLOB"
	}
	for _, base := range []string{"payments", "invoices", "payouts", "journal_entries", "webhooks", "reconciliations", "provider_operations", "provider_operation_refs"} {
		columns := fmt.Sprintf("id VARCHAR(128) PRIMARY KEY, tenant_id VARCHAR(128) NOT NULL, ref_key VARCHAR(255), payload %s NOT NULL", payloadType)
		if err := s.createTable(ctx, base, columns); err != nil {
			return fmt.Errorf("migrating %s: %w", base, err)
		}
	}
	// A unique (tenant_id, ref_key) index makes idempotency enforcement
	// cross-process: two workers cannot both persist different payments for
	// the same caller-supplied key. Empty keys are stored as NULL so ordinary
	// payments remain unrestricted.
	for _, base := range []string{"payments", "payouts", "journal_entries"} {
		if err := s.createUniqueIndex(ctx, base, "ref_uq", "tenant_id, ref_key", true); err != nil {
			return fmt.Errorf("migrating idempotency index for %s: %w", base, err)
		}
	}
	sequenceType := "BIGINT"
	if s.opts.Dialect == DialectOracle {
		sequenceType = "NUMBER(19)"
	}
	columns := fmt.Sprintf("id VARCHAR(128) PRIMARY KEY, tenant_id VARCHAR(128) NOT NULL, seq %s NOT NULL, payload %s NOT NULL", sequenceType, payloadType)
	if err := s.createTable(ctx, "audit_log", columns); err != nil {
		return fmt.Errorf("migrating audit_log: %w", err)
	}
	if err := s.createUniqueIndex(ctx, "audit_log", "audit_seq_uq", "tenant_id, seq", false); err != nil {
		return fmt.Errorf("migrating audit sequence index: %w", err)
	}
	return nil
}

func (s *Store) createTable(ctx context.Context, base, columns string) error {
	table := s.table(base)
	ddl := fmt.Sprintf("CREATE TABLE IF NOT EXISTS %s (%s)", table, columns)
	switch s.opts.Dialect {
	case DialectMySQL:
		ddl += " ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin"
	case DialectSQLServer:
		ddl = fmt.Sprintf("IF OBJECT_ID(N'%s', N'U') IS NULL CREATE TABLE %s (%s)", table, table, columns)
	case DialectOracle:
		ddl = fmt.Sprintf("CREATE TABLE %s (%s)", table, columns)
	}
	_, err := s.db.ExecContext(ctx, ddl)
	if s.opts.Dialect == DialectOracle && err != nil && strings.Contains(err.Error(), "ORA-00955") {
		return nil
	}
	return err
}

func (s *Store) createUniqueIndex(ctx context.Context, base, suffix, columns string, nullableRef bool) error {
	table := s.table(base)
	name := s.opts.TablePrefix + base + "_" + suffix
	if !nullableRef {
		name = s.opts.TablePrefix + suffix // Preserve the existing audit index name.
	}
	ddl := fmt.Sprintf("CREATE UNIQUE INDEX %s ON %s (%s)", name, table, columns)
	switch s.opts.Dialect {
	case DialectPostgres, DialectSQLite:
		ddl = strings.Replace(ddl, "CREATE UNIQUE INDEX ", "CREATE UNIQUE INDEX IF NOT EXISTS ", 1)
	case DialectSQLServer:
		ddl = fmt.Sprintf("IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name=N'%s' AND object_id=OBJECT_ID(N'%s')) %s", name, table, ddl)
		if nullableRef {
			ddl += " WHERE ref_key IS NOT NULL"
		}
	}
	_, err := s.db.ExecContext(ctx, ddl)
	if err != nil && ((s.opts.Dialect == DialectMySQL && strings.Contains(err.Error(), "Error 1061")) ||
		(s.opts.Dialect == DialectOracle && strings.Contains(err.Error(), "ORA-00955"))) {
		return nil
	}
	return err
}

func (s *Store) DiscoverTables(ctx context.Context) ([]string, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	ctx = ctxOrBackground(ctx)
	var q string
	var args []any
	switch s.opts.Dialect {
	case DialectSQLite:
		q = `SELECT name FROM sqlite_master WHERE type='table' ORDER BY name`
	case DialectPostgres:
		q = `SELECT tablename FROM pg_tables WHERE schemaname=COALESCE(NULLIF($1,''), current_schema()) ORDER BY tablename`
		args = append(args, s.opts.SchemaName)
	case DialectMySQL:
		q = `SELECT table_name FROM information_schema.tables WHERE table_schema=DATABASE() ORDER BY table_name`
	case DialectOracle:
		q = `SELECT table_name FROM user_tables ORDER BY table_name`
	default:
		q = `SELECT table_name FROM information_schema.tables ORDER BY table_name`
	}
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("scanning discovered table name: %w", err)
		}
		out = append(out, name)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("enumerating tables: %w", err)
	}
	return out, nil
}

func (s *Store) upsert(ctx context.Context, base, id, tenantID, refKey string, obj any) error {
	raw, err := json.Marshal(obj)
	if err != nil {
		return err
	}
	ref := nullableKey(refKey)
	if stmt, ok := s.atomicUpsertStatement(base); ok {
		res, err := s.execRetryBusy(ctx, stmt, id, tenantID, ref, string(raw))
		if err != nil {
			return duplicateError(err)
		}
		if n, err := res.RowsAffected(); err == nil && n == 0 {
			return store.ErrAlreadyExists
		}
		return nil
	}
	// MySQL's native upsert reacts to any unique index, including ref_key.
	// Only update the requested row after an insert reports a conflict.
	if err := s.insert(ctx, base, id, tenantID, ref, raw); !errors.Is(err, store.ErrAlreadyExists) {
		return err
	}
	table := s.table(base)
	where := "id=? AND BINARY id=BINARY ? AND BINARY tenant_id=BINARY ?"
	res, err := s.execRetryBusy(ctx, "UPDATE "+table+" SET ref_key=?, payload=? WHERE "+where, ref, string(raw), id, id, tenantID)
	if err != nil {
		return duplicateError(err)
	}
	if n, err := res.RowsAffected(); err == nil && n > 0 {
		return nil
	}
	// An unchanged row reports zero changed rows by default on MySQL.
	var match string
	err = s.scanRowRetryBusy(ctx, &match, "SELECT id FROM "+table+" WHERE "+where, id, id, tenantID)
	if errors.Is(err, stdsql.ErrNoRows) {
		return store.ErrAlreadyExists
	}
	return err
}

func nullableKey(key string) any {
	if key == "" {
		return nil
	}
	return key
}

func duplicateError(err error) error {
	if isConstraintError(err) {
		return store.ErrAlreadyExists
	}
	return err
}

func (s *Store) insert(ctx context.Context, base, id, tenantID string, ref any, raw []byte) error {
	stmt := fmt.Sprintf(`INSERT INTO %s (id, tenant_id, ref_key, payload) VALUES (%s, %s, %s, %s)`,
		s.table(base), s.ph(1), s.ph(2), s.ph(3), s.ph(4))
	if s.opts.Dialect == DialectPostgres || s.opts.Dialect == DialectSQLite {
		stmt += " ON CONFLICT DO NOTHING"
	}
	res, err := s.execRetryBusy(ctx, stmt, id, tenantID, ref, string(raw))
	if err != nil {
		return duplicateError(err)
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return store.ErrAlreadyExists
	}
	return nil
}

func listRecords[T any](ctx context.Context, s *Store, base, tenantID string, include func(*T) bool) ([]*T, error) {
	query := "SELECT payload FROM " + s.table(base)
	var args []any
	if tenantID != "" {
		query += " WHERE tenant_id=" + s.ph(1)
		args = append(args, tenantID)
	}
	rows, err := s.queryRetryBusy(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list %s: %w", base, err)
	}
	defer rows.Close()

	records := make([]*T, 0)
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var record T
		if err := json.Unmarshal(raw, &record); err != nil {
			return nil, fmt.Errorf("corrupt stored record in %s: %w", base, err)
		}
		if include(&record) {
			records = append(records, &record)
		}
	}
	return records, rows.Err()
}

func (s *Store) SavePayment(ctx context.Context, p *store.PaymentIntent) error {
	if err := s.ready(); err != nil {
		return err
	}
	ctx = ctxOrBackground(ctx)
	if p == nil {
		return fmt.Errorf("payment is nil")
	}
	if !validRecordIDs(p.TenantID, p.ID) {
		return fmt.Errorf("payment requires a valid non-empty id and tenant_id")
	}
	key := p.TenantID + "::" + p.ID
	if err := s.upsert(ctx, "payments", key, p.TenantID, p.IdempotencyKey, p); err != nil {
		return err
	}
	if p.CheckoutRequestID != "" {
		s.checkoutIndex.Store(p.CheckoutRequestID, key)
	}
	if p.OrderReference != "" {
		s.orderIndex.Store(indexKey(p.TenantID, p.OrderReference), key)
	}
	return nil
}

func (s *Store) ReservePayment(ctx context.Context, p *store.PaymentIntent) error {
	if err := s.ready(); err != nil {
		return err
	}
	ctx = ctxOrBackground(ctx)
	if p == nil || !validRecordIDs(p.TenantID, p.ID) {
		return fmt.Errorf("payment requires a valid non-empty id and tenant_id")
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return s.insert(ctx, "payments", p.TenantID+"::"+p.ID, p.TenantID, nullableKey(p.IdempotencyKey), raw)
}

// getPaymentByRowKey is the O(1) point lookup used by the secondary indexes.
func (s *Store) getPaymentByRowKey(ctx context.Context, key string) (*store.PaymentIntent, error) {
	var raw string
	if err := s.scanRowRetryBusy(ctx, &raw, fmt.Sprintf(`SELECT payload FROM %s WHERE id=%s`, s.table("payments"), s.ph(1)), key); err != nil {
		if err == stdsql.ErrNoRows {
			return nil, store.ErrNotFound
		}
		return nil, err
	}
	var p store.PaymentIntent
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return nil, err
	}
	return &p, nil
}

func (s *Store) GetPayment(ctx context.Context, tenantID, id string) (*store.PaymentIntent, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	ctx = ctxOrBackground(ctx)
	var raw string
	if err := s.scanRowRetryBusy(ctx, &raw, fmt.Sprintf(`SELECT payload FROM %s WHERE id=%s`, s.table("payments"), s.ph(1)), tenantID+"::"+id); err != nil {
		if err == stdsql.ErrNoRows {
			return nil, store.ErrNotFound
		}
		return nil, err
	}
	var p store.PaymentIntent
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return nil, fmt.Errorf("corrupt stored record: %w", err)
	}
	if p.TenantID != tenantID || p.ID != id {
		return nil, store.ErrNotFound
	}
	return &p, nil
}

func (s *Store) GetPaymentByIdempotencyKey(ctx context.Context, tenantID, key string) (*store.PaymentIntent, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	ctx = ctxOrBackground(ctx)
	if key == "" {
		return nil, store.ErrNotFound
	}
	var raw string
	err := s.scanRowRetryBusy(ctx, &raw, fmt.Sprintf(`SELECT payload FROM %s WHERE tenant_id=%s AND ref_key=%s`, s.table("payments"), s.ph(1), s.ph(2)), tenantID, key)
	if err != nil {
		if err == stdsql.ErrNoRows {
			return nil, store.ErrNotFound
		}
		return nil, err
	}
	var p store.PaymentIntent
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return nil, fmt.Errorf("corrupt stored record: %w", err)
	}
	if p.TenantID != tenantID || p.IdempotencyKey != key {
		return nil, store.ErrNotFound
	}
	return &p, nil
}

func (s *Store) GetPaymentByCheckoutRequestID(ctx context.Context, cid string) (*store.PaymentIntent, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	ctx = ctxOrBackground(ctx)
	if cid == "" {
		return nil, store.ErrNotFound
	}
	if key, ok := s.checkoutIndex.Load(cid); ok {
		if p, err := s.getPaymentByRowKey(ctx, key.(string)); err == nil && p.CheckoutRequestID == cid {
			return p, nil
		}
	}
	// Fallback: data written before this index existed, or by another process.
	list, err := s.ListPayments(ctx, store.Filter{})
	if err != nil {
		return nil, err
	}
	for _, p := range list {
		if p.CheckoutRequestID == cid {
			s.checkoutIndex.Store(cid, p.TenantID+"::"+p.ID)
			return p, nil
		}
	}
	return nil, store.ErrNotFound
}

func (s *Store) GetPaymentByOrderRef(ctx context.Context, tenantID, orderRef string) (*store.PaymentIntent, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	ctx = ctxOrBackground(ctx)
	if orderRef == "" {
		return nil, store.ErrNotFound
	}
	idxKey := indexKey(tenantID, orderRef)
	if key, ok := s.orderIndex.Load(idxKey); ok {
		if p, err := s.getPaymentByRowKey(ctx, key.(string)); err == nil && p.TenantID == tenantID && p.OrderReference == orderRef {
			return p, nil
		}
	}
	list, err := s.ListPayments(ctx, store.Filter{TenantID: tenantID})
	if err != nil {
		return nil, err
	}
	for _, p := range list {
		if p.OrderReference == orderRef {
			s.orderIndex.Store(idxKey, p.TenantID+"::"+p.ID)
			return p, nil
		}
	}
	return nil, store.ErrNotFound
}

func (s *Store) ListPayments(ctx context.Context, f store.Filter) ([]*store.PaymentIntent, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	ctx = ctxOrBackground(ctx)
	if err := validatePage(f); err != nil {
		return nil, err
	}
	records, err := listRecords(ctx, s, "payments", f.TenantID, func(record *store.PaymentIntent) bool {
		return (f.TenantID == "" || record.TenantID == f.TenantID) && (f.Status == "" || record.Status == f.Status) && (f.Rail == "" || record.Rail == f.Rail)
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(records, func(i, j int) bool { return records[i].CreatedAt.Before(records[j].CreatedAt) })
	return paginate(records, f), nil
}

func (s *Store) SaveInvoice(ctx context.Context, inv *store.Invoice) error {
	if err := s.ready(); err != nil {
		return err
	}
	ctx = ctxOrBackground(ctx)
	if inv == nil {
		return fmt.Errorf("invoice is nil")
	}
	if !validRecordIDs(inv.TenantID, inv.ID) {
		return fmt.Errorf("invoice requires a valid non-empty id and tenant_id")
	}
	return s.upsert(ctx, "invoices", inv.TenantID+"::"+inv.ID, inv.TenantID, inv.InvoiceNumber, inv)
}

func (s *Store) GetInvoice(ctx context.Context, tenantID, id string) (*store.Invoice, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	ctx = ctxOrBackground(ctx)
	var raw string
	if err := s.scanRowRetryBusy(ctx, &raw, fmt.Sprintf(`SELECT payload FROM %s WHERE id=%s`, s.table("invoices"), s.ph(1)), tenantID+"::"+id); err != nil {
		if err == stdsql.ErrNoRows {
			return nil, store.ErrNotFound
		}
		return nil, err
	}
	var inv store.Invoice
	if err := json.Unmarshal([]byte(raw), &inv); err != nil {
		return nil, fmt.Errorf("corrupt stored record: %w", err)
	}
	if inv.TenantID != tenantID || inv.ID != id {
		return nil, store.ErrNotFound
	}
	return &inv, nil
}

func (s *Store) ListInvoices(ctx context.Context, f store.Filter) ([]*store.Invoice, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	ctx = ctxOrBackground(ctx)
	if err := validatePage(f); err != nil {
		return nil, err
	}
	records, err := listRecords(ctx, s, "invoices", f.TenantID, func(record *store.Invoice) bool {
		return (f.TenantID == "" || record.TenantID == f.TenantID)
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(records, func(i, j int) bool {
		if !records[i].IssuedAt.Equal(records[j].IssuedAt) {
			return records[i].IssuedAt.Before(records[j].IssuedAt)
		}
		return records[i].ID < records[j].ID
	})
	return paginate(records, f), nil
}

func (s *Store) SavePayout(ctx context.Context, p *store.Payout) error {
	if err := s.ready(); err != nil {
		return err
	}
	ctx = ctxOrBackground(ctx)
	if p == nil {
		return fmt.Errorf("payout is nil")
	}
	if !validRecordIDs(p.TenantID, p.ID) {
		return fmt.Errorf("payout requires a valid non-empty id and tenant_id")
	}
	return s.upsert(ctx, "payouts", p.TenantID+"::"+p.ID, p.TenantID, p.IdempotencyKey, p)
}

func (s *Store) ReservePayout(ctx context.Context, p *store.Payout) error {
	if err := s.ready(); err != nil {
		return err
	}
	ctx = ctxOrBackground(ctx)
	if p == nil || !validRecordIDs(p.TenantID, p.ID) {
		return fmt.Errorf("payout requires a valid non-empty id and tenant_id")
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return s.insert(ctx, "payouts", p.TenantID+"::"+p.ID, p.TenantID, nullableKey(p.IdempotencyKey), raw)
}

func (s *Store) GetPayout(ctx context.Context, tenantID, id string) (*store.Payout, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	ctx = ctxOrBackground(ctx)
	var raw string
	if err := s.scanRowRetryBusy(ctx, &raw, fmt.Sprintf(`SELECT payload FROM %s WHERE id=%s`, s.table("payouts"), s.ph(1)), tenantID+"::"+id); err != nil {
		if err == stdsql.ErrNoRows {
			return nil, store.ErrNotFound
		}
		return nil, err
	}
	var p store.Payout
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return nil, fmt.Errorf("corrupt stored record: %w", err)
	}
	if p.TenantID != tenantID || p.ID != id {
		return nil, store.ErrNotFound
	}
	return &p, nil
}

func (s *Store) GetPayoutByIdempotencyKey(ctx context.Context, tenantID, key string) (*store.Payout, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	ctx = ctxOrBackground(ctx)
	if key == "" {
		return nil, store.ErrNotFound
	}
	var raw string
	err := s.scanRowRetryBusy(ctx, &raw, fmt.Sprintf(`SELECT payload FROM %s WHERE tenant_id=%s AND ref_key=%s`, s.table("payouts"), s.ph(1), s.ph(2)), tenantID, key)
	if err != nil {
		if err == stdsql.ErrNoRows {
			return nil, store.ErrNotFound
		}
		return nil, err
	}
	var p store.Payout
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return nil, fmt.Errorf("corrupt stored record: %w", err)
	}
	if p.TenantID != tenantID || p.IdempotencyKey != key {
		return nil, store.ErrNotFound
	}
	return &p, nil
}

func (s *Store) ListPayouts(ctx context.Context, f store.Filter) ([]*store.Payout, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	ctx = ctxOrBackground(ctx)
	if err := validatePage(f); err != nil {
		return nil, err
	}
	records, err := listRecords(ctx, s, "payouts", f.TenantID, func(record *store.Payout) bool {
		return (f.TenantID == "" || record.TenantID == f.TenantID)
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(records, func(i, j int) bool {
		if !records[i].CreatedAt.Equal(records[j].CreatedAt) {
			return records[i].CreatedAt.Before(records[j].CreatedAt)
		}
		return records[i].ID < records[j].ID
	})
	return paginate(records, f), nil
}

func (s *Store) SaveJournal(ctx context.Context, j *store.JournalEntry) error {
	if err := s.ready(); err != nil {
		return err
	}
	ctx = ctxOrBackground(ctx)
	if j == nil {
		return fmt.Errorf("journal is nil")
	}
	if !validRecordIDs(j.TenantID, j.ID) {
		return fmt.Errorf("journal requires a valid non-empty id and tenant_id")
	}
	// Include the reference type so a payment settlement and its refund can
	// both post journals for the same payment ID, while duplicate postings of
	// the same operation are rejected by the unique (tenant, ref_key) index.
	raw, err := json.Marshal(j)
	if err != nil {
		return err
	}
	var ref any
	if j.ReferenceType != "" || j.ReferenceID != "" {
		ref = j.ReferenceType + "::" + j.ReferenceID
	}
	return s.insert(ctx, "journal_entries", j.TenantID+"::"+j.ID, j.TenantID, ref, raw)
}

func (s *Store) ListJournals(ctx context.Context, f store.Filter) ([]*store.JournalEntry, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	ctx = ctxOrBackground(ctx)
	if err := validatePage(f); err != nil {
		return nil, err
	}
	records, err := listRecords(ctx, s, "journal_entries", f.TenantID, func(record *store.JournalEntry) bool {
		return (f.TenantID == "" || record.TenantID == f.TenantID) && (f.RefID == "" || record.ReferenceID == f.RefID)
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(records, func(i, j int) bool { return records[i].PostedAt.Before(records[j].PostedAt) })
	return paginate(records, f), nil
}

func (s *Store) GetJournalByReference(ctx context.Context, tenantID, referenceType, referenceID string) (*store.JournalEntry, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	ctx = ctxOrBackground(ctx)
	var raw string
	query := fmt.Sprintf("SELECT payload FROM %s WHERE tenant_id=%s AND ref_key=%s", s.table("journal_entries"), s.ph(1), s.ph(2))
	if err := s.scanRowRetryBusy(ctx, &raw, query, tenantID, referenceType+"::"+referenceID); err != nil {
		if errors.Is(err, stdsql.ErrNoRows) {
			return nil, store.ErrNotFound
		}
		return nil, err
	}
	var journal store.JournalEntry
	if err := json.Unmarshal([]byte(raw), &journal); err != nil {
		return nil, fmt.Errorf("corrupt stored journal: %w", err)
	}
	if journal.TenantID != tenantID || journal.ReferenceType != referenceType || journal.ReferenceID != referenceID {
		return nil, store.ErrNotFound
	}
	return &journal, nil
}

func (s *Store) HasWebhookEvent(ctx context.Context, provider, eventKey string) (bool, error) {
	if err := s.ready(); err != nil {
		return false, err
	}
	ctx = ctxOrBackground(ctx)
	var id string
	err := s.scanRowRetryBusy(ctx, &id, fmt.Sprintf(`SELECT id FROM %s WHERE id=%s`, s.table("webhooks"), s.ph(1)), provider+"::"+eventKey)
	if err != nil {
		if err == stdsql.ErrNoRows {
			return false, nil
		}
		return false, fmt.Errorf("check webhook event: %w", err)
	}
	return true, nil
}

func (s *Store) SaveWebhookEvent(ctx context.Context, w *store.WebhookRecord) error {
	if err := s.ready(); err != nil {
		return err
	}
	ctx = ctxOrBackground(ctx)
	if w == nil {
		return fmt.Errorf("webhook record is nil")
	}
	if !validRecordIDs(w.TenantID, w.ID) {
		return fmt.Errorf("webhook record requires a valid non-empty id and tenant_id")
	}
	if !validIDPart(w.Provider) || strings.Contains(w.Provider, "::") || strings.TrimSpace(w.EventKey) == "" {
		return fmt.Errorf("webhook record requires a valid provider and event key")
	}
	return s.upsert(ctx, "webhooks", w.Provider+"::"+w.EventKey, w.TenantID, w.EventKey, w)
}

func (s *Store) SaveReconciliation(ctx context.Context, r *store.ReconciliationReport) error {
	if err := s.ready(); err != nil {
		return err
	}
	ctx = ctxOrBackground(ctx)
	if r == nil {
		return fmt.Errorf("reconciliation report is nil")
	}
	if !validRecordIDs(r.TenantID, r.ID) {
		return fmt.Errorf("reconciliation report requires a valid non-empty id and tenant_id")
	}
	return s.upsert(ctx, "reconciliations", r.TenantID+"::"+r.ID, r.TenantID, r.Provider, r)
}

func (s *Store) ListReconciliations(ctx context.Context, f store.Filter) ([]*store.ReconciliationReport, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	ctx = ctxOrBackground(ctx)
	if err := validatePage(f); err != nil {
		return nil, err
	}
	records, err := listRecords(ctx, s, "reconciliations", f.TenantID, func(record *store.ReconciliationReport) bool {
		return (f.TenantID == "" || record.TenantID == f.TenantID)
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(records, func(i, j int) bool {
		if !records[i].GeneratedAt.Equal(records[j].GeneratedAt) {
			return records[i].GeneratedAt.Before(records[j].GeneratedAt)
		}
		return records[i].ID < records[j].ID
	})
	return paginate(records, f), nil
}

func (s *Store) AppendAudit(ctx context.Context, entry *store.AuditEntry) error {
	if err := s.ready(); err != nil {
		return err
	}
	ctx = ctxOrBackground(ctx)
	if entry == nil {
		return fmt.Errorf("audit entry is nil")
	}
	if !validRecordIDs(entry.TenantID, entry.ID) {
		return fmt.Errorf("audit entry requires a valid non-empty id and tenant_id")
	}
	raw, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	ins := fmt.Sprintf(`INSERT INTO %s (id, tenant_id, seq, payload) VALUES (%s, %s, %s, %s)`,
		s.table("audit_log"), s.ph(1), s.ph(2), s.ph(3), s.ph(4))
	_, err = s.execRetryBusy(ctx, ins, entry.TenantID+"::"+entry.ID, entry.TenantID, entry.Sequence, string(raw))
	return err
}

func (s *Store) ListAudit(ctx context.Context, f store.Filter) ([]*store.AuditEntry, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	ctx = ctxOrBackground(ctx)
	if err := validatePage(f); err != nil {
		return nil, err
	}
	tbl := s.table("audit_log")
	var rows *stdsql.Rows
	var err error
	if f.TenantID != "" {
		rows, err = s.queryRetryBusy(ctx, fmt.Sprintf(`SELECT payload FROM %s WHERE tenant_id=%s ORDER BY seq ASC`, tbl, s.ph(1)), f.TenantID)
	} else {
		rows, err = s.queryRetryBusy(ctx, fmt.Sprintf(`SELECT payload FROM %s ORDER BY seq ASC`, tbl))
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*store.AuditEntry, 0)
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		var a store.AuditEntry
		dec := json.NewDecoder(strings.NewReader(p))
		dec.UseNumber()
		if err := dec.Decode(&a); err != nil {
			return nil, fmt.Errorf("corrupt stored audit record: %w", err)
		}
		if f.TenantID == "" || a.TenantID == f.TenantID {
			out = append(out, &a)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return paginate(out, f), nil
}

func (s *Store) LastAudit(ctx context.Context, tenantID string) (*store.AuditEntry, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	ctx = ctxOrBackground(ctx)
	where := fmt.Sprintf(" FROM %s WHERE tenant_id=%s ORDER BY seq DESC", s.table("audit_log"), s.ph(1))
	query := "SELECT payload" + where + " LIMIT 1"
	switch s.opts.Dialect {
	case DialectSQLServer:
		query = "SELECT TOP (1) payload" + where
	case DialectOracle:
		query = "SELECT payload" + where + " FETCH FIRST 1 ROWS ONLY"
	}
	var raw string
	if err := s.scanRowRetryBusy(ctx, &raw, query, tenantID); err != nil {
		if errors.Is(err, stdsql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	var entry store.AuditEntry
	if err := json.Unmarshal([]byte(raw), &entry); err != nil {
		return nil, fmt.Errorf("corrupt stored audit record: %w", err)
	}
	if entry.TenantID != tenantID {
		return nil, fmt.Errorf("stored audit record has mismatched tenant")
	}
	return &entry, nil
}

// AppendAuditAtomic allocates the next sequence and appends the linked entry.
func (s *Store) AppendAuditAtomic(ctx context.Context, entry *store.AuditEntry, assign func(*store.AuditEntry) error) error {
	if err := s.ready(); err != nil {
		return err
	}
	ctx = ctxOrBackground(ctx)
	if assign == nil {
		return fmt.Errorf("audit assign callback is nil")
	}
	if entry == nil {
		return fmt.Errorf("audit entry is nil")
	}
	return s.Transact(ctx, func(ctx context.Context) error {
		last, err := s.LastAudit(ctx, entry.TenantID)
		if err != nil {
			return err
		}
		entry.Sequence, entry.PrevHash = 1, "GENESIS"
		if last != nil {
			entry.Sequence, entry.PrevHash = last.Sequence+1, last.EntryHash
		}
		if assign != nil {
			if err := assign(entry); err != nil {
				return err
			}
		}
		if err := s.AppendAudit(ctx, entry); isConstraintError(err) {
			return errAuditSequenceConflict
		} else {
			return err
		}
	})
}

// isConstraintError recognizes duplicate-key / already-exists errors across dialects.
func isConstraintError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	var state interface{ SQLState() string }
	if errors.As(err, &state) && state.SQLState() == "23505" {
		return true
	}
	return strings.Contains(msg, "unique constraint") || strings.Contains(msg, "duplicate key") || strings.Contains(msg, "duplicate entry")
}

// execRetryBusy retries transient SQLITE_BUSY/lock contention from a second
// connection (a second process in all but name) before surfacing the error.
func (s *Store) execRetryBusy(ctx context.Context, stmt string, args ...any) (stdsql.Result, error) {
	if tx := s.transaction(ctx); tx != nil {
		return tx.ExecContext(ctx, stmt, args...)
	}
	const attempts = 50
	var res stdsql.Result
	var err error
	for i := 0; i < attempts; i++ {
		res, err = s.db.ExecContext(ctx, stmt, args...)
		if err == nil || !isBusyError(err) {
			return res, err
		}
		if !backoff(ctx, i) {
			return nil, ctx.Err()
		}
	}
	return nil, err
}

// queryRetryBusy retries SELECTs that hit a transient write lock on SQLite.
func (s *Store) queryRetryBusy(ctx context.Context, query string, args ...any) (*stdsql.Rows, error) {
	if tx := s.transaction(ctx); tx != nil {
		return tx.QueryContext(ctx, query, args...)
	}
	const attempts = 50
	var rows *stdsql.Rows
	var err error
	for i := 0; i < attempts; i++ {
		rows, err = s.db.QueryContext(ctx, query, args...)
		if err == nil || !isBusyError(err) {
			return rows, err
		}
		if !backoff(ctx, i) {
			return nil, ctx.Err()
		}
	}
	return nil, err
}

// scanRowRetryBusy retries a point lookup whose Scan hits a transient lock.
func (s *Store) scanRowRetryBusy(ctx context.Context, dest any, query string, args ...any) error {
	if tx := s.transaction(ctx); tx != nil {
		return tx.QueryRowContext(ctx, query, args...).Scan(dest)
	}
	const attempts = 50
	var err error
	for i := 0; i < attempts; i++ {
		err = s.db.QueryRowContext(ctx, query, args...).Scan(dest)
		if err == nil || err == stdsql.ErrNoRows || !isBusyError(err) {
			return err
		}
		if !backoff(ctx, i) {
			return ctx.Err()
		}
	}
	return err
}

// backoff waits briefly before retrying a transient lock error. It returns
// false when the caller's context is done, so retries never hang indefinitely.
func backoff(ctx context.Context, attempt int) bool {
	delay := time.Duration(attempt+1) * 5 * time.Millisecond
	if delay > 100*time.Millisecond {
		delay = 100 * time.Millisecond
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func isBusyError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	var state interface{ SQLState() string }
	if errors.As(err, &state) {
		switch state.SQLState() {
		case "40001", "40P01", "55P03":
			return true
		}
	}
	return strings.Contains(msg, "database is locked") || strings.Contains(msg, "sqlite_busy") ||
		strings.Contains(msg, "deadlock") || strings.Contains(msg, "lock timeout") || strings.Contains(msg, "lock wait timeout")
}

// atomicUpsertStatement returns one statement for dialects with native upsert
// support. SQL Server and Oracle use MERGE so concurrent inserts of the same
// payment cannot both fail UPDATE and race into INSERT.
func (s *Store) atomicUpsertStatement(base string) (string, bool) {
	tbl := s.table(base)
	values := fmt.Sprintf(`(%s, %s, %s, %s)`, s.ph(1), s.ph(2), s.ph(3), s.ph(4))
	switch s.opts.Dialect {
	case DialectPostgres, DialectSQLite:
		return fmt.Sprintf(`INSERT INTO %s AS existing (id, tenant_id, ref_key, payload) VALUES %s ON CONFLICT (id) DO UPDATE SET ref_key=EXCLUDED.ref_key, payload=EXCLUDED.payload WHERE existing.tenant_id=EXCLUDED.tenant_id`, tbl, values), true
	case DialectSQLServer:
		return fmt.Sprintf(`MERGE INTO %s WITH (HOLDLOCK) AS T USING (SELECT %s AS id, %s AS tenant_id, %s AS ref_key, %s AS payload) AS S ON T.id=S.id AND CONVERT(VARBINARY(512),T.id)=CONVERT(VARBINARY(512),S.id) AND CONVERT(VARBINARY(512),T.tenant_id)=CONVERT(VARBINARY(512),S.tenant_id) WHEN MATCHED THEN UPDATE SET ref_key=S.ref_key, payload=S.payload WHEN NOT MATCHED THEN INSERT (id, tenant_id, ref_key, payload) VALUES (S.id, S.tenant_id, S.ref_key, S.payload);`,
			tbl, s.ph(1), s.ph(2), s.ph(3), s.ph(4)), true
	case DialectOracle:
		return fmt.Sprintf(`MERGE INTO %s T USING (SELECT %s AS id, %s AS tenant_id, %s AS ref_key, %s AS payload FROM dual) S ON (T.id=S.id AND T.tenant_id=S.tenant_id) WHEN MATCHED THEN UPDATE SET T.ref_key=S.ref_key, T.payload=S.payload WHEN NOT MATCHED THEN INSERT (id, tenant_id, ref_key, payload) VALUES (S.id, S.tenant_id, S.ref_key, S.payload)`,
			tbl, s.ph(1), s.ph(2), s.ph(3), s.ph(4)), true
	default:
		return "", false
	}
}
