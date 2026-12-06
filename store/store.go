package store

import (
	"context"
	"errors"
	"fmt"
	"reflect"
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

// isNilStore reports whether a Store interface value is nil or a typed nil.
func isNilStore(st Store) bool {
	if st == nil {
		return true
	}
	rv := reflect.ValueOf(st)
	switch rv.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan:
		return rv.IsNil()
	default:
		return false
	}
}

// primary resolves the effective primary store without mutating the
// receiver: a caller that configured only the audit store still deserves a
// working primary (delegating to the audit store), and concurrent readers
// must never race a lazy write-back of that fallback.
func (s *SplitStore) primary() (Store, error) {
	if s == nil {
		return nil, fmt.Errorf("split store is nil")
	}
	if !isNilStore(s.Primary) {
		return s.Primary, nil
	}
	if !isNilStore(s.Audit) {
		return s.Audit, nil
	}
	return nil, fmt.Errorf("split store has no primary or audit store configured")
}

func (s *SplitStore) auditStore() Store {
	if s != nil && !isNilStore(s.Audit) {
		return s.Audit
	}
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

// Compile-time capability assertions: a SplitStore over a SQL primary must
// expose the same optional capabilities as the primary itself.
var (
	_ OperationReserver      = (*SplitStore)(nil)
	_ AtomicTransactor       = (*SplitStore)(nil)
	_ JournalReferenceReader = (*SplitStore)(nil)
	_ ProviderOperationStore = (*SplitStore)(nil)
	_ AtomicAuditAppender    = (*SplitStore)(nil)
)

func (s *SplitStore) Migrate(ctx context.Context) error {
	primary, err := s.primary()
	if err != nil {
		return err
	}
	if err := primary.Migrate(ctx); err != nil {
		return err
	}
	if audit := s.auditStore(); audit != nil && audit != primary {
		return audit.Migrate(ctx)
	}
	return nil
}

func (s *SplitStore) Close() error {
	primary, err := s.primary()
	if err != nil {
		return err
	}
	err = primary.Close()
	if audit := s.auditStore(); audit != nil && audit != primary {
		if e2 := audit.Close(); e2 != nil && err == nil {
			err = e2
		}
	}
	return err
}

func (s *SplitStore) DriverInfo() string {
	primary, err := s.primary()
	if err != nil {
		return "split(unconfigured)"
	}
	if audit := s.auditStore(); audit == nil || audit == primary {
		return primary.DriverInfo()
	} else {
		return "split(" + primary.DriverInfo() + "+audit:" + audit.DriverInfo() + ")"
	}
}

func (s *SplitStore) SavePayment(ctx context.Context, p *PaymentIntent) error {
	primary, err := s.primary()
	if err != nil {
		return err
	}
	return primary.SavePayment(ctx, p)
}
func (s *SplitStore) GetPayment(ctx context.Context, tenantID, id string) (*PaymentIntent, error) {
	primary, err := s.primary()
	if err != nil {
		return nil, err
	}
	return primary.GetPayment(ctx, tenantID, id)
}
func (s *SplitStore) GetPaymentByIdempotencyKey(ctx context.Context, tenantID, key string) (*PaymentIntent, error) {
	primary, err := s.primary()
	if err != nil {
		return nil, err
	}
	return primary.GetPaymentByIdempotencyKey(ctx, tenantID, key)
}
func (s *SplitStore) GetPaymentByCheckoutRequestID(ctx context.Context, cid string) (*PaymentIntent, error) {
	primary, err := s.primary()
	if err != nil {
		return nil, err
	}
	return primary.GetPaymentByCheckoutRequestID(ctx, cid)
}
func (s *SplitStore) GetPaymentByOrderRef(ctx context.Context, tenantID, orderRef string) (*PaymentIntent, error) {
	primary, err := s.primary()
	if err != nil {
		return nil, err
	}
	return primary.GetPaymentByOrderRef(ctx, tenantID, orderRef)
}
func (s *SplitStore) ListPayments(ctx context.Context, f Filter) ([]*PaymentIntent, error) {
	primary, err := s.primary()
	if err != nil {
		return nil, err
	}
	return primary.ListPayments(ctx, f)
}
func (s *SplitStore) SaveInvoice(ctx context.Context, inv *Invoice) error {
	primary, err := s.primary()
	if err != nil {
		return err
	}
	return primary.SaveInvoice(ctx, inv)
}
func (s *SplitStore) GetInvoice(ctx context.Context, tenantID, id string) (*Invoice, error) {
	primary, err := s.primary()
	if err != nil {
		return nil, err
	}
	return primary.GetInvoice(ctx, tenantID, id)
}
func (s *SplitStore) ListInvoices(ctx context.Context, f Filter) ([]*Invoice, error) {
	primary, err := s.primary()
	if err != nil {
		return nil, err
	}
	return primary.ListInvoices(ctx, f)
}
func (s *SplitStore) SavePayout(ctx context.Context, p *Payout) error {
	primary, err := s.primary()
	if err != nil {
		return err
	}
	return primary.SavePayout(ctx, p)
}
func (s *SplitStore) GetPayout(ctx context.Context, tenantID, id string) (*Payout, error) {
	primary, err := s.primary()
	if err != nil {
		return nil, err
	}
	return primary.GetPayout(ctx, tenantID, id)
}
func (s *SplitStore) GetPayoutByIdempotencyKey(ctx context.Context, tenantID, key string) (*Payout, error) {
	primary, err := s.primary()
	if err != nil {
		return nil, err
	}
	return primary.GetPayoutByIdempotencyKey(ctx, tenantID, key)
}
func (s *SplitStore) ListPayouts(ctx context.Context, f Filter) ([]*Payout, error) {
	primary, err := s.primary()
	if err != nil {
		return nil, err
	}
	return primary.ListPayouts(ctx, f)
}
func (s *SplitStore) SaveJournal(ctx context.Context, j *JournalEntry) error {
	primary, err := s.primary()
	if err != nil {
		return err
	}
	return primary.SaveJournal(ctx, j)
}
func (s *SplitStore) ListJournals(ctx context.Context, f Filter) ([]*JournalEntry, error) {
	primary, err := s.primary()
	if err != nil {
		return nil, err
	}
	return primary.ListJournals(ctx, f)
}
func (s *SplitStore) GetJournalByReference(ctx context.Context, tenantID, referenceType, referenceID string) (*JournalEntry, error) {
	primary, err := s.primary()
	if err != nil {
		return nil, err
	}
	reader, ok := primary.(JournalReferenceReader)
	if !ok {
		return nil, fmt.Errorf("primary store does not support journal reference lookups")
	}
	return reader.GetJournalByReference(ctx, tenantID, referenceType, referenceID)
}
func (s *SplitStore) HasWebhookEvent(ctx context.Context, provider, eventKey string) (bool, error) {
	primary, err := s.primary()
	if err != nil {
		return false, err
	}
	return primary.HasWebhookEvent(ctx, provider, eventKey)
}
func (s *SplitStore) SaveWebhookEvent(ctx context.Context, w *WebhookRecord) error {
	primary, err := s.primary()
	if err != nil {
		return err
	}
	return primary.SaveWebhookEvent(ctx, w)
}
func (s *SplitStore) SaveReconciliation(ctx context.Context, r *ReconciliationReport) error {
	primary, err := s.primary()
	if err != nil {
		return err
	}
	return primary.SaveReconciliation(ctx, r)
}
func (s *SplitStore) ListReconciliations(ctx context.Context, f Filter) ([]*ReconciliationReport, error) {
	primary, err := s.primary()
	if err != nil {
		return nil, err
	}
	return primary.ListReconciliations(ctx, f)
}
func (s *SplitStore) AppendAudit(ctx context.Context, entry *AuditEntry) error {
	if audit := s.auditStore(); audit != nil {
		return audit.AppendAudit(ctx, entry)
	}
	primary, err := s.primary()
	if err != nil {
		return err
	}
	return primary.AppendAudit(ctx, entry)
}
func (s *SplitStore) AppendAuditAtomic(ctx context.Context, entry *AuditEntry, assign func(*AuditEntry) error) error {
	primary, err := s.primary()
	if err != nil {
		return err
	}
	if audit := s.auditStore(); audit != nil && audit != primary {
		if atomic, ok := audit.(AtomicAuditAppender); ok {
			return atomic.AppendAuditAtomic(ctx, entry, assign)
		}
	}
	if atomic, ok := primary.(AtomicAuditAppender); ok {
		return atomic.AppendAuditAtomic(ctx, entry, assign)
	}
	return fmt.Errorf("underlying store does not support atomic audit appends")
}

func (s *SplitStore) ListAudit(ctx context.Context, f Filter) ([]*AuditEntry, error) {
	if audit := s.auditStore(); audit != nil {
		return audit.ListAudit(ctx, f)
	}
	primary, err := s.primary()
	if err != nil {
		return nil, err
	}
	return primary.ListAudit(ctx, f)
}
func (s *SplitStore) LastAudit(ctx context.Context, tenantID string) (*AuditEntry, error) {
	if audit := s.auditStore(); audit != nil {
		return audit.LastAudit(ctx, tenantID)
	}
	primary, err := s.primary()
	if err != nil {
		return nil, err
	}
	return primary.LastAudit(ctx, tenantID)
}

// ReservePayment delegates to the primary's OperationReserver capability.
func (s *SplitStore) ReservePayment(ctx context.Context, p *PaymentIntent) error {
	primary, err := s.primary()
	if err != nil {
		return err
	}
	reserver, ok := primary.(OperationReserver)
	if !ok {
		return fmt.Errorf("primary store does not support payment reservations")
	}
	return reserver.ReservePayment(ctx, p)
}

// ReservePayout delegates to the primary's OperationReserver capability.
func (s *SplitStore) ReservePayout(ctx context.Context, p *Payout) error {
	primary, err := s.primary()
	if err != nil {
		return err
	}
	reserver, ok := primary.(OperationReserver)
	if !ok {
		return fmt.Errorf("primary store does not support payout reservations")
	}
	return reserver.ReservePayout(ctx, p)
}

// Transact delegates to the primary's AtomicTransactor capability.
func (s *SplitStore) Transact(ctx context.Context, run func(context.Context) error) error {
	primary, err := s.primary()
	if err != nil {
		return err
	}
	transactor, ok := primary.(AtomicTransactor)
	if !ok {
		return fmt.Errorf("primary store does not support transactions")
	}
	return transactor.Transact(ctx, run)
}

func (s *SplitStore) providerOperations() (ProviderOperationStore, error) {
	primary, err := s.primary()
	if err != nil {
		return nil, err
	}
	ops, ok := primary.(ProviderOperationStore)
	if !ok {
		return nil, fmt.Errorf("primary store does not support provider operations")
	}
	return ops, nil
}

// ReserveProviderOperation delegates to the primary's ProviderOperationStore.
func (s *SplitStore) ReserveProviderOperation(ctx context.Context, op *ProviderOperation) error {
	ops, err := s.providerOperations()
	if err != nil {
		return err
	}
	return ops.ReserveProviderOperation(ctx, op)
}

// SaveProviderOperation delegates to the primary's ProviderOperationStore.
func (s *SplitStore) SaveProviderOperation(ctx context.Context, op *ProviderOperation) error {
	ops, err := s.providerOperations()
	if err != nil {
		return err
	}
	return ops.SaveProviderOperation(ctx, op)
}

// GetProviderOperation delegates to the primary's ProviderOperationStore.
func (s *SplitStore) GetProviderOperation(ctx context.Context, tenantID, id string) (*ProviderOperation, error) {
	ops, err := s.providerOperations()
	if err != nil {
		return nil, err
	}
	return ops.GetProviderOperation(ctx, tenantID, id)
}

// GetProviderOperationByReference delegates to the primary's ProviderOperationStore.
func (s *SplitStore) GetProviderOperationByReference(ctx context.Context, tenantID, kind, reference string) (*ProviderOperation, error) {
	ops, err := s.providerOperations()
	if err != nil {
		return nil, err
	}
	return ops.GetProviderOperationByReference(ctx, tenantID, kind, reference)
}
