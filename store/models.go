// Package store defines database-agnostic financial domain models, persistence contracts,
// and SplitStore audit isolation for Kenya Payments.
package store

import "time"

type PaymentRail string

const (
	RailMpesaSTK    PaymentRail = "mpesa_stk"
	RailMpesaC2B    PaymentRail = "mpesa_c2b"
	RailAirtelMoney PaymentRail = "airtel_money"
	RailCard        PaymentRail = "card"
	RailBank        PaymentRail = "bank_pesalink"
)

type PaymentStatus string

const (
	StatusCreated   PaymentStatus = "created"
	StatusPending   PaymentStatus = "pending"
	StatusSucceeded PaymentStatus = "succeeded"
	StatusFailed    PaymentStatus = "failed"
	StatusRefunded  PaymentStatus = "refunded"
	StatusReversed  PaymentStatus = "reversed"
)

// PaymentIntent records an inbound customer payment across M-Pesa, Airtel, Card, or Bank.
type PaymentIntent struct {
	ID                 string         `json:"id"`
	TenantID           string         `json:"tenant_id"`
	IdempotencyKey     string         `json:"idempotency_key,omitempty"`
	OrderReference     string         `json:"order_reference"`
	InvoiceID          string         `json:"invoice_id,omitempty"`
	Rail               PaymentRail    `json:"rail"`
	Provider           string         `json:"provider"`
	Currency           string         `json:"currency"`
	AmountCents        int64          `json:"amount_cents"`
	PlatformFeeBps     int            `json:"platform_fee_bps,omitempty"`
	PlatformFeeCents   int64          `json:"platform_fee_cents,omitempty"`
	BeneficiaryCents   int64          `json:"beneficiary_cents,omitempty"`
	BeneficiaryAccount string         `json:"beneficiary_account,omitempty"`
	CustomerPhone      string         `json:"customer_phone,omitempty"`
	CustomerEmail      string         `json:"customer_email,omitempty"`
	CheckoutRequestID  string         `json:"checkout_request_id,omitempty"`
	MerchantRequestID  string         `json:"merchant_request_id,omitempty"`
	ExternalRef        string         `json:"external_ref,omitempty"` // M-Pesa Receipt / Card Auth Ref
	CheckoutURL        string         `json:"checkout_url,omitempty"`
	Status             PaymentStatus  `json:"status"`
	FailureReason      string         `json:"failure_reason,omitempty"`
	PaidAt             *time.Time     `json:"paid_at,omitempty"`
	RefundedAt         *time.Time     `json:"refunded_at,omitempty"`
	ReversedCents      int64          `json:"reversed_cents,omitempty"` // cumulative partial reversals/refunds
	PendingReversalID  string         `json:"pending_reversal_id,omitempty"`
	CreatedAt          time.Time      `json:"created_at"`
	UpdatedAt          time.Time      `json:"updated_at"`
	Metadata           map[string]any `json:"metadata,omitempty"`
}

// InvoiceLine captures a billable line item for Kenya VAT / medical VAT-exempt billing.
type InvoiceLine struct {
	Description    string `json:"description"`
	Quantity       int64  `json:"quantity"`
	UnitPriceCents int64  `json:"unit_price_cents"`
	AmountCents    int64  `json:"amount_cents"`
	VATExempt      bool   `json:"vat_exempt"`
}

// Invoice tracks KRA-ready billing with 16% VAT / medical exemption and payment reconciliation.
type Invoice struct {
	ID             string        `json:"id"`
	TenantID       string        `json:"tenant_id"`
	InvoiceNumber  string        `json:"invoice_number"`
	CustomerID     string        `json:"customer_id"`
	CustomerName   string        `json:"customer_name"`
	CustomerKRAPIN string        `json:"customer_kra_pin,omitempty"`
	SupplierKRAPIN string        `json:"supplier_kra_pin,omitempty"`
	Currency       string        `json:"currency"`
	Lines          []InvoiceLine `json:"lines"`
	SubtotalCents  int64         `json:"subtotal_cents"`
	VATCents       int64         `json:"vat_cents"`
	TotalCents     int64         `json:"total_cents"`
	PaidCents      int64         `json:"paid_cents"`
	Status         string        `json:"status"` // open, partial, paid, void
	IssuedAt       time.Time     `json:"issued_at"`
	DueAt          time.Time     `json:"due_at"`
	PaidAt         *time.Time    `json:"paid_at,omitempty"`
}

// Payout records an outbound B2C M-Pesa or bank disbursement (e.g. caregiver shift payout).
type Payout struct {
	ID                       string        `json:"id"`
	TenantID                 string        `json:"tenant_id"`
	IdempotencyKey           string        `json:"idempotency_key,omitempty"`
	RecipientID              string        `json:"recipient_id"`
	RecipientName            string        `json:"recipient_name"`
	RecipientPhone           string        `json:"recipient_phone"`
	SourceAccount            string        `json:"source_account"` // e.g. escrow:beneficiary:CG-1
	Currency                 string        `json:"currency"`
	AmountCents              int64         `json:"amount_cents"`
	Rail                     PaymentRail   `json:"rail"`
	Provider                 string        `json:"provider"`
	OriginatorConversationID string        `json:"originator_conversation_id,omitempty"`
	ExternalRef              string        `json:"external_ref,omitempty"`
	Status                   PaymentStatus `json:"status"`
	Reason                   string        `json:"reason,omitempty"`
	CreatedAt                time.Time     `json:"created_at"`
	CompletedAt              *time.Time    `json:"completed_at,omitempty"`
}

// LedgerLine represents one debit or credit leg of a balanced double-entry journal.
type LedgerLine struct {
	Account     string `json:"account"`
	Currency    string `json:"currency"`
	DebitCents  int64  `json:"debit_cents"`
	CreditCents int64  `json:"credit_cents"`
	Description string `json:"description,omitempty"`
}

// JournalEntry is an immutable, strictly balanced double-entry accounting record.
type JournalEntry struct {
	ID            string       `json:"id"`
	TenantID      string       `json:"tenant_id"`
	ReferenceType string       `json:"reference_type"` // payment, refund, payout, adjustment
	ReferenceID   string       `json:"reference_id"`
	Lines         []LedgerLine `json:"lines"`
	TotalDebits   int64        `json:"total_debits"`
	TotalCredits  int64        `json:"total_credits"`
	PostedAt      time.Time    `json:"posted_at"`
	Memo          string       `json:"memo,omitempty"`
}

// WebhookRecord deduplicates replayed M-Pesa / Card webhook deliveries.
type WebhookRecord struct {
	ID         string         `json:"id"`
	TenantID   string         `json:"tenant_id"`
	Provider   string         `json:"provider"`
	EventKey   string         `json:"event_key"` // unique receipt or callback ID
	Payload    map[string]any `json:"payload,omitempty"`
	ReceivedAt time.Time      `json:"received_at"`
}

// ReconciliationItem captures one matched or discrepant settlement item.
type ReconciliationItem struct {
	ExternalRef    string `json:"external_ref"`
	VaultCents     int64  `json:"vault_cents"`
	StatementCents int64  `json:"statement_cents"`
	Status         string `json:"status"` // matched, missing_in_statement, missing_in_vault, amount_mismatch
}

// ReconciliationReport summarizes an automated M-Pesa / Bank statement reconciliation run.
type ReconciliationReport struct {
	ID                 string               `json:"id"`
	TenantID           string               `json:"tenant_id"`
	Provider           string               `json:"provider"`
	MatchedCount       int                  `json:"matched_count"`
	MismatchCount      int                  `json:"mismatch_count"`
	MissingInVault     int                  `json:"missing_in_vault"`
	MissingInStatement int                  `json:"missing_in_statement"`
	Items              []ReconciliationItem `json:"items"`
	GeneratedAt        time.Time            `json:"generated_at"`
}

// AuditEntry is a hash-chained, PII-redacted record in the immutable audit trail.
type AuditEntry struct {
	Sequence        int64          `json:"sequence"`
	ID              string         `json:"id"`
	TenantID        string         `json:"tenant_id"`
	Timestamp       time.Time      `json:"timestamp"`
	ActorID         string         `json:"actor_id"`
	Action          string         `json:"action"`
	ResourceType    string         `json:"resource_type"`
	ResourceID      string         `json:"resource_id"`
	Outcome         string         `json:"outcome"`
	PrevHash        string         `json:"prev_hash"`
	EntryHash       string         `json:"entry_hash"`
	RedactedDetails map[string]any `json:"redacted_details,omitempty"`
}

// Filter narrows list queries. Limit/Offset paginate results after
// filtering and sorting: Limit <= 0 means no limit (the HTTP API applies
// its own bounded defaults), Offset <= 0 means no offset. Negative values
// are rejected by list implementations.
type Filter struct {
	TenantID string
	Status   PaymentStatus
	Rail     PaymentRail
	RefID    string
	Account  string
	Limit    int
	Offset   int
}
