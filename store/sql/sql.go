// Package sql implements store.Store over relational SQL databases including
// PostgreSQL, MySQL/MariaDB, SQLite, SQL Server, and Oracle.
package sql

import (
	"context"
	stdsql "database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/kenya-payments/kenya-payments/store"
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

	// Process-local secondary indexes. They avoid loading and unmarshalling
	// every payment for point lookups; a scan fallback keeps them correct when
	// rows were written by another process or by an older version.
	checkoutIndex sync.Map // checkoutRequestID -> "tenant::id"
	orderIndex    sync.Map // tenant+"\x00"+orderRef -> "tenant::id"
}

// indexKey builds a collision-free composite key for the secondary indexes.
func indexKey(parts ...string) string {
	return strings.Join(parts, "\x00")
}

var safeIdent = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func normalizeOptions(opts Options) (Options, error) {
	if opts.Dialect == "" {
		opts.Dialect = DialectPostgres
	}
	// Validate even in shared-DB mode: an unrecognized dialect would otherwise
	// silently generate wrong placeholders and non-atomic upserts.
	switch strings.ToLower(string(opts.Dialect)) {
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
	if !safeIdent.MatchString(opts.TablePrefix) {
		return opts, fmt.Errorf("invalid table prefix %q", opts.TablePrefix)
	}
	if opts.SchemaName != "" && !safeIdent.MatchString(opts.SchemaName) {
		return opts, fmt.Errorf("invalid schema name %q", opts.SchemaName)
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
	if !driverRegistered(drv) {
		return nil, fmt.Errorf("SQL driver %q for dialect %q is not registered: import github.com/kenya-payments/kenya-payments/store/sql/drivers (postgres, mysql, sqlite) or your own database/sql driver before calling sql.Open", drv, dialect)
	}
	db, err := stdsql.Open(drv, dsn)
	if err != nil {
		return nil, err
	}
	if dialect == DialectSQLite {
		db.SetMaxOpenConns(1)
	}
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return &Store{db: db, opts: clean, ownsDB: true}, nil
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
	if s.ownsDB && s.db != nil {
		return s.db.Close()
	}
	return nil
}

func (s *Store) DriverInfo() string {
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
	if s.opts.SchemaName != "" && s.opts.Dialect == DialectPostgres {
		if _, err := s.db.ExecContext(ctx, "CREATE SCHEMA IF NOT EXISTS "+s.opts.SchemaName); err != nil {
			return err
		}
	}
	for _, base := range []string{"payments", "invoices", "payouts", "journal_entries", "webhooks", "reconciliations"} {
		ddl := fmt.Sprintf(
			`CREATE TABLE IF NOT EXISTS %s (id VARCHAR(128) PRIMARY KEY, tenant_id VARCHAR(128) NOT NULL, ref_key VARCHAR(255), payload TEXT NOT NULL)`,
			s.table(base),
		)
		if _, err := s.db.ExecContext(ctx, ddl); err != nil {
			return fmt.Errorf("migrating %s: %w", base, err)
		}
	}
	// A unique (tenant_id, ref_key) index makes idempotency enforcement
	// cross-process: two workers cannot both persist different payments for
	// the same caller-supplied key. Empty keys are stored as NULL so ordinary
	// payments remain unrestricted.
	for _, base := range []string{"payments", "payouts", "journal_entries"} {
		idx := fmt.Sprintf(`CREATE UNIQUE INDEX IF NOT EXISTS %s ON %s (tenant_id, ref_key)`, s.table(base+"_ref_uq"), s.table(base))
		if _, err := s.db.ExecContext(ctx, idx); err != nil && !isConstraintError(err) {
			return fmt.Errorf("migrating idempotency index for %s: %w", base, err)
		}
	}
	auditDDL := fmt.Sprintf(
		`CREATE TABLE IF NOT EXISTS %s (id VARCHAR(128) PRIMARY KEY, tenant_id VARCHAR(128) NOT NULL, seq BIGINT NOT NULL, payload TEXT NOT NULL)`,
		s.table("audit_log"),
	)
	if _, err := s.db.ExecContext(ctx, auditDDL); err != nil {
		return fmt.Errorf("migrating audit_log: %w", err)
	}
	seqIndex := fmt.Sprintf(`CREATE UNIQUE INDEX IF NOT EXISTS %s ON %s (tenant_id, seq)`, s.table("audit_seq_uq"), s.table("audit_log"))
	if _, err := s.db.ExecContext(ctx, seqIndex); err != nil {
		// Older databases may already contain duplicate sequences; do not make
		// migration fatal, but atomic appends will then report contention.
		_ = err
	}
	return nil
}

func (s *Store) DiscoverTables(ctx context.Context) ([]string, error) {
	var q string
	switch s.opts.Dialect {
	case DialectSQLite:
		q = `SELECT name FROM sqlite_master WHERE type='table' ORDER BY name`
	case DialectPostgres:
		q = `SELECT tablename FROM pg_tables WHERE schemaname NOT IN ('pg_catalog','information_schema') ORDER BY tablename`
	default:
		q = `SELECT table_name FROM information_schema.tables ORDER BY table_name`
	}
	rows, err := s.db.QueryContext(ctx, q)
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
	tbl := s.table(base)
	values := fmt.Sprintf(`(%s, %s, %s, %s)`, s.ph(1), s.ph(2), s.ph(3), s.ph(4))
	var ref any = refKey
	if refKey == "" {
		ref = nil // multiple NULLs are allowed; empty keys must not collide
	}
	args := []any{id, tenantID, ref, string(raw)}
	if stmt, ok := s.atomicUpsertStatement(base); ok {
		if _, err := s.execRetryBusy(ctx, stmt, args...); err != nil {
			if isConstraintError(err) {
				return fmt.Errorf("%w: %v", store.ErrAlreadyExists, err)
			}
			return err
		}
		return nil
	}
	switch s.opts.Dialect {
	default:
		upd := fmt.Sprintf(`UPDATE %s SET tenant_id=%s, ref_key=%s, payload=%s WHERE id=%s`, tbl, s.ph(1), s.ph(2), s.ph(3), s.ph(4))
		res, err := s.db.ExecContext(ctx, upd, tenantID, ref, string(raw), id)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err == nil && n > 0 {
			return nil
		}
		ins := fmt.Sprintf(`INSERT INTO %s (id, tenant_id, ref_key, payload) VALUES %s`, tbl, values)
		_, err = s.db.ExecContext(ctx, ins, id, tenantID, ref, string(raw))
		return err
	}
}

func (s *Store) loadPayloads(ctx context.Context, base, tenantID string) ([][]byte, error) {
	tbl := s.table(base)
	var rows *stdsql.Rows
	var err error
	if tenantID != "" {
		rows, err = s.queryRetryBusy(ctx, fmt.Sprintf(`SELECT payload FROM %s WHERE tenant_id=%s`, tbl, s.ph(1)), tenantID)
	} else {
		rows, err = s.queryRetryBusy(ctx, fmt.Sprintf(`SELECT payload FROM %s`, tbl))
	}
	if err != nil {
		return nil, fmt.Errorf("list %s: %w", base, err)
	}
	defer rows.Close()
	var out [][]byte
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		out = append(out, []byte(p))
	}
	return out, rows.Err()
}

func (s *Store) SavePayment(ctx context.Context, p *store.PaymentIntent) error {
	if p == nil {
		return fmt.Errorf("payment is nil")
	}
	if strings.TrimSpace(p.TenantID) == "" || strings.TrimSpace(p.ID) == "" ||
		!utf8.ValidString(p.TenantID) || !utf8.ValidString(p.ID) {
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

// getPaymentByRowKey is the O(1) point lookup used by the secondary indexes.
func (s *Store) getPaymentByRowKey(ctx context.Context, key string) (*store.PaymentIntent, error) {
	row := s.db.QueryRowContext(ctx, fmt.Sprintf(`SELECT payload FROM %s WHERE id=%s`, s.table("payments"), s.ph(1)), key)
	var raw string
	if err := row.Scan(&raw); err != nil {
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
	row := s.db.QueryRowContext(ctx, fmt.Sprintf(`SELECT payload FROM %s WHERE id=%s`, s.table("payments"), s.ph(1)), tenantID+"::"+id)
	var raw string
	if err := row.Scan(&raw); err != nil {
		if err == stdsql.ErrNoRows {
			return nil, store.ErrNotFound
		}
		return nil, err
	}
	var p store.PaymentIntent
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return nil, fmt.Errorf("corrupt stored record: %w", err)
	}
	return &p, nil
}

func (s *Store) GetPaymentByIdempotencyKey(ctx context.Context, tenantID, key string) (*store.PaymentIntent, error) {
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
	return &p, nil
}

func (s *Store) GetPaymentByCheckoutRequestID(ctx context.Context, cid string) (*store.PaymentIntent, error) {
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
	rows, err := s.loadPayloads(ctx, "payments", f.TenantID)
	if err != nil {
		return nil, err
	}
	var out []*store.PaymentIntent
	for _, b := range rows {
		var p store.PaymentIntent
		if json.Unmarshal(b, &p) != nil {
			continue
		}
		if f.Status != "" && p.Status != f.Status {
			continue
		}
		if f.Rail != "" && p.Rail != f.Rail {
			continue
		}
		out = append(out, &p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out, nil
}

func (s *Store) SaveInvoice(ctx context.Context, inv *store.Invoice) error {
	if inv == nil {
		return fmt.Errorf("invoice is nil")
	}
	if strings.TrimSpace(inv.TenantID) == "" || strings.TrimSpace(inv.ID) == "" ||
		!utf8.ValidString(inv.TenantID) || !utf8.ValidString(inv.ID) {
		return fmt.Errorf("invoice requires a valid non-empty id and tenant_id")
	}
	return s.upsert(ctx, "invoices", inv.TenantID+"::"+inv.ID, inv.TenantID, inv.InvoiceNumber, inv)
}

func (s *Store) GetInvoice(ctx context.Context, tenantID, id string) (*store.Invoice, error) {
	row := s.db.QueryRowContext(ctx, fmt.Sprintf(`SELECT payload FROM %s WHERE id=%s`, s.table("invoices"), s.ph(1)), tenantID+"::"+id)
	var raw string
	if err := row.Scan(&raw); err != nil {
		if err == stdsql.ErrNoRows {
			return nil, store.ErrNotFound
		}
		return nil, err
	}
	var inv store.Invoice
	if err := json.Unmarshal([]byte(raw), &inv); err != nil {
		return nil, fmt.Errorf("corrupt stored record: %w", err)
	}
	return &inv, nil
}

func (s *Store) ListInvoices(ctx context.Context, f store.Filter) ([]*store.Invoice, error) {
	rows, err := s.loadPayloads(ctx, "invoices", f.TenantID)
	if err != nil {
		return nil, err
	}
	var out []*store.Invoice
	for _, b := range rows {
		var inv store.Invoice
		if json.Unmarshal(b, &inv) == nil {
			out = append(out, &inv)
		}
	}
	return out, nil
}

func (s *Store) SavePayout(ctx context.Context, p *store.Payout) error {
	if p == nil {
		return fmt.Errorf("payout is nil")
	}
	if strings.TrimSpace(p.TenantID) == "" || strings.TrimSpace(p.ID) == "" ||
		!utf8.ValidString(p.TenantID) || !utf8.ValidString(p.ID) {
		return fmt.Errorf("payout requires a valid non-empty id and tenant_id")
	}
	return s.upsert(ctx, "payouts", p.TenantID+"::"+p.ID, p.TenantID, p.IdempotencyKey, p)
}

func (s *Store) GetPayout(ctx context.Context, tenantID, id string) (*store.Payout, error) {
	row := s.db.QueryRowContext(ctx, fmt.Sprintf(`SELECT payload FROM %s WHERE id=%s`, s.table("payouts"), s.ph(1)), tenantID+"::"+id)
	var raw string
	if err := row.Scan(&raw); err != nil {
		if err == stdsql.ErrNoRows {
			return nil, store.ErrNotFound
		}
		return nil, err
	}
	var p store.Payout
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return nil, fmt.Errorf("corrupt stored record: %w", err)
	}
	return &p, nil
}

func (s *Store) GetPayoutByIdempotencyKey(ctx context.Context, tenantID, key string) (*store.Payout, error) {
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
	return &p, nil
}

func (s *Store) ListPayouts(ctx context.Context, f store.Filter) ([]*store.Payout, error) {
	rows, err := s.loadPayloads(ctx, "payouts", f.TenantID)
	if err != nil {
		return nil, err
	}
	var out []*store.Payout
	for _, b := range rows {
		var p store.Payout
		if json.Unmarshal(b, &p) == nil {
			out = append(out, &p)
		}
	}
	return out, nil
}

func (s *Store) SaveJournal(ctx context.Context, j *store.JournalEntry) error {
	if j == nil {
		return fmt.Errorf("journal is nil")
	}
	if strings.TrimSpace(j.TenantID) == "" || strings.TrimSpace(j.ID) == "" ||
		!utf8.ValidString(j.TenantID) || !utf8.ValidString(j.ID) {
		return fmt.Errorf("journal requires a valid non-empty id and tenant_id")
	}
	// Include the reference type so a payment settlement and its refund can
	// both post journals for the same payment ID, while duplicate postings of
	// the same operation are rejected by the unique (tenant, ref_key) index.
	return s.upsert(ctx, "journal_entries", j.TenantID+"::"+j.ID, j.TenantID, j.ReferenceType+"::"+j.ReferenceID, j)
}

func (s *Store) ListJournals(ctx context.Context, f store.Filter) ([]*store.JournalEntry, error) {
	rows, err := s.loadPayloads(ctx, "journal_entries", f.TenantID)
	if err != nil {
		return nil, err
	}
	var out []*store.JournalEntry
	for _, b := range rows {
		var j store.JournalEntry
		if json.Unmarshal(b, &j) == nil && (f.RefID == "" || j.ReferenceID == f.RefID) {
			out = append(out, &j)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].PostedAt.Before(out[j].PostedAt) })
	return out, nil
}

func (s *Store) HasWebhookEvent(ctx context.Context, provider, eventKey string) (bool, error) {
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
	if w == nil {
		return fmt.Errorf("webhook record is nil")
	}
	if strings.TrimSpace(w.TenantID) == "" || strings.TrimSpace(w.ID) == "" ||
		!utf8.ValidString(w.TenantID) || !utf8.ValidString(w.ID) {
		return fmt.Errorf("webhook record requires a valid non-empty id and tenant_id")
	}
	return s.upsert(ctx, "webhooks", w.Provider+"::"+w.EventKey, w.TenantID, w.EventKey, w)
}

func (s *Store) SaveReconciliation(ctx context.Context, r *store.ReconciliationReport) error {
	if r == nil {
		return fmt.Errorf("reconciliation report is nil")
	}
	if strings.TrimSpace(r.TenantID) == "" || strings.TrimSpace(r.ID) == "" ||
		!utf8.ValidString(r.TenantID) || !utf8.ValidString(r.ID) {
		return fmt.Errorf("reconciliation report requires a valid non-empty id and tenant_id")
	}
	return s.upsert(ctx, "reconciliations", r.TenantID+"::"+r.ID, r.TenantID, r.Provider, r)
}

func (s *Store) ListReconciliations(ctx context.Context, f store.Filter) ([]*store.ReconciliationReport, error) {
	rows, err := s.loadPayloads(ctx, "reconciliations", f.TenantID)
	if err != nil {
		return nil, err
	}
	var out []*store.ReconciliationReport
	for _, b := range rows {
		var r store.ReconciliationReport
		if json.Unmarshal(b, &r) == nil {
			out = append(out, &r)
		}
	}
	return out, nil
}

func (s *Store) AppendAudit(ctx context.Context, entry *store.AuditEntry) error {
	if entry == nil {
		return fmt.Errorf("audit entry is nil")
	}
	if strings.TrimSpace(entry.TenantID) == "" || strings.TrimSpace(entry.ID) == "" ||
		!utf8.ValidString(entry.TenantID) || !utf8.ValidString(entry.ID) {
		return fmt.Errorf("audit entry requires a valid non-empty id and tenant_id")
	}
	raw, err := json.Marshal(entry)
	if err != nil {
		return err
	}
	ins := fmt.Sprintf(`INSERT INTO %s (id, tenant_id, seq, payload) VALUES (%s, %s, %s, %s)`,
		s.table("audit_log"), s.ph(1), s.ph(2), s.ph(3), s.ph(4))
	_, err = s.db.ExecContext(ctx, ins, entry.TenantID+"::"+entry.ID, entry.TenantID, entry.Sequence, string(raw))
	return err
}

func (s *Store) ListAudit(ctx context.Context, f store.Filter) ([]*store.AuditEntry, error) {
	tbl := s.table("audit_log")
	var rows *stdsql.Rows
	var err error
	if f.TenantID != "" {
		rows, err = s.db.QueryContext(ctx, fmt.Sprintf(`SELECT payload FROM %s WHERE tenant_id=%s ORDER BY seq ASC`, tbl, s.ph(1)), f.TenantID)
	} else {
		rows, err = s.db.QueryContext(ctx, fmt.Sprintf(`SELECT payload FROM %s ORDER BY seq ASC`, tbl))
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*store.AuditEntry
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		var a store.AuditEntry
		if json.Unmarshal([]byte(p), &a) == nil {
			out = append(out, &a)
		}
	}
	return out, rows.Err()
}

func (s *Store) LastAudit(ctx context.Context, tenantID string) (*store.AuditEntry, error) {
	tbl := s.table("audit_log")
	row := s.db.QueryRowContext(ctx, fmt.Sprintf(`SELECT payload FROM %s WHERE tenant_id=%s ORDER BY seq DESC LIMIT 1`, tbl, s.ph(1)), tenantID)
	var p string
	if err := row.Scan(&p); err != nil {
		if err == stdsql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	var a store.AuditEntry
	if err := json.Unmarshal([]byte(p), &a); err != nil {
		return nil, fmt.Errorf("corrupt stored record: %w", err)
	}
	return &a, nil
}

// AppendAuditAtomic serializes sequence allocation, hash linking and insertion
// inside a transaction. A unique (tenant_id, seq) index makes a concurrent
// writer from another process lose the race; we retry with the refreshed last
// entry instead of silently creating a forked chain.
func (s *Store) AppendAuditAtomic(ctx context.Context, entry *store.AuditEntry, assign func(*store.AuditEntry) error) error {
	if entry == nil {
		return fmt.Errorf("audit entry is nil")
	}
	if strings.TrimSpace(entry.TenantID) == "" || strings.TrimSpace(entry.ID) == "" ||
		!utf8.ValidString(entry.TenantID) || !utf8.ValidString(entry.ID) {
		return fmt.Errorf("audit entry requires a valid non-empty id and tenant_id")
	}
	tbl := s.table("audit_log")
	lastQuery := fmt.Sprintf(`SELECT payload FROM %s WHERE tenant_id=%s ORDER BY seq DESC LIMIT 1`, tbl, s.ph(1))
	ins := fmt.Sprintf(`INSERT INTO %s (id, tenant_id, seq, payload) VALUES (%s, %s, %s, %s)`, tbl, s.ph(1), s.ph(2), s.ph(3), s.ph(4))

	const attempts = 50
	var lastErr error
	for attempt := 0; attempt < attempts; attempt++ {
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			if isBusyError(err) && backoff(ctx, attempt) {
				continue
			}
			return fmt.Errorf("begin audit transaction: %w", err)
		}
		seq, prev := int64(1), "GENESIS"
		var raw string
		err = tx.QueryRowContext(ctx, lastQuery, entry.TenantID).Scan(&raw)
		switch {
		case err == nil:
			var last store.AuditEntry
			if e := json.Unmarshal([]byte(raw), &last); e != nil {
				_ = tx.Rollback()
				return fmt.Errorf("corrupt stored audit record: %w", e)
			}
			seq, prev = last.Sequence+1, last.EntryHash
		case errors.Is(err, stdsql.ErrNoRows):
			// first entry for this tenant
		default:
			_ = tx.Rollback()
			if isBusyError(err) && backoff(ctx, attempt) {
				continue
			}
			return fmt.Errorf("read last audit entry: %w", err)
		}
		entry.Sequence, entry.PrevHash = seq, prev
		if assign != nil {
			if e := assign(entry); e != nil {
				_ = tx.Rollback()
				return e
			}
		}
		payload, e := json.Marshal(entry)
		if e != nil {
			_ = tx.Rollback()
			return e
		}
		_, lastErr = tx.ExecContext(ctx, ins, entry.TenantID+"::"+entry.ID, entry.TenantID, seq, string(payload))
		if isBusyError(lastErr) {
			_ = tx.Rollback()
			if !backoff(ctx, attempt) {
				return lastErr
			}
			continue
		}
		if lastErr == nil {
			if commitErr := tx.Commit(); commitErr != nil {
				if isBusyError(commitErr) && backoff(ctx, attempt) {
					continue
				}
				return fmt.Errorf("commit audit entry: %w", commitErr)
			}
			return nil
		}
		_ = tx.Rollback()
		// Another writer won the sequence; re-read and try again.
		if !isConstraintError(lastErr) {
			return fmt.Errorf("insert audit entry: %w", lastErr)
		}
	}
	return fmt.Errorf("audit sequence contention after %d attempts: %w", attempts, lastErr)
}

// isConstraintError recognizes duplicate-key / already-exists errors across dialects.
func isConstraintError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "unique") || strings.Contains(msg, "duplicate") || strings.Contains(msg, "constraint")
}

// execRetryBusy retries transient SQLITE_BUSY/lock contention from a second
// connection (a second process in all but name) before surfacing the error.
func (s *Store) execRetryBusy(ctx context.Context, stmt string, args ...any) (stdsql.Result, error) {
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
	return strings.Contains(msg, "database is locked") || strings.Contains(msg, "sqlite_busy") ||
		strings.Contains(msg, "deadlock") || strings.Contains(msg, "lock timeout")
}

// atomicUpsertStatement returns one statement for dialects with native upsert
// support. SQL Server and Oracle use MERGE so concurrent inserts of the same
// payment cannot both fail UPDATE and race into INSERT.
func (s *Store) atomicUpsertStatement(base string) (string, bool) {
	tbl := s.table(base)
	values := fmt.Sprintf(`(%s, %s, %s, %s)`, s.ph(1), s.ph(2), s.ph(3), s.ph(4))
	switch s.opts.Dialect {
	case DialectPostgres, DialectSQLite:
		return fmt.Sprintf(`INSERT INTO %s (id, tenant_id, ref_key, payload) VALUES %s ON CONFLICT (id) DO UPDATE SET tenant_id=EXCLUDED.tenant_id, ref_key=EXCLUDED.ref_key, payload=EXCLUDED.payload`, tbl, values), true
	case DialectMySQL:
		return fmt.Sprintf(`INSERT INTO %s (id, tenant_id, ref_key, payload) VALUES %s ON DUPLICATE KEY UPDATE tenant_id=VALUES(tenant_id), ref_key=VALUES(ref_key), payload=VALUES(payload)`, tbl, values), true
	case DialectSQLServer:
		return fmt.Sprintf(`MERGE INTO %s AS T USING (SELECT %s AS id, %s AS tenant_id, %s AS ref_key, %s AS payload) AS S ON T.id=S.id WHEN MATCHED THEN UPDATE SET tenant_id=S.tenant_id, ref_key=S.ref_key, payload=S.payload WHEN NOT MATCHED THEN INSERT (id, tenant_id, ref_key, payload) VALUES (S.id, S.tenant_id, S.ref_key, S.payload);`,
			tbl, s.ph(1), s.ph(2), s.ph(3), s.ph(4)), true
	case DialectOracle:
		return fmt.Sprintf(`MERGE INTO %s T USING (SELECT %s AS id, %s AS tenant_id, %s AS ref_key, %s AS payload FROM dual) S ON (T.id=S.id) WHEN MATCHED THEN UPDATE SET T.tenant_id=S.tenant_id, T.ref_key=S.ref_key, T.payload=S.payload WHEN NOT MATCHED THEN INSERT (id, tenant_id, ref_key, payload) VALUES (S.id, S.tenant_id, S.ref_key, S.payload)`,
			tbl, s.ph(1), s.ph(2), s.ph(3), s.ph(4)), true
	default:
		return "", false
	}
}
