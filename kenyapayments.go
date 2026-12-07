// Package kenyapayments is the single-entry public API for Kenya Payments.
//
// Everything needed for common Kenyan payment flows is available from this one
// import, without having to know the layout of the internal sub-packages:
//
//	import kp "github.com/villefridus-ii-gitau/kenya-payments"
//
//	client, err := kp.NewMemoryClient()          // zero-config, in-memory
//	phone, err := kp.NormalizePhone("0712345678")
//	payment, err := client.STKPush(ctx, kp.STKPushRequest{
//		TenantID: "demo", OrderReference: "ORD-1",
//		Phone: phone, AmountCents: kp.FromMajor(1500), // M-Pesa sends whole shillings
//	})
//
// Pure helpers (money math, phone normalization, VAT, webhook signatures and
// redaction) are package-level functions. Stateful operations live on Client.
// All aliases are real Go type aliases, so values can be passed directly to the
// underlying sub-package APIs when deeper customization is needed.
package kenyapayments

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/villefridus-ii-gitau/kenya-payments/api"
	"github.com/villefridus-ii-gitau/kenya-payments/audit"
	"github.com/villefridus-ii-gitau/kenya-payments/engine"
	"github.com/villefridus-ii-gitau/kenya-payments/gateway"
	"github.com/villefridus-ii-gitau/kenya-payments/ledger"
	"github.com/villefridus-ii-gitau/kenya-payments/money"
	"github.com/villefridus-ii-gitau/kenya-payments/payments"
	"github.com/villefridus-ii-gitau/kenya-payments/reconcile"
	"github.com/villefridus-ii-gitau/kenya-payments/redaction"
	"github.com/villefridus-ii-gitau/kenya-payments/routes"
	"github.com/villefridus-ii-gitau/kenya-payments/store"
	sqlstore "github.com/villefridus-ii-gitau/kenya-payments/store/sql"
	"github.com/villefridus-ii-gitau/kenya-payments/verify"
)

// ---------------------------------------------------------------------------
// Types. Aliases keep the root package and the internal packages interoperable.
// ---------------------------------------------------------------------------

type (
	// Hub is the fully wired payment hub (store, ledger, reconciler, audit, engine).
	Hub = payments.PaymentHub
	// Config configures New/NewClient (SQL DSN, shared DB, providers, migration).
	Config = payments.Config

	STKPushRequest       = engine.STKPushRequest
	CardInitRequest      = engine.CardInitRequest
	CreateInvoiceRequest = engine.CreateInvoiceRequest
	PayoutRequest        = engine.PayoutRequest
	// ProviderOperation is a persisted B2B transfer or reversal.
	ProviderOperation     = store.ProviderOperation
	OperationPendingError = engine.OperationPendingError
	AirtelConfirmation    = engine.AirtelConfirmation

	STKResponse         = gateway.STKResponse
	B2CResponse         = gateway.B2CResponse
	STKCallback         = gateway.ParsedSTKCallback
	CardCheckoutRequest = gateway.CardCheckoutRequest
	MpesaConfig         = gateway.MpesaConfig
	AirtelConfig        = gateway.AirtelConfig
	CardConfig          = gateway.CardConfig

	// STKQueryResponse and the other M-Pesa extended endpoints.
	STKQueryResponse          = gateway.STKQueryResponse
	C2BRegisterRequest        = gateway.C2BRegisterRequest
	C2BRegisterResponse       = gateway.C2BRegisterResponse
	C2BSimulateRequest        = gateway.C2BSimulateRequest
	C2BSimulateResponse       = gateway.C2BSimulateResponse
	C2BCallback               = gateway.C2BCallback
	B2BRequest                = gateway.B2BRequest
	B2BResponse               = gateway.B2BResponse
	B2CHakikishaRequest       = gateway.B2CHakikishaRequest
	B2CHakikishaResponse      = gateway.B2CHakikishaResponse
	B2BHakikishaRequest       = gateway.B2BHakikishaRequest
	B2BHakikishaResponse      = gateway.B2BHakikishaResponse
	HakikishaProvider         = gateway.HakikishaProvider
	C2BHakikishaConfig        = api.C2BHakikishaConfig
	ReversalRequest           = gateway.ReversalRequest
	ReversalResponse          = gateway.ReversalResponse
	TransactionStatusRequest  = gateway.TransactionStatusRequest
	TransactionStatusResponse = gateway.TransactionStatusResponse
	AccountBalanceRequest     = gateway.AccountBalanceRequest
	AccountBalanceResponse    = gateway.AccountBalanceResponse
	DarajaResultCallback      = gateway.ResultCallback

	// AirtelRefundRequest and the other Airtel Money endpoints.
	AirtelRefundRequest     = gateway.AirtelRefundRequest
	AirtelRefundResponse    = gateway.AirtelRefundResponse
	AirtelPayoutRequest     = gateway.AirtelPayoutRequest
	AirtelPayoutResponse    = gateway.AirtelPayoutResponse
	AirtelTransactionStatus = gateway.AirtelTransactionStatus
	AirtelBalanceResponse   = gateway.AirtelBalanceResponse
	AirtelCallback          = gateway.AirtelCallback

	PaymentIntent        = store.PaymentIntent
	Invoice              = store.Invoice
	InvoiceLine          = store.InvoiceLine
	Payout               = store.Payout
	JournalEntry         = store.JournalEntry
	LedgerLine           = store.LedgerLine
	WebhookRecord        = store.WebhookRecord
	ReconciliationReport = store.ReconciliationReport
	ReconciliationItem   = store.ReconciliationItem
	AuditEntry           = store.AuditEntry
	Filter               = store.Filter
	PaymentRail          = store.PaymentRail
	PaymentStatus        = store.PaymentStatus

	AccountBalance     = ledger.AccountBalance
	TrialBalance       = ledger.TrialBalance
	StatementLine      = reconcile.StatementLine
	AuditEvent         = audit.Event
	ChainVerification  = audit.ChainVerification
	RouteSpec          = routes.RouteSpec
	MountOptions       = api.MountOptions
	ServerOptions      = api.ServerOptions
	Server             = api.Server
	VerifyOptions      = verify.Options
	Verifier           = verify.Runner
	VerificationReport = verify.VerificationReport
	VerifyReport       = verify.VerificationReport
	CheckResult        = verify.CheckResult

	// Dialect selects the SQL driver for Config.Dialect / Config.AuditDBDialect.
	Dialect = sqlstore.Dialect

	// ResultCallback is an alias for DarajaResultCallback for callers used to
	// the name used by the compatibility SDK.
	ResultCallback = gateway.ResultCallback
)

// ---------------------------------------------------------------------------
// Errors and constants.
// ---------------------------------------------------------------------------

var (
	ErrInvalidAmount           = money.ErrInvalidAmount
	ErrInvalidKenyanPhone      = money.ErrInvalidKenyanPhone
	ErrUnbalancedJournal       = ledger.ErrUnbalancedJournal
	ErrNotFound                = store.ErrNotFound
	ErrNonWholeShilling        = money.ErrNonWholeShilling
	ErrAmountMismatch          = money.ErrAmountMismatch
	ErrOperationPending        = engine.ErrOperationPending
	ErrIdempotencyConflict     = engine.ErrIdempotencyConflict
	ErrProviderUnavailable     = engine.ErrProviderUnavailable
	ErrInvalidWebhookSignature = gateway.ErrInvalidWebhookSignature

	ErrHakikishaUnavailable       = gateway.ErrHakikishaUnavailable
	ErrInvalidHakikishaIdentifier = gateway.ErrInvalidHakikishaIdentifier

	// ErrNilClient is returned by Client methods called on a nil client or an
	// uninitialized client instead of panicking.
	ErrNilClient = errors.New("client is not initialized")
)

const (
	MpesaIdentifierTill      = gateway.MpesaIdentifierTill
	MpesaIdentifierShortCode = gateway.MpesaIdentifierShortCode
	C2BHakikishaTokenPath    = api.C2BHakikishaTokenPath
	C2BHakikishaLookupPath   = api.C2BHakikishaLookupPath

	// MinAmountCents / MaxAmountCents are the CBK/Safaricom per-transaction limits.
	MinAmountCents int64 = money.MinMpesaCents
	MaxAmountCents int64 = money.MaxMpesaSingleTxCents
	// StandardVATBps is Kenya's 16% VAT rate expressed in basis points.
	StandardVATBps int64 = money.StandardKenyaVATBps

	DialectPostgres  = sqlstore.DialectPostgres
	DialectMySQL     = sqlstore.DialectMySQL
	DialectSQLite    = sqlstore.DialectSQLite
	DialectSQLServer = sqlstore.DialectSQLServer
	DialectOracle    = sqlstore.DialectOracle

	RailMpesaSTK    = store.RailMpesaSTK
	RailMpesaC2B    = store.RailMpesaC2B
	RailAirtelMoney = store.RailAirtelMoney
	RailCard        = store.RailCard
	RailBank        = store.RailBank

	StatusCreated   = store.StatusCreated
	StatusPending   = store.StatusPending
	StatusSucceeded = store.StatusSucceeded
	StatusFailed    = store.StatusFailed
	StatusRefunded  = store.StatusRefunded
	StatusReversed  = store.StatusReversed

	CommandPayBill        = gateway.CommandPayBill
	CommandBuyGoods       = gateway.CommandBuyGoods
	ReversalFull          = gateway.ReversalFull
	ReversalPartial       = gateway.ReversalPartial
	ResponseTypeCompleted = gateway.ResponseTypeCompleted
	ResponseTypeCancelled = gateway.ResponseTypeCancelled
)

// ---------------------------------------------------------------------------
// Pure helpers: no configuration, no state, safe to call concurrently.
// ---------------------------------------------------------------------------

// FromMajor converts KES major units (1500.50) to integer cents (150050).
func FromMajor(major float64) int64 { return money.FromMajor(major) }

// ToMajor converts integer cents to KES major units.
func ToMajor(cents int64) float64 { return money.ToMajor(cents) }

// Format renders cents as "KES 1500.50".
func Format(cents int64, currency string) string { return money.Format(cents, currency) }

// ValidateAmount enforces the KES 1 - KES 250,000 CBK/M-Pesa limit.
func ValidateAmount(cents int64) error { return money.ValidateMpesaAmount(cents) }

// NormalizePhone converts 07xx/01xx/+254xx numbers to Daraja 254XXXXXXXXX form.
func NormalizePhone(raw string) (string, error) { return money.NormalizeKenyanMSISDN(raw) }

// CalculateVAT applies Kenya's 16% VAT, or zero VAT for exempt lines.
func CalculateVAT(subtotalCents int64, exempt bool) (vatCents, totalCents int64) {
	return money.CalculateKenyaVAT(subtotalCents, exempt)
}

// SplitAmount splits a total into platform fee and beneficiary amounts that
// always add back to the exact cent.
func SplitAmount(totalCents int64, feeBps int) (platformFeeCents, beneficiaryCents int64) {
	return money.SplitAmount(totalCents, feeBps)
}

// ParseSTKCallback decodes a Safaricom Daraja Body.stkCallback webhook.
func ParseSTKCallback(raw []byte) (*STKCallback, error) { return gateway.ParseSTKCallback(raw) }

// VerifyWebhookSignature validates an HMAC-SHA256/SHA512 card webhook signature
// in constant time. It fails closed when secret is empty.
func VerifyWebhookSignature(secret string, body []byte, signature string) bool {
	return gateway.VerifyCardWebhookSignature(secret, body, signature)
}

// SignWebhook produces the HMAC-SHA256 hex signature used by card webhooks.
// An empty secret yields an empty signature (fail closed, like verification).
func SignWebhook(secret string, body []byte) string {
	return gateway.SignCardWebhookHMAC256(secret, body)
}

// ParseC2BCallback decodes a Daraja C2B validation/confirmation callback.
func ParseC2BCallback(raw []byte) (*C2BCallback, error) { return gateway.ParseC2BCallback(raw) }

// ParseResultCallback decodes a Daraja B2C/B2B/reversal/status result callback.
func ParseResultCallback(raw []byte) (*DarajaResultCallback, error) {
	return gateway.ParseResultCallback(raw)
}

// ParseB2CResult decodes a Daraja B2C result callback.
func ParseB2CResult(raw []byte) (*DarajaResultCallback, error) { return gateway.ParseB2CResult(raw) }

// ParseB2BResult decodes a Daraja B2B result callback.
func ParseB2BResult(raw []byte) (*DarajaResultCallback, error) { return gateway.ParseB2BResult(raw) }

// ParseReversalResult decodes a Daraja reversal result callback.
func ParseReversalResult(raw []byte) (*DarajaResultCallback, error) {
	return gateway.ParseReversalResult(raw)
}

// ParseAirtelCallback decodes an Airtel Money transaction callback.
func ParseAirtelCallback(raw []byte) (*AirtelCallback, error) {
	return gateway.ParseAirtelCallback(raw)
}

// VerifyAirtelWebhookSignature verifies an Airtel callback HMAC in constant time.
func VerifyAirtelWebhookSignature(secret string, body []byte, signature string) bool {
	return gateway.VerifyAirtelWebhookSignature(secret, body, signature)
}

// Redact masks emails, Kenyan phones, KRA PINs, card PANs and national IDs in a string.
func Redact(s string) string { return redaction.RedactString(s) }

// RedactMap recursively redacts sensitive values in a map for safe audit logging.
func RedactMap(m map[string]any) map[string]any { return redaction.RedactMap(m) }

// RedactValue recursively redacts any value for safe audit logging.
func RedactValue(v any) any { return redaction.RedactValue(v) }

// Routes returns a copy of every predefined HTTP route.
func Routes() []RouteSpec { return routes.AllRoutes() }

// ResolveRoutes returns the routes in a category ("all" returns every route).
func ResolveRoutes(category string) ([]RouteSpec, error) {
	return routes.ResolvePredefined(category)
}

// NormalizePrefix normalizes an HTTP mount prefix ("" or "/" means root).
func NormalizePrefix(prefix string) string { return routes.NormalizePrefix(prefix) }

// NormalizeProvider canonicalizes provider labels such as "M-Pesa", "m-pesa",
// "mpsea" or "mpesa_daraja" to "mpesa" (also airtel/card/bank). Unrecognized
// names return an error so a typo cannot silently produce a wrong report.
func NormalizeProvider(raw string) (string, error) { return store.NormalizeProvider(raw) }

// NormalizeProviderLabel returns the canonical internal provider string for a
// provider family (for example "mpesa_daraja").
func NormalizeProviderLabel(raw string) (string, error) { return store.NormalizeProviderLabel(raw) }

// SameProvider reports whether two provider labels name the same provider,
// ignoring case, separators, gateway suffixes and small typos.
func SameProvider(a, b string) bool { return store.SameProvider(a, b) }

// NormalizeRail canonicalizes a rail spelling to a PaymentRail. "" defaults to
// RailMpesaSTK; unknown values return an error rather than silently selecting
// the M-Pesa rail.
func NormalizeRail(raw string) (PaymentRail, error) { return store.NormalizeRail(raw) }

// NormalizeStatus canonicalizes a payment status spelling. "" means any status.
func NormalizeStatus(raw string) (PaymentStatus, error) { return store.NormalizeStatus(raw) }

// SuggestClosestPath returns the nearest known path for smart 404 suggestions.
func SuggestClosestPath(target string, candidates []string) string {
	return routes.SuggestClosestPath(target, candidates)
}

// ---------------------------------------------------------------------------
// Construction and HTTP mounting.
// ---------------------------------------------------------------------------

// New builds a fully wired hub. With no store configuration it uses the
// in-memory adapter; set AutoMigrate when using a SQL store.
func New(cfg Config) (*Hub, error) { return payments.New(cfg) }

// NewContext constructs a hub using ctx for database startup and migrations.
func NewContext(ctx context.Context, cfg Config) (*Hub, error) {
	return payments.NewContext(ctx, cfg)
}

// NewVerifier returns the end-to-end verification runner.
func NewVerifier(opts VerifyOptions) *verify.Runner { return verify.NewRunner(opts) }

// Mount attaches the Kenya Payments HTTP API to an existing mux under prefix.
func Mount(mux *http.ServeMux, hub *Hub, opts MountOptions) (*Server, error) {
	return api.Mount(mux, hub, opts)
}

// Handler returns the hub's HTTP handler for direct use with http.Server.
func Handler(hub *Hub) http.Handler { return api.NewServer(hub) }

// NewC2BHakikishaHandler serves Safaricom's token and account name requests.
func NewC2BHakikishaHandler(cfg C2BHakikishaConfig) (http.Handler, error) {
	return api.NewC2BHakikishaHandler(cfg)
}

// Client is the ergonomic facade over Hub. It gives one import and one type
// for all stateful payment operations.
type Client struct {
	Hub *Hub
}

// hub returns the wired hub or a descriptive error. This keeps every facade
// method safe when a caller constructs &Client{} or calls a method on a nil
// *Client rather than using NewClient/NewMemoryClient.
func (c *Client) hub() (*Hub, error) {
	if c == nil || c.Hub == nil {
		return nil, ErrNilClient
	}
	h := c.Hub
	if h.Store == nil || h.Engine == nil || h.Ledger == nil || h.Audit == nil || h.Reconcile == nil {
		return nil, fmt.Errorf("%w: hub is missing one or more services", ErrNilClient)
	}
	return h, nil
}

// NewClient builds a Client from a Config.
func NewClient(cfg Config) (*Client, error) {
	return NewClientContext(context.Background(), cfg)
}

// NewClientContext constructs a client using ctx for database startup and migrations.
func NewClientContext(ctx context.Context, cfg Config) (*Client, error) {
	hub, err := NewContext(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return &Client{Hub: hub}, nil
}

// NewMemoryClient builds a ready-to-use, zero-config in-memory Client. It is
// ideal for tests, examples and embedding where persistence is not required.
func NewMemoryClient() (*Client, error) {
	// The zero-config client is for tests/examples; real Config-built hubs
	// fail closed when no M-Pesa webhook secret is configured.
	return NewClient(Config{
		AutoMigrate:                   true,
		AllowUnauthenticatedWebhooks:  true,
		AllowUnauthenticatedMutations: true,
	})
}

// Close releases the underlying store.
func (c *Client) Close() error {
	if c == nil || c.Hub == nil {
		return ErrNilClient
	}
	return c.Hub.Close()
}

// STKPush initiates an M-Pesa Daraja STK Push payment.
func (c *Client) STKPush(ctx context.Context, req STKPushRequest) (*PaymentIntent, error) {
	h, err := c.hub()
	if err != nil {
		return nil, err
	}
	return h.Engine.InitiateSTKPush(ctx, req)
}

// CardCheckout initiates a card/PesaLink checkout session.
func (c *Client) CardCheckout(ctx context.Context, req CardInitRequest) (*PaymentIntent, error) {
	h, err := c.hub()
	if err != nil {
		return nil, err
	}
	return h.Engine.InitiateCardCheckout(ctx, req)
}

// HandlePaystackCallback verifies signatures and settles a successful charge.
func (c *Client) HandlePaystackCallback(ctx context.Context, tenantID string, raw []byte, signature, legacySignature string) (*PaymentIntent, bool, error) {
	h, err := c.hub()
	if err != nil {
		return nil, false, err
	}
	return h.HandlePaystackCallback(ctx, tenantID, raw, signature, legacySignature)
}

// CreateInvoice creates a KRA-ready invoice with 16% VAT or a medical exemption.
func (c *Client) CreateInvoice(ctx context.Context, req CreateInvoiceRequest) (*Invoice, error) {
	h, err := c.hub()
	if err != nil {
		return nil, err
	}
	return h.Engine.CreateInvoice(ctx, req)
}

// Payout disburses an M-Pesa B2C payout and posts its balanced ledger journal.
func (c *Client) Payout(ctx context.Context, req PayoutRequest) (*Payout, error) {
	h, err := c.hub()
	if err != nil {
		return nil, err
	}
	return h.Engine.InitiateB2CPayout(ctx, req)
}

// Refund marks a succeeded payment refunded and posts the reversal journal.
func (c *Client) Refund(ctx context.Context, tenantID, paymentID, reason string) (*PaymentIntent, error) {
	h, err := c.hub()
	if err != nil {
		return nil, err
	}
	return h.Engine.RefundPayment(ctx, tenantID, paymentID, reason)
}

// HandleCallback settles (or fails) a payment from a raw Daraja STK callback.
// The bool reports whether the delivery was a replay.
func (c *Client) HandleCallback(ctx context.Context, raw []byte) (*PaymentIntent, bool, error) {
	h, err := c.hub()
	if err != nil {
		return nil, false, err
	}
	return h.Engine.HandleMpesaSTKCallback(ctx, raw)
}

// Reconcile compares a settlement statement against succeeded vault payments.
func (c *Client) Reconcile(ctx context.Context, tenantID, provider string, lines []StatementLine) (*ReconciliationReport, error) {
	h, err := c.hub()
	if err != nil {
		return nil, err
	}
	return h.Reconcile.Reconcile(ctx, tenantID, provider, lines)
}

// TrialBalance verifies that total debits equal total credits for a tenant.
func (c *Client) TrialBalance(ctx context.Context, tenantID, currency string) (*TrialBalance, error) {
	h, err := c.hub()
	if err != nil {
		return nil, err
	}
	return h.Ledger.GetTrialBalance(ctx, tenantID, currency)
}

// Balance returns the cumulative balance of one ledger account.
func (c *Client) Balance(ctx context.Context, tenantID, account, currency string) (*AccountBalance, error) {
	h, err := c.hub()
	if err != nil {
		return nil, err
	}
	return h.Ledger.GetAccountBalance(ctx, tenantID, account, currency)
}

// VerifyAuditChain checks the SHA-256 hash chain of the immutable audit trail.
func (c *Client) VerifyAuditChain(ctx context.Context, tenantID string) (*ChainVerification, error) {
	h, err := c.hub()
	if err != nil {
		return nil, err
	}
	return h.Audit.VerifyChain(ctx, tenantID)
}

// ListPayments returns payments matching f.
func (c *Client) ListPayments(ctx context.Context, f Filter) ([]*PaymentIntent, error) {
	h, err := c.hub()
	if err != nil {
		return nil, err
	}
	if f.Status, err = NormalizeStatus(string(f.Status)); err != nil {
		return nil, err
	}
	railRaw := string(f.Rail)
	if strings.TrimSpace(railRaw) != "" {
		if f.Rail, err = NormalizeRail(railRaw); err != nil {
			return nil, err
		}
	}
	return h.Store.ListPayments(ctx, f)
}

// GetPayment looks up one payment by tenant and ID.
func (c *Client) GetPayment(ctx context.Context, tenantID, id string) (*PaymentIntent, error) {
	h, err := c.hub()
	if err != nil {
		return nil, err
	}
	return h.Store.GetPayment(ctx, tenantID, id)
}

// Handler returns an http.Handler exposing this client over the predefined API.
func (c *Client) Handler() http.Handler {
	h, err := c.hub()
	if err != nil {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
		})
	}
	return Handler(h)
}

// QuerySTKPush checks the state of an M-Pesa STK prompt.
func (c *Client) QuerySTKPush(ctx context.Context, tenantID, checkoutID string) (*STKQueryResponse, error) {
	h, err := c.hub()
	if err != nil {
		return nil, err
	}
	return h.Engine.QuerySTKPush(ctx, tenantID, checkoutID)
}

// RegisterC2BURLs registers Daraja C2B confirmation/validation URLs.
func (c *Client) RegisterC2BURLs(ctx context.Context, req C2BRegisterRequest) (*C2BRegisterResponse, error) {
	h, err := c.hub()
	if err != nil {
		return nil, err
	}
	return h.Engine.RegisterC2BURLs(ctx, req)
}

// SimulateC2B injects a sandbox C2B transaction.
func (c *Client) SimulateC2B(ctx context.Context, req C2BSimulateRequest) (*C2BSimulateResponse, error) {
	h, err := c.hub()
	if err != nil {
		return nil, err
	}
	return h.Engine.SimulateC2B(ctx, req)
}

// InitiateB2B sends a Daraja B2B transfer.
func (c *Client) InitiateB2B(ctx context.Context, req B2BRequest) (*B2BResponse, error) {
	h, err := c.hub()
	if err != nil {
		return nil, err
	}
	return h.Engine.InitiateB2B(ctx, req)
}

// B2CHakikisha looks up the registered name before a B2C payout.
func (c *Client) B2CHakikisha(ctx context.Context, req B2CHakikishaRequest) (*B2CHakikishaResponse, error) {
	h, err := c.hub()
	if err != nil {
		return nil, err
	}
	return h.Engine.B2CHakikisha(ctx, req)
}

// B2BHakikisha looks up the organization registered for a till or shortcode.
func (c *Client) B2BHakikisha(ctx context.Context, req B2BHakikishaRequest) (*B2BHakikishaResponse, error) {
	h, err := c.hub()
	if err != nil {
		return nil, err
	}
	return h.Engine.B2BHakikisha(ctx, req)
}

// GetProviderOperation reads a B2B, reversal, or refund state for one tenant.
func (c *Client) GetProviderOperation(ctx context.Context, tenantID, operationID string) (*ProviderOperation, error) {
	h, err := c.hub()
	if err != nil {
		return nil, err
	}
	return h.Engine.GetProviderOperation(ctx, tenantID, operationID)
}

// HandleB2BResult applies a raw result after the host has authenticated it.
func (c *Client) HandleB2BResult(ctx context.Context, tenantID string, raw []byte) (*ProviderOperation, bool, error) {
	h, err := c.hub()
	if err != nil {
		return nil, false, err
	}
	return h.Engine.HandleB2BResult(ctx, tenantID, raw)
}

// ReversePayment reverses a settled M-Pesa payment.
func (c *Client) ReversePayment(ctx context.Context, req ReversalRequest) (*PaymentIntent, error) {
	h, err := c.hub()
	if err != nil {
		return nil, err
	}
	return h.Engine.ReversePayment(ctx, req)
}

// TransactionStatus queries an M-Pesa transaction.
func (c *Client) TransactionStatus(ctx context.Context, req TransactionStatusRequest) (*TransactionStatusResponse, error) {
	h, err := c.hub()
	if err != nil {
		return nil, err
	}
	return h.Engine.TransactionStatus(ctx, req)
}

// AccountBalance queries an M-Pesa working account balance.
func (c *Client) AccountBalance(ctx context.Context, req AccountBalanceRequest) (*AccountBalanceResponse, error) {
	h, err := c.hub()
	if err != nil {
		return nil, err
	}
	return h.Engine.AccountBalance(ctx, req)
}

// HandleC2BCallback settles an inbound Daraja C2B payment.
func (c *Client) HandleC2BCallback(ctx context.Context, tenantID string, raw []byte) (*PaymentIntent, bool, error) {
	h, err := c.hub()
	if err != nil {
		return nil, false, err
	}
	return h.Engine.HandleC2BCallback(ctx, tenantID, raw)
}

// HandleB2CResult applies a Daraja B2C result to a payout.
func (c *Client) HandleB2CResult(ctx context.Context, tenantID string, raw []byte) (*Payout, bool, error) {
	h, err := c.hub()
	if err != nil {
		return nil, false, err
	}
	return h.Engine.HandleB2CResult(ctx, tenantID, raw)
}

// HandleReversalResult applies a Daraja reversal result to a payment.
func (c *Client) HandleReversalResult(ctx context.Context, tenantID string, raw []byte) (*PaymentIntent, bool, error) {
	h, err := c.hub()
	if err != nil {
		return nil, false, err
	}
	return h.Engine.HandleReversalResult(ctx, tenantID, raw)
}

// AirtelSTKPush initiates an Airtel Money collection prompt.
func (c *Client) AirtelSTKPush(ctx context.Context, req STKPushRequest) (*PaymentIntent, error) {
	h, err := c.hub()
	if err != nil {
		return nil, err
	}
	req.Rail = RailAirtelMoney
	return h.Engine.InitiateSTKPush(ctx, req)
}

// AirtelPayout disburses funds via Airtel Money.
func (c *Client) AirtelPayout(ctx context.Context, req AirtelPayoutRequest) (*Payout, error) {
	h, err := c.hub()
	if err != nil {
		return nil, err
	}
	return h.Engine.InitiateAirtelPayout(ctx, req)
}

// AirtelRefund reverses an Airtel Money collection.
func (c *Client) AirtelRefund(ctx context.Context, req AirtelRefundRequest) (*PaymentIntent, error) {
	h, err := c.hub()
	if err != nil {
		return nil, err
	}
	return h.Engine.RefundAirtel(ctx, req)
}

// ConfirmAirtelRefund records a terminal result authenticated by the host.
func (c *Client) ConfirmAirtelRefund(ctx context.Context, tenantID, operationID string, result AirtelConfirmation) (*ProviderOperation, bool, error) {
	h, err := c.hub()
	if err != nil {
		return nil, false, err
	}
	return h.Engine.ConfirmAirtelRefund(ctx, tenantID, operationID, result)
}

// ConfirmAirtelPayout records a terminal result authenticated by the host.
func (c *Client) ConfirmAirtelPayout(ctx context.Context, tenantID, payoutID string, result AirtelConfirmation) (*Payout, bool, error) {
	h, err := c.hub()
	if err != nil {
		return nil, false, err
	}
	return h.Engine.ConfirmAirtelPayout(ctx, tenantID, payoutID, result)
}

// HandleAirtelCallback settles or fails a payment from an Airtel callback.
func (c *Client) HandleAirtelCallback(ctx context.Context, tenantID string, raw []byte) (*PaymentIntent, bool, error) {
	h, err := c.hub()
	if err != nil {
		return nil, false, err
	}
	return h.Engine.HandleAirtelCallback(ctx, tenantID, raw)
}

// AirtelTransactionStatus queries an Airtel transaction.
func (c *Client) AirtelTransactionStatus(ctx context.Context, tenantID, msisdn, transactionID string) (*AirtelTransactionStatus, error) {
	h, err := c.hub()
	if err != nil {
		return nil, err
	}
	return h.Engine.QueryAirtelTransaction(ctx, tenantID, msisdn, transactionID)
}

// AirtelBalance queries an Airtel wallet balance.
func (c *Client) AirtelBalance(ctx context.Context, tenantID, msisdn string) (*AirtelBalanceResponse, error) {
	h, err := c.hub()
	if err != nil {
		return nil, err
	}
	return h.Engine.QueryAirtelBalance(ctx, tenantID, msisdn)
}
