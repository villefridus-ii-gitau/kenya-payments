package nosql

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"sync"

	"github.com/kenya-payments/kenya-payments/store"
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

func New(col CollectionStore) *Store { return &Store{col: col} }
func NewMemoryStore() *Store         { return New(newMemCol()) }

func (s *Store) Migrate(context.Context) error { return nil }
func (s *Store) Close() error                  { return s.col.Close() }
func (s *Store) DriverInfo() string            { return "nosql:" + s.col.Name() }

func (s *Store) SavePayment(ctx context.Context, p *store.PaymentIntent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, _ := json.Marshal(p)
	key := p.TenantID + "::" + p.ID
	if err := s.col.Put(ctx, "payments", key, b); err != nil {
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
	s.mu.RLock()
	defer s.mu.RUnlock()
	b, err := s.col.Get(ctx, "payments", tenantID+"::"+id)
	if err != nil {
		return nil, err
	}
	var p store.PaymentIntent
	_ = json.Unmarshal(b, &p)
	return &p, nil
}

func (s *Store) GetPaymentByIdempotencyKey(ctx context.Context, tenantID, key string) (*store.PaymentIntent, error) {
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
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.col.List(ctx, "payments")
	if err != nil {
		return nil, err
	}
	var out []*store.PaymentIntent
	for _, b := range rows {
		var p store.PaymentIntent
		if json.Unmarshal(b, &p) != nil {
			continue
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
	return out, nil
}

func (s *Store) SaveInvoice(ctx context.Context, inv *store.Invoice) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, _ := json.Marshal(inv)
	return s.col.Put(ctx, "invoices", inv.TenantID+"::"+inv.ID, b)
}

func (s *Store) GetInvoice(ctx context.Context, tenantID, id string) (*store.Invoice, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	b, err := s.col.Get(ctx, "invoices", tenantID+"::"+id)
	if err != nil {
		return nil, err
	}
	var inv store.Invoice
	_ = json.Unmarshal(b, &inv)
	return &inv, nil
}

func (s *Store) ListInvoices(ctx context.Context, f store.Filter) ([]*store.Invoice, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.col.List(ctx, "invoices")
	if err != nil {
		return nil, err
	}
	var out []*store.Invoice
	for _, b := range rows {
		var inv store.Invoice
		if json.Unmarshal(b, &inv) == nil && (f.TenantID == "" || inv.TenantID == f.TenantID) {
			out = append(out, &inv)
		}
	}
	return out, nil
}

func (s *Store) SavePayout(ctx context.Context, p *store.Payout) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, _ := json.Marshal(p)
	return s.col.Put(ctx, "payouts", p.TenantID+"::"+p.ID, b)
}

func (s *Store) GetPayout(ctx context.Context, tenantID, id string) (*store.Payout, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	b, err := s.col.Get(ctx, "payouts", tenantID+"::"+id)
	if err != nil {
		return nil, err
	}
	var p store.Payout
	_ = json.Unmarshal(b, &p)
	return &p, nil
}

func (s *Store) GetPayoutByIdempotencyKey(ctx context.Context, tenantID, key string) (*store.Payout, error) {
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
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.col.List(ctx, "payouts")
	if err != nil {
		return nil, err
	}
	var out []*store.Payout
	for _, b := range rows {
		var p store.Payout
		if json.Unmarshal(b, &p) == nil && (f.TenantID == "" || p.TenantID == f.TenantID) {
			out = append(out, &p)
		}
	}
	return out, nil
}

func (s *Store) SaveJournal(ctx context.Context, j *store.JournalEntry) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, _ := json.Marshal(j)
	return s.col.Put(ctx, "journals", j.TenantID+"::"+j.ID, b)
}

func (s *Store) ListJournals(ctx context.Context, f store.Filter) ([]*store.JournalEntry, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.col.List(ctx, "journals")
	if err != nil {
		return nil, err
	}
	var out []*store.JournalEntry
	for _, b := range rows {
		var j store.JournalEntry
		if json.Unmarshal(b, &j) == nil && (f.TenantID == "" || j.TenantID == f.TenantID) {
			if f.RefID == "" || j.ReferenceID == f.RefID {
				out = append(out, &j)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].PostedAt.Before(out[j].PostedAt) })
	return out, nil
}

func (s *Store) HasWebhookEvent(ctx context.Context, provider, eventKey string) (bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if _, err := s.col.Get(ctx, "webhooks", provider+"::"+eventKey); err == nil {
		return true, nil
	}
	return false, nil
}

func (s *Store) SaveWebhookEvent(ctx context.Context, w *store.WebhookRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, _ := json.Marshal(w)
	return s.col.Put(ctx, "webhooks", w.Provider+"::"+w.EventKey, b)
}

func (s *Store) SaveReconciliation(ctx context.Context, r *store.ReconciliationReport) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, _ := json.Marshal(r)
	return s.col.Put(ctx, "reconciliations", r.TenantID+"::"+r.ID, b)
}

func (s *Store) ListReconciliations(ctx context.Context, f store.Filter) ([]*store.ReconciliationReport, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.col.List(ctx, "reconciliations")
	if err != nil {
		return nil, err
	}
	var out []*store.ReconciliationReport
	for _, b := range rows {
		var r store.ReconciliationReport
		if json.Unmarshal(b, &r) == nil && (f.TenantID == "" || r.TenantID == f.TenantID) {
			out = append(out, &r)
		}
	}
	return out, nil
}

func (s *Store) AppendAudit(ctx context.Context, entry *store.AuditEntry) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, _ := json.Marshal(entry)
	return s.col.Put(ctx, "audit", entry.TenantID+"::"+entry.ID, b)
}

func (s *Store) ListAudit(ctx context.Context, f store.Filter) ([]*store.AuditEntry, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.col.List(ctx, "audit")
	if err != nil {
		return nil, err
	}
	var out []*store.AuditEntry
	for _, b := range rows {
		var a store.AuditEntry
		if json.Unmarshal(b, &a) == nil && (f.TenantID == "" || a.TenantID == f.TenantID) {
			out = append(out, &a)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Sequence < out[j].Sequence })
	return out, nil
}

func (s *Store) LastAudit(ctx context.Context, tenantID string) (*store.AuditEntry, error) {
	list, err := s.ListAudit(ctx, store.Filter{TenantID: tenantID})
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, nil
	}
	return list[len(list)-1], nil
}

type memCol struct {
	mu   sync.RWMutex
	cols map[string]map[string][]byte
}

func newMemCol() *memCol { return &memCol{cols: map[string]map[string][]byte{}} }
func (m *memCol) Name() string { return "memory" }
func (m *memCol) Close() error { return nil }
func (m *memCol) Put(_ context.Context, col, id string, doc []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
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
