package store

import (
	"context"
	"errors"
)

var ErrNotFound = errors.New("record not found")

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
	if err := s.Primary.Migrate(ctx); err != nil {
		return err
	}
	if s.Audit != nil && s.Audit != s.Primary {
		return s.Audit.Migrate(ctx)
	}
	return nil
}

func (s *SplitStore) Close() error {
	err := s.Primary.Close()
	if s.Audit != nil && s.Audit != s.Primary {
		if e2 := s.Audit.Close(); e2 != nil && err == nil {
			err = e2
		}
	}
	return err
}

func (s *SplitStore) DriverInfo() string {
	if s.Audit == nil || s.Audit == s.Primary {
		return s.Primary.DriverInfo()
	}
	return "split(" + s.Primary.DriverInfo() + "+audit:" + s.Audit.DriverInfo() + ")"
}

func (s *SplitStore) SavePayment(ctx context.Context, p *PaymentIntent) error {
	return s.Primary.SavePayment(ctx, p)
}
func (s *SplitStore) GetPayment(ctx context.Context, tenantID, id string) (*PaymentIntent, error) {
	return s.Primary.GetPayment(ctx, tenantID, id)
}
func (s *SplitStore) GetPaymentByIdempotencyKey(ctx context.Context, tenantID, key string) (*PaymentIntent, error) {
	return s.Primary.GetPaymentByIdempotencyKey(ctx, tenantID, key)
}
func (s *SplitStore) GetPaymentByCheckoutRequestID(ctx context.Context, cid string) (*PaymentIntent, error) {
	return s.Primary.GetPaymentByCheckoutRequestID(ctx, cid)
}
func (s *SplitStore) GetPaymentByOrderRef(ctx context.Context, tenantID, orderRef string) (*PaymentIntent, error) {
	return s.Primary.GetPaymentByOrderRef(ctx, tenantID, orderRef)
}
func (s *SplitStore) ListPayments(ctx context.Context, f Filter) ([]*PaymentIntent, error) {
	return s.Primary.ListPayments(ctx, f)
}
func (s *SplitStore) SaveInvoice(ctx context.Context, inv *Invoice) error {
	return s.Primary.SaveInvoice(ctx, inv)
}
func (s *SplitStore) GetInvoice(ctx context.Context, tenantID, id string) (*Invoice, error) {
	return s.Primary.GetInvoice(ctx, tenantID, id)
}
func (s *SplitStore) ListInvoices(ctx context.Context, f Filter) ([]*Invoice, error) {
	return s.Primary.ListInvoices(ctx, f)
}
func (s *SplitStore) SavePayout(ctx context.Context, p *Payout) error {
	return s.Primary.SavePayout(ctx, p)
}
func (s *SplitStore) GetPayout(ctx context.Context, tenantID, id string) (*Payout, error) {
	return s.Primary.GetPayout(ctx, tenantID, id)
}
func (s *SplitStore) GetPayoutByIdempotencyKey(ctx context.Context, tenantID, key string) (*Payout, error) {
	return s.Primary.GetPayoutByIdempotencyKey(ctx, tenantID, key)
}
func (s *SplitStore) ListPayouts(ctx context.Context, f Filter) ([]*Payout, error) {
	return s.Primary.ListPayouts(ctx, f)
}
func (s *SplitStore) SaveJournal(ctx context.Context, j *JournalEntry) error {
	return s.Primary.SaveJournal(ctx, j)
}
func (s *SplitStore) ListJournals(ctx context.Context, f Filter) ([]*JournalEntry, error) {
	return s.Primary.ListJournals(ctx, f)
}
func (s *SplitStore) HasWebhookEvent(ctx context.Context, provider, eventKey string) (bool, error) {
	return s.Primary.HasWebhookEvent(ctx, provider, eventKey)
}
func (s *SplitStore) SaveWebhookEvent(ctx context.Context, w *WebhookRecord) error {
	return s.Primary.SaveWebhookEvent(ctx, w)
}
func (s *SplitStore) SaveReconciliation(ctx context.Context, r *ReconciliationReport) error {
	return s.Primary.SaveReconciliation(ctx, r)
}
func (s *SplitStore) ListReconciliations(ctx context.Context, f Filter) ([]*ReconciliationReport, error) {
	return s.Primary.ListReconciliations(ctx, f)
}
func (s *SplitStore) AppendAudit(ctx context.Context, entry *AuditEntry) error {
	if s.Audit != nil {
		return s.Audit.AppendAudit(ctx, entry)
	}
	return s.Primary.AppendAudit(ctx, entry)
}
func (s *SplitStore) ListAudit(ctx context.Context, f Filter) ([]*AuditEntry, error) {
	if s.Audit != nil {
		return s.Audit.ListAudit(ctx, f)
	}
	return s.Primary.ListAudit(ctx, f)
}
func (s *SplitStore) LastAudit(ctx context.Context, tenantID string) (*AuditEntry, error) {
	if s.Audit != nil {
		return s.Audit.LastAudit(ctx, tenantID)
	}
	return s.Primary.LastAudit(ctx, tenantID)
}
