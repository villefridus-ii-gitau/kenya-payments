// Package nosql implements store.Store over a pluggable collection
// backend (the bundled in-memory adapter, or a host-provided document
// store), sharing the audit, ledger and payment persistence contracts
// with the SQL store.
package nosql

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/villefridus-ii-gitau/kenya-payments/store"
)

type CollectionStore interface {
	Put(ctx context.Context, collection, id string, doc []byte) error
	Get(ctx context.Context, collection, id string) ([]byte, error)
	List(ctx context.Context, collection string) ([][]byte, error)
	Close() error
	Name() string
}

type Store struct {
	col CollectionStore
	mu  sync.RWMutex

	// Secondary indexes make point lookups O(1) instead of scanning and
	// unmarshalling the whole payments collection. Scans remain as fallbacks.
	checkoutIndex sync.Map // checkoutRequestID -> "tenant::id"
	orderIndex    sync.Map // tenant+"\x00"+orderRef -> "tenant::id"
	idemIndex     sync.Map // tenant+"\x00"+idempotencyKey -> "tenant::id"
}

func indexKey(parts ...string) string {
	return strings.Join(parts, "\x00")
}

func New(col CollectionStore) *Store {
	if isNilCol(col) {
		// A nil custom collection is a configuration mistake; defaulting to
		// the in-memory adapter avoids a panic on the first operation.
		col = newMemCol()
	}
	return &Store{col: col}
}
func NewMemoryStore() *Store { return New(newMemCol()) }

var errStoreNotConfigured = errors.New("nosql store is not configured")

func isNilCol(col CollectionStore) bool {
	if col == nil {
		return true
	}
	rv := reflect.ValueOf(col)
	switch rv.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan:
		return rv.IsNil()
	default:
		return false
	}
}

// ready guards every exported method against nil/zero receivers and
// typed-nil collection stores, which otherwise panic on first use.
func (s *Store) ready() error {
	if s == nil || isNilCol(s.col) {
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
// control-character identifiers. Padded IDs are rejected (not trimmed)
// because a padded tenant/id silently forms a shadow record that trimmed
// lookups can never see, and control characters (notably NUL) corrupt the
// "::"-joined composite keys used for indexing.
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

// paginate slices a filtered, sorted result set. The returned slice is
// never nil when items is non-nil-by-construction (empty slices stay empty
// slices so JSON renders [] instead of null upstream).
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

func (s *Store) Migrate(ctx context.Context) error {
	if err := s.ready(); err != nil {
		return err
	}
	ctx = ctxOrBackground(ctx)
	if err := s.ready(); err != nil {
		return err
	}
	_ = ctxOrBackground(ctx)
	return nil
}

func (s *Store) Close() error {
	if err := s.ready(); err != nil {
		return err
	}
	return s.col.Close()
}

func (s *Store) DriverInfo() string {
	if s.ready() != nil {
		return "nosql:nil"
	}
	return "nosql:" + s.col.Name()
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
	s.mu.Lock()
	defer s.mu.Unlock()
	key := p.TenantID + "::" + p.ID
	if err := s.putTenant(ctx, "payments", p.TenantID, p.ID, p); err != nil {
		return err
	}
	if p.CheckoutRequestID != "" {
		s.checkoutIndex.Store(p.CheckoutRequestID, key)
	}
	if p.OrderReference != "" {
		s.orderIndex.Store(indexKey(p.TenantID, p.OrderReference), key)
	}
	if p.IdempotencyKey != "" {
		s.idemIndex.Store(indexKey(p.TenantID, p.IdempotencyKey), key)
	}
	return nil
}

func (s *Store) GetPayment(ctx context.Context, tenantID, id string) (*store.PaymentIntent, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	ctx = ctxOrBackground(ctx)
	s.mu.RLock()
	defer s.mu.RUnlock()
	b, err := s.col.Get(ctx, "payments", tenantID+"::"+id)
	if err != nil {
		return nil, err
	}
	var p store.PaymentIntent
	if err := json.Unmarshal(b, &p); err != nil {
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
	if strings.TrimSpace(tenantID) == "" {
		return nil, store.ErrNotFound
	}
	if key == "" {
		return nil, store.ErrNotFound
	}
	idxKey := indexKey(tenantID, key)
	if rowKey, ok := s.idemIndex.Load(idxKey); ok {
		if p, err := s.GetPayment(ctx, tenantID, strings.TrimPrefix(rowKey.(string), tenantID+"::")); err == nil && p.IdempotencyKey == key {
			return p, nil
		}
	}
	list, err := s.ListPayments(ctx, store.Filter{TenantID: tenantID})
	if err != nil {
		return nil, err
	}
	for _, p := range list {
		if p.IdempotencyKey == key {
			s.idemIndex.Store(idxKey, p.TenantID+"::"+p.ID)
			return p, nil
		}
	}
	return nil, store.ErrNotFound
}

func (s *Store) GetPaymentByCheckoutRequestID(ctx context.Context, cid string) (*store.PaymentIntent, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	ctx = ctxOrBackground(ctx)
	if cid == "" {
		return nil, store.ErrNotFound
	}
	if rowKey, ok := s.checkoutIndex.Load(cid); ok {
		parts := strings.SplitN(rowKey.(string), "::", 2)
		if len(parts) == 2 {
			if p, err := s.GetPayment(ctx, parts[0], parts[1]); err == nil && p.CheckoutRequestID == cid {
				return p, nil
			}
		}
	}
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
	if strings.TrimSpace(tenantID) == "" {
		return nil, store.ErrNotFound
	}
	if orderRef == "" {
		return nil, store.ErrNotFound
	}
	idxKey := indexKey(tenantID, orderRef)
	if rowKey, ok := s.orderIndex.Load(idxKey); ok {
		if p, err := s.GetPayment(ctx, tenantID, strings.TrimPrefix(rowKey.(string), tenantID+"::")); err == nil && p.TenantID == tenantID && p.OrderReference == orderRef {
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
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.col.List(ctx, "payments")
	if err != nil {
		return nil, err
	}
	out := make([]*store.PaymentIntent, 0)
	for _, b := range rows {
		var p store.PaymentIntent
		if err := json.Unmarshal(b, &p); err != nil {
			return nil, fmt.Errorf("corrupt stored record: %w", err)
		}
		if f.TenantID != "" && p.TenantID != f.TenantID {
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
	return paginate(out, f), nil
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
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.putTenant(ctx, "invoices", inv.TenantID, inv.ID, inv)
}

func (s *Store) GetInvoice(ctx context.Context, tenantID, id string) (*store.Invoice, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	ctx = ctxOrBackground(ctx)
	s.mu.RLock()
	defer s.mu.RUnlock()
	b, err := s.col.Get(ctx, "invoices", tenantID+"::"+id)
	if err != nil {
		return nil, err
	}
	var inv store.Invoice
	if err := json.Unmarshal(b, &inv); err != nil {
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
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.col.List(ctx, "invoices")
	if err != nil {
		return nil, err
	}
	out := make([]*store.Invoice, 0)
	for _, b := range rows {
		var inv store.Invoice
		if err := json.Unmarshal(b, &inv); err != nil {
			return nil, fmt.Errorf("corrupt stored record: %w", err)
		}
		if f.TenantID == "" || inv.TenantID == f.TenantID {
			out = append(out, &inv)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].IssuedAt.Equal(out[j].IssuedAt) {
			return out[i].IssuedAt.Before(out[j].IssuedAt)
		}
		return out[i].ID < out[j].ID
	})
	return paginate(out, f), nil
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
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.putTenant(ctx, "payouts", p.TenantID, p.ID, p)
}

func (s *Store) GetPayout(ctx context.Context, tenantID, id string) (*store.Payout, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	ctx = ctxOrBackground(ctx)
	s.mu.RLock()
	defer s.mu.RUnlock()
	b, err := s.col.Get(ctx, "payouts", tenantID+"::"+id)
	if err != nil {
		return nil, err
	}
	var p store.Payout
	if err := json.Unmarshal(b, &p); err != nil {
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
	if strings.TrimSpace(tenantID) == "" {
		return nil, store.ErrNotFound
	}
	if key == "" {
		return nil, store.ErrNotFound
	}
	list, err := s.ListPayouts(ctx, store.Filter{TenantID: tenantID})
	if err != nil {
		return nil, err
	}
	for _, p := range list {
		if p.IdempotencyKey == key {
			return p, nil
		}
	}
	return nil, store.ErrNotFound
}

func (s *Store) ListPayouts(ctx context.Context, f store.Filter) ([]*store.Payout, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	ctx = ctxOrBackground(ctx)
	if err := validatePage(f); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.col.List(ctx, "payouts")
	if err != nil {
		return nil, err
	}
	out := make([]*store.Payout, 0)
	for _, b := range rows {
		var p store.Payout
		if err := json.Unmarshal(b, &p); err != nil {
			return nil, fmt.Errorf("corrupt stored record: %w", err)
		}
		if f.TenantID == "" || p.TenantID == f.TenantID {
			out = append(out, &p)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return paginate(out, f), nil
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
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.putTenant(ctx, "journals", j.TenantID, j.ID, j)
}

func (s *Store) ListJournals(ctx context.Context, f store.Filter) ([]*store.JournalEntry, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	ctx = ctxOrBackground(ctx)
	if err := validatePage(f); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.col.List(ctx, "journals")
	if err != nil {
		return nil, err
	}
	out := make([]*store.JournalEntry, 0)
	for _, b := range rows {
		var j store.JournalEntry
		if err := json.Unmarshal(b, &j); err != nil {
			return nil, fmt.Errorf("corrupt stored record: %w", err)
		}
		if f.TenantID == "" || j.TenantID == f.TenantID {
			if f.RefID == "" || j.ReferenceID == f.RefID {
				out = append(out, &j)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].PostedAt.Before(out[j].PostedAt) })
	return paginate(out, f), nil
}

func (s *Store) HasWebhookEvent(ctx context.Context, provider, eventKey string) (bool, error) {
	if err := s.ready(); err != nil {
		return false, err
	}
	ctx = ctxOrBackground(ctx)
	s.mu.RLock()
	defer s.mu.RUnlock()
	doc, err := s.col.Get(ctx, "webhooks", provider+"::"+eventKey)
	if err == nil {
		// A custom CollectionStore may report a missing key as (nil, nil).
		// Treating that as "already delivered" would silently drop every
		// webhook, so require an actual stored document.
		return len(doc) > 0, nil
	}
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	return false, err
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
	s.mu.Lock()
	defer s.mu.Unlock()
	b, err := json.Marshal(w)
	if err != nil {
		return err
	}
	return s.col.Put(ctx, "webhooks", w.Provider+"::"+w.EventKey, b)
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
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.putTenant(ctx, "reconciliations", r.TenantID, r.ID, r)
}

func (s *Store) ListReconciliations(ctx context.Context, f store.Filter) ([]*store.ReconciliationReport, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	ctx = ctxOrBackground(ctx)
	if err := validatePage(f); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.col.List(ctx, "reconciliations")
	if err != nil {
		return nil, err
	}
	out := make([]*store.ReconciliationReport, 0)
	for _, b := range rows {
		var r store.ReconciliationReport
		if err := json.Unmarshal(b, &r); err != nil {
			return nil, fmt.Errorf("corrupt stored record: %w", err)
		}
		if f.TenantID == "" || r.TenantID == f.TenantID {
			out = append(out, &r)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].GeneratedAt.Equal(out[j].GeneratedAt) {
			return out[i].GeneratedAt.Before(out[j].GeneratedAt)
		}
		return out[i].ID < out[j].ID
	})
	return paginate(out, f), nil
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
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.putTenant(ctx, "audit", entry.TenantID, entry.ID, entry)
}

func (s *Store) ListAudit(ctx context.Context, f store.Filter) ([]*store.AuditEntry, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	ctx = ctxOrBackground(ctx)
	if err := validatePage(f); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.col.List(ctx, "audit")
	if err != nil {
		return nil, err
	}
	out := make([]*store.AuditEntry, 0)
	for _, b := range rows {
		var a store.AuditEntry
		decoder := json.NewDecoder(bytes.NewReader(b))
		decoder.UseNumber()
		if err := decoder.Decode(&a); err != nil {
			return nil, fmt.Errorf("corrupt stored audit record: %w", err)
		}
		if f.TenantID == "" || a.TenantID == f.TenantID {
			out = append(out, &a)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Sequence < out[j].Sequence })
	return paginate(out, f), nil
}

func (s *Store) LastAudit(ctx context.Context, tenantID string) (*store.AuditEntry, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	ctx = ctxOrBackground(ctx)
	list, err := s.ListAudit(ctx, store.Filter{TenantID: tenantID})
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, nil
	}
	return list[len(list)-1], nil
}

// putTenant checks ambiguous legacy composite keys while the store mutex is held.
func (s *Store) putTenant(ctx context.Context, collection, tenantID, id string, value any) error {
	key := tenantID + "::" + id
	if strings.Contains(tenantID, ":") || strings.Contains(id, ":") {
		raw, err := s.col.Get(ctx, collection, key)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		if len(raw) > 0 {
			var identity struct {
				TenantID string `json:"tenant_id"`
				ID       string `json:"id"`
			}
			if err := json.Unmarshal(raw, &identity); err != nil {
				return fmt.Errorf("corrupt stored record: %w", err)
			}
			if identity.TenantID != tenantID || identity.ID != id {
				return store.ErrAlreadyExists
			}
		}
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return s.col.Put(ctx, collection, key, raw)
}

type memCol struct {
	mu     sync.RWMutex
	cols   map[string]map[string][]byte
	closed bool
}

var errMemColClosed = errors.New("memory collection store is closed")

func newMemCol() *memCol       { return &memCol{cols: map[string]map[string][]byte{}} }
func (m *memCol) Name() string { return "memory" }
func (m *memCol) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = true
	return nil
}
func (m *memCol) Put(_ context.Context, col, id string, doc []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return errMemColClosed
	}
	if m.cols == nil {
		m.cols = map[string]map[string][]byte{}
	}
	if m.cols[col] == nil {
		m.cols[col] = map[string][]byte{}
	}
	cp := make([]byte, len(doc))
	copy(cp, doc)
	m.cols[col][id] = cp
	return nil
}
func (m *memCol) Get(_ context.Context, col, id string) ([]byte, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.closed {
		return nil, errMemColClosed
	}
	if m.cols[col] == nil {
		return nil, store.ErrNotFound
	}
	b, ok := m.cols[col][id]
	if !ok {
		return nil, store.ErrNotFound
	}
	cp := make([]byte, len(b))
	copy(cp, b)
	return cp, nil
}
func (m *memCol) List(_ context.Context, col string) ([][]byte, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.closed {
		return nil, errMemColClosed
	}
	if m.cols[col] == nil {
		return nil, nil
	}
	out := make([][]byte, 0, len(m.cols[col]))
	for _, b := range m.cols[col] {
		cp := make([]byte, len(b))
		copy(cp, b)
		out = append(out, cp)
	}
	return out, nil
}

// AppendAuditAtomic holds the store mutex for the whole read-modify-write so
// two Logger instances sharing the store cannot allocate the same sequence.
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
	if !validRecordIDs(entry.TenantID, entry.ID) {
		return fmt.Errorf("audit entry requires a valid non-empty id and tenant_id")
	}
	if s == nil || s.col == nil {
		return fmt.Errorf("store is not configured")
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	seq, prev := int64(1), "GENESIS"
	rows, err := s.col.List(ctx, "audit")
	if err != nil {
		return err
	}
	for _, b := range rows {
		var a store.AuditEntry
		if json.Unmarshal(b, &a) == nil && a.TenantID == entry.TenantID && a.Sequence >= seq {
			seq, prev = a.Sequence+1, a.EntryHash
		}
	}
	entry.Sequence, entry.PrevHash = seq, prev
	if assign != nil {
		if err := assign(entry); err != nil {
			return err
		}
	}
	return s.putTenant(ctx, "audit", entry.TenantID, entry.ID, entry)
}
