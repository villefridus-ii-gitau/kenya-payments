package store

import (
	"context"
	"errors"
	"fmt"
)

var (
	ErrNotFound      = errors.New("record not found")
	ErrAlreadyExists = errors.New("record already exists")
)

// AtomicAuditAppender is implemented by stores that can allocate a tenant's
// next audit sequence, link its hash and persist the entry in one critical
// section (a SQL transaction or a store mutex). Without it, two logger
// instances or processes can read the same last sequence and silently fork the
// hash chain.
type AtomicAuditAppender interface {
	AppendAuditAtomic(ctx context.Context, entry *AuditEntry, assign func(*AuditEntry) error) error
}

// OperationReserver inserts a payment or payout before dispatch. Implementations
// must reject duplicate IDs and idempotency keys with ErrAlreadyExists.
type OperationReserver interface {
	ReservePayment(context.Context, *PaymentIntent) error
	ReservePayout(context.Context, *Payout) error
}

// AtomicTransactor runs storage-only changes as one transaction. The callback
// can be retried and must pass its context to all store calls.
type AtomicTransactor interface {
	Transact(context.Context, func(context.Context) error) error
}

// JournalReferenceReader looks up one journal by its unique business reference.
type JournalReferenceReader interface {
	GetJournalByReference(ctx context.Context, tenantID, referenceType, referenceID string) (*JournalEntry, error)
}

// ensurePrimary rejects a SplitStore with no usable backing store, so a
// misconfiguration yields an error instead of a nil-pointer panic.
func (s *SplitStore) ensurePrimary() error {
	if s == nil {
		return fmt.Errorf("split store is nil")
	}
	if s.Primary != nil {
		return nil
	}
	if s.Audit == nil {
		return fmt.Errorf("split store has no primary or audit store configured")
	}
	// A caller that configured only the audit store still deserves a working
	// primary; delegating to it is better than panicking on every call.
	s.Primary = s.Audit
	return nil
}

type Store interface {
	Migrate(ctx context.Context) error
	Close() error
	DriverInfo() string

	SavePayment(ctx context.Context, p *PaymentIntent) error
	GetPayment(ctx context.Context, tenantID, id string) (*PaymentIntent, error)
	GetPaymentByIdempotencyKey(ctx context.Context, tenantID, key string) (*PaymentIntent, error)
	GetPaymentByCheckoutRequestID(ctx context.Context, checkoutID string) (*PaymentIntent, error)
	GetPaymentByOrderRef(ctx context.Context, tenantID, orderRef string) (*PaymentIntent, error)
	ListPayments(ctx context.Context, f Filter) ([]*PaymentIntent, error)

	SaveInvoice(ctx context.Context, inv *Invoice) error
	GetInvoice(ctx context.Context, tenantID, id string) (*Invoice, error)
	ListInvoices(ctx context.Context, f Filter) ([]*Invoice, error)

	SavePayout(ctx context.Context, p *Payout) error
	GetPayout(ctx context.Context, tenantID, id string) (*Payout, error)
	GetPayoutByIdempotencyKey(ctx context.Context, tenantID, key string) (*Payout, error)
	ListPayouts(ctx context.Context, f Filter) ([]*Payout, error)

	SaveJournal(ctx context.Context, j *JournalEntry) error
	ListJournals(ctx context.Context, f Filter) ([]*JournalEntry, error)

	HasWebhookEvent(ctx context.Context, provider, eventKey string) (bool, error)
	SaveWebhookEvent(ctx context.Context, w *WebhookRecord) error

	SaveReconciliation(ctx context.Context, r *ReconciliationReport) error
	ListReconciliations(ctx context.Context, f Filter) ([]*ReconciliationReport, error)

	AppendAudit(ctx context.Context, entry *AuditEntry) error
	ListAudit(ctx context.Context, f Filter) ([]*AuditEntry, error)
	LastAudit(ctx context.Context, tenantID string) (*AuditEntry, error)
}

// SplitStore isolates immutable financial AuditEntry records into a separate database.
type SplitStore struct {
	Primary Store
	Audit   Store
}

func (s *SplitStore) Migrate(ctx context.Context) error {
	if err := s.ensurePrimary(); err != nil {
		return err
	}
	if err := s.Primary.Migrate(ctx); err != nil {
		return err
	}
	if s.Audit != nil && s.Audit != s.Primary {
		return s.Audit.Migrate(ctx)
	}
	return nil
}

func (s *SplitStore) Close() error {
	if err := s.ensurePrimary(); err != nil {
		return err
	}
	err := s.Primary.Close()
	if s.Audit != nil && s.Audit != s.Primary {
		if e2 := s.Audit.Close(); e2 != nil && err == nil {
			err = e2
		}
	}
	return err
}

func (s *SplitStore) DriverInfo() string {
	if err := s.ensurePrimary(); err != nil {
		return "split(unconfigured)"
	}
	if s.Audit == nil || s.Audit == s.Primary {
		return s.Primary.DriverInfo()
	}
	return "split(" + s.Primary.DriverInfo() + "+audit:" + s.Audit.DriverInfo() + ")"
}

func (s *SplitStore) SavePayment(ctx context.Context, p *PaymentIntent) error {
	if err := s.ensurePrimary(); err != nil {
		return err
	}
	return s.Primary.SavePayment(ctx, p)
}
func (s *SplitStore) GetPayment(ctx context.Context, tenantID, id string) (*PaymentIntent, error) {
	if err := s.ensurePrimary(); err != nil {
		return nil, err
	}
	return s.Primary.GetPayment(ctx, tenantID, id)
}
func (s *SplitStore) GetPaymentByIdempotencyKey(ctx context.Context, tenantID, key string) (*PaymentIntent, error) {
	if err := s.ensurePrimary(); err != nil {
		return nil, err
	}
	return s.Primary.GetPaymentByIdempotencyKey(ctx, tenantID, key)
}
func (s *SplitStore) GetPaymentByCheckoutRequestID(ctx context.Context, cid string) (*PaymentIntent, error) {
	if err := s.ensurePrimary(); err != nil {
		return nil, err
	}
	return s.Primary.GetPaymentByCheckoutRequestID(ctx, cid)
}
func (s *SplitStore) GetPaymentByOrderRef(ctx context.Context, tenantID, orderRef string) (*PaymentIntent, error) {
	if err := s.ensurePrimary(); err != nil {
		return nil, err
	}
	return s.Primary.GetPaymentByOrderRef(ctx, tenantID, orderRef)
}
func (s *SplitStore) ListPayments(ctx context.Context, f Filter) ([]*PaymentIntent, error) {
	if err := s.ensurePrimary(); err != nil {
		return nil, err
	}
	return s.Primary.ListPayments(ctx, f)
}
func (s *SplitStore) SaveInvoice(ctx context.Context, inv *Invoice) error {
	if err := s.ensurePrimary(); err != nil {
		return err
	}
	return s.Primary.SaveInvoice(ctx, inv)
}
func (s *SplitStore) GetInvoice(ctx context.Context, tenantID, id string) (*Invoice, error) {
	if err := s.ensurePrimary(); err != nil {
		return nil, err
	}
	return s.Primary.GetInvoice(ctx, tenantID, id)
}
func (s *SplitStore) ListInvoices(ctx context.Context, f Filter) ([]*Invoice, error) {
	if err := s.ensurePrimary(); err != nil {
		return nil, err
	}
	return s.Primary.ListInvoices(ctx, f)
}
func (s *SplitStore) SavePayout(ctx context.Context, p *Payout) error {
	if err := s.ensurePrimary(); err != nil {
		return err
	}
	return s.Primary.SavePayout(ctx, p)
}
func (s *SplitStore) GetPayout(ctx context.Context, tenantID, id string) (*Payout, error) {
	if err := s.ensurePrimary(); err != nil {
		return nil, err
	}
	return s.Primary.GetPayout(ctx, tenantID, id)
}
func (s *SplitStore) GetPayoutByIdempotencyKey(ctx context.Context, tenantID, key string) (*Payout, error) {
	if err := s.ensurePrimary(); err != nil {
		return nil, err
	}
	return s.Primary.GetPayoutByIdempotencyKey(ctx, tenantID, key)
}
func (s *SplitStore) ListPayouts(ctx context.Context, f Filter) ([]*Payout, error) {
	if err := s.ensurePrimary(); err != nil {
		return nil, err
	}
	return s.Primary.ListPayouts(ctx, f)
}
func (s *SplitStore) SaveJournal(ctx context.Context, j *JournalEntry) error {
	if err := s.ensurePrimary(); err != nil {
		return err
	}
	return s.Primary.SaveJournal(ctx, j)
}
func (s *SplitStore) ListJournals(ctx context.Context, f Filter) ([]*JournalEntry, error) {
	if err := s.ensurePrimary(); err != nil {
		return nil, err
	}
	return s.Primary.ListJournals(ctx, f)
}
func (s *SplitStore) HasWebhookEvent(ctx context.Context, provider, eventKey string) (bool, error) {
	if err := s.ensurePrimary(); err != nil {
		return false, err
	}
	return s.Primary.HasWebhookEvent(ctx, provider, eventKey)
}
func (s *SplitStore) SaveWebhookEvent(ctx context.Context, w *WebhookRecord) error {
	if err := s.ensurePrimary(); err != nil {
		return err
	}
	return s.Primary.SaveWebhookEvent(ctx, w)
}
func (s *SplitStore) SaveReconciliation(ctx context.Context, r *ReconciliationReport) error {
	if err := s.ensurePrimary(); err != nil {
		return err
	}
	return s.Primary.SaveReconciliation(ctx, r)
}
func (s *SplitStore) ListReconciliations(ctx context.Context, f Filter) ([]*ReconciliationReport, error) {
	if err := s.ensurePrimary(); err != nil {
		return nil, err
	}
	return s.Primary.ListReconciliations(ctx, f)
}
func (s *SplitStore) AppendAudit(ctx context.Context, entry *AuditEntry) error {
	if err := s.ensurePrimary(); err != nil {
		return err
	}
	if s.Audit != nil {
		return s.Audit.AppendAudit(ctx, entry)
	}
	return s.Primary.AppendAudit(ctx, entry)
}
func (s *SplitStore) AppendAuditAtomic(ctx context.Context, entry *AuditEntry, assign func(*AuditEntry) error) error {
	if err := s.ensurePrimary(); err != nil {
		return err
	}
	if s.Audit != nil {
		if atomic, ok := s.Audit.(AtomicAuditAppender); ok {
			return atomic.AppendAuditAtomic(ctx, entry, assign)
		}
	}
	if atomic, ok := s.Primary.(AtomicAuditAppender); ok {
		return atomic.AppendAuditAtomic(ctx, entry, assign)
	}
	return fmt.Errorf("underlying store does not support atomic audit appends")
}

func (s *SplitStore) ListAudit(ctx context.Context, f Filter) ([]*AuditEntry, error) {
	if err := s.ensurePrimary(); err != nil {
		return nil, err
	}
	if s.Audit != nil {
		return s.Audit.ListAudit(ctx, f)
	}
	return s.Primary.ListAudit(ctx, f)
}
func (s *SplitStore) LastAudit(ctx context.Context, tenantID string) (*AuditEntry, error) {
	if err := s.ensurePrimary(); err != nil {
		return nil, err
	}
	if s.Audit != nil {
		return s.Audit.LastAudit(ctx, tenantID)
	}
	return s.Primary.LastAudit(ctx, tenantID)
}
