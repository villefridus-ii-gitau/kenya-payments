// Package engine orchestrates M-Pesa/Card/Invoice/B2C payment workflows, replay-safe
// webhook deduplication, and automatic balanced double-entry ledger postings.
package engine

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/kenya-payments/kenya-payments/audit"
	"github.com/kenya-payments/kenya-payments/gateway"
	"github.com/kenya-payments/kenya-payments/ledger"
	"github.com/kenya-payments/kenya-payments/money"
	"github.com/kenya-payments/kenya-payments/store"
)

type STKPushRequest struct {
	TenantID           string         `json:"tenant_id"`
	OrderReference     string         `json:"order_reference"`
	InvoiceID          string         `json:"invoice_id,omitempty"`
	Phone              string         `json:"phone"`
	AmountCents        int64          `json:"amount_cents"`
	PlatformFeeBps     int            `json:"platform_fee_bps,omitempty"`
	BeneficiaryAccount string         `json:"beneficiary_account,omitempty"`
	Description        string         `json:"description,omitempty"`
	IdempotencyKey     string         `json:"idempotency_key,omitempty"`
	Metadata           map[string]any `json:"metadata,omitempty"`
	// Rail selects the wallet provider. Defaults to M-Pesa STK; set
	// store.RailAirtelMoney for Airtel Money collection.
	Rail store.PaymentRail `json:"rail,omitempty"`
}

type CardInitRequest struct {
	TenantID           string `json:"tenant_id"`
	OrderReference     string `json:"order_reference"`
	InvoiceID          string `json:"invoice_id,omitempty"`
	Email              string `json:"email"`
	AmountCents        int64  `json:"amount_cents"`
	Currency           string `json:"currency,omitempty"`
	PlatformFeeBps     int    `json:"platform_fee_bps,omitempty"`
	BeneficiaryAccount string `json:"beneficiary_account,omitempty"`
	IdempotencyKey     string `json:"idempotency_key,omitempty"`
	CallbackURL        string `json:"callback_url,omitempty"`
}

type CreateInvoiceRequest struct {
	TenantID       string              `json:"tenant_id"`
	InvoiceNumber  string              `json:"invoice_number,omitempty"`
	CustomerID     string              `json:"customer_id"`
	CustomerName   string              `json:"customer_name"`
	CustomerKRAPIN string              `json:"customer_kra_pin,omitempty"`
	SupplierKRAPIN string              `json:"supplier_kra_pin,omitempty"`
	Lines          []store.InvoiceLine `json:"lines"`
	DueInDays      int                 `json:"due_in_days,omitempty"`
}

type PayoutRequest struct {
	TenantID       string `json:"tenant_id"`
	RecipientID    string `json:"recipient_id"`
	RecipientName  string `json:"recipient_name"`
	Phone          string `json:"phone"`
	SourceAccount  string `json:"source_account"`
	AmountCents    int64  `json:"amount_cents"`
	Remarks        string `json:"remarks,omitempty"`
	IdempotencyKey string `json:"idempotency_key,omitempty"`
}

type Engine struct {
	mu     sync.Mutex
	store  store.Store
	ledger *ledger.Service
	audit  *audit.Logger
	stk    gateway.STKProvider
	b2c    gateway.B2CProvider
	card   gateway.CardProvider
	caps   Capabilities
	mock   *gateway.MockGateway
}

func New(st store.Store, led *ledger.Service, aud *audit.Logger, stk gateway.STKProvider, b2c gateway.B2CProvider, card gateway.CardProvider) *Engine {
	return NewWithCapabilities(st, led, aud, stk, b2c, card, Capabilities{})
}

// NewWithCapabilities wires the extended M-Pesa and Airtel capability set.
func NewWithCapabilities(st store.Store, led *ledger.Service, aud *audit.Logger, stk gateway.STKProvider, b2c gateway.B2CProvider, card gateway.CardProvider, caps Capabilities) *Engine {
	mock := gateway.NewMockGateway()
	if stk == nil {
		stk = mock
	}
	if b2c == nil {
		b2c = mock
	}
	if card == nil {
		card = mock
	}
	if caps.Airtel == nil {
		caps.Airtel = mock
	}
	if caps.STKQuery == nil {
		caps.STKQuery = mock
	}
	if caps.C2B == nil {
		caps.C2B = mock
	}
	if caps.B2B == nil {
		caps.B2B = mock
	}
	if caps.Reversal == nil {
		caps.Reversal = mock
	}
	if caps.Status == nil {
		caps.Status = mock
	}
	if caps.Balance == nil {
		caps.Balance = mock
	}
	if caps.Disbursement == nil {
		caps.Disbursement = mock
	}
	if caps.Refund == nil {
		caps.Refund = mock
	}
	if caps.AirtelTx == nil {
		caps.AirtelTx = mock
	}
	return &Engine{
		store: st, ledger: led, audit: aud,
		stk: stk, b2c: b2c, card: card, caps: caps, mock: mock,
	}
}

func (e *Engine) InitiateSTKPush(ctx context.Context, req STKPushRequest) (*store.PaymentIntent, error) {
	if req.TenantID == "" || strings.TrimSpace(req.OrderReference) == "" {
		return nil, fmt.Errorf("tenant_id and order_reference are required")
	}
	if err := money.ValidateMpesaAmount(req.AmountCents); err != nil {
		return nil, err
	}
	msisdn, err := money.NormalizeKenyanMSISDN(req.Phone)
	if err != nil {
		return nil, err
	}
	if req.IdempotencyKey != "" {
		if ex, err := e.store.GetPaymentByIdempotencyKey(ctx, req.TenantID, req.IdempotencyKey); err == nil && ex != nil {
			return ex, nil
		}
	}

	payID, err := randID("pay")
	if err != nil {
		return nil, err
	}
	fee, ben := money.SplitAmount(req.AmountCents, req.PlatformFeeBps)
	stkProvider := e.stk
	rail := store.RailMpesaSTK
	if req.Rail == store.RailAirtelMoney {
		rail, stkProvider = store.RailAirtelMoney, e.caps.Airtel
	}
	res, err := stkProvider.InitiateSTKPush(ctx, gateway.STKRequest{
		TenantID: req.TenantID, PaymentID: payID, MSISDN: msisdn,
		AmountKES: (req.AmountCents + 50) / 100, AccountRef: req.OrderReference, Description: req.Description,
	})
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	pi := &store.PaymentIntent{
		ID: payID, TenantID: req.TenantID, IdempotencyKey: req.IdempotencyKey,
		OrderReference: req.OrderReference, InvoiceID: req.InvoiceID,
		Rail: rail, Provider: res.Provider, Currency: "KES",
		AmountCents: req.AmountCents, PlatformFeeBps: req.PlatformFeeBps,
		PlatformFeeCents: fee, BeneficiaryCents: ben, BeneficiaryAccount: req.BeneficiaryAccount,
		CustomerPhone: msisdn, CheckoutRequestID: res.CheckoutRequestID, MerchantRequestID: res.MerchantRequestID,
		Status: store.StatusPending, CreatedAt: now, UpdatedAt: now, Metadata: req.Metadata,
	}
	if err := e.store.SavePayment(ctx, pi); err != nil {
		return nil, err
	}
	e.log(ctx, req.TenantID, "payment.stk.initiated", "payment", pi.ID, map[string]any{"amount_cents": pi.AmountCents, "order_ref": pi.OrderReference})
	return pi, nil
}

func (e *Engine) InitiateCardCheckout(ctx context.Context, req CardInitRequest) (*store.PaymentIntent, error) {
	if req.TenantID == "" || req.Email == "" || req.AmountCents <= 0 {
		return nil, fmt.Errorf("tenant_id, email, and positive amount_cents are required")
	}
	if req.IdempotencyKey != "" {
		if ex, err := e.store.GetPaymentByIdempotencyKey(ctx, req.TenantID, req.IdempotencyKey); err == nil && ex != nil {
			return ex, nil
		}
	}
	cur := req.Currency
	if cur == "" {
		cur = "KES"
	}
	payID, err := randID("pay")
	if err != nil {
		return nil, err
	}
	res, err := e.card.InitCheckout(ctx, gateway.CardCheckoutRequest{
		TenantID: req.TenantID, PaymentID: payID, Email: req.Email,
		AmountCents: req.AmountCents, Currency: cur, Reference: req.OrderReference, CallbackURL: req.CallbackURL,
	})
	if err != nil {
		return nil, err
	}
	fee, ben := money.SplitAmount(req.AmountCents, req.PlatformFeeBps)
	now := time.Now().UTC()
	pi := &store.PaymentIntent{
		ID: payID, TenantID: req.TenantID, IdempotencyKey: req.IdempotencyKey,
		OrderReference: req.OrderReference, InvoiceID: req.InvoiceID,
		Rail: store.RailCard, Provider: res.Provider, Currency: cur,
		AmountCents: req.AmountCents, PlatformFeeBps: req.PlatformFeeBps,
		PlatformFeeCents: fee, BeneficiaryCents: ben, BeneficiaryAccount: req.BeneficiaryAccount,
		CustomerEmail: req.Email, CheckoutURL: res.CheckoutURL, CheckoutRequestID: res.Reference,
		Status: store.StatusPending, CreatedAt: now, UpdatedAt: now,
	}
	if err := e.store.SavePayment(ctx, pi); err != nil {
		return nil, err
	}
	e.log(ctx, req.TenantID, "payment.card.initiated", "payment", pi.ID, map[string]any{"amount_cents": pi.AmountCents})
	return pi, nil
}

// HandleMpesaSTKCallback settles or fails an STK PaymentIntent with replay deduplication
// and posts balanced double-entry ledger entries once upon success.
func (e *Engine) HandleMpesaSTKCallback(ctx context.Context, rawBody []byte) (*store.PaymentIntent, bool, error) {
	parsed, err := gateway.ParseSTKCallback(rawBody)
	if err != nil {
		return nil, false, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()

	eventKey := parsed.CheckoutRequestID + "::" + parsed.MpesaReceipt
	if dup, _ := e.store.HasWebhookEvent(ctx, "mpesa_stk", eventKey); dup {
		pi, err := e.store.GetPaymentByCheckoutRequestID(ctx, parsed.CheckoutRequestID)
		return pi, true, err
	}

	pi, err := e.store.GetPaymentByCheckoutRequestID(ctx, parsed.CheckoutRequestID)
	if err != nil {
		return nil, false, err
	}
	whID, err := randID("wh")
	if err != nil {
		return nil, false, err
	}
	_ = e.store.SaveWebhookEvent(ctx, &store.WebhookRecord{
		ID: whID, TenantID: pi.TenantID, Provider: "mpesa_stk", EventKey: eventKey, ReceivedAt: time.Now().UTC(),
	})

	if pi.Status == store.StatusSucceeded {
		return pi, true, nil
	}

	now := time.Now().UTC()
	pi.UpdatedAt = now
	if parsed.ResultCode == 0 {
		pi.Status = store.StatusSucceeded
		pi.ExternalRef = parsed.MpesaReceipt
		pi.PaidAt = &now
		if err := e.store.SavePayment(ctx, pi); err != nil {
			return nil, false, err
		}
		if err := e.postSettlementLedger(ctx, pi); err != nil {
			return nil, false, err
		}
		e.applyToInvoice(ctx, pi)
		e.log(ctx, pi.TenantID, "payment.settled", "payment", pi.ID, map[string]any{"receipt": pi.ExternalRef, "amount_cents": pi.AmountCents})
	} else {
		pi.Status = store.StatusFailed
		pi.FailureReason = parsed.ResultDesc
		_ = e.store.SavePayment(ctx, pi)
		e.log(ctx, pi.TenantID, "payment.failed", "payment", pi.ID, map[string]any{"reason": pi.FailureReason})
	}
	return pi, false, nil
}

func (e *Engine) postSettlementLedger(ctx context.Context, pi *store.PaymentIntent) error {
	clearing := "mpesa_clearing"
	if pi.Rail == store.RailCard {
		clearing = "card_clearing"
	} else if pi.Rail == store.RailAirtelMoney {
		clearing = "airtel_clearing"
	}
	lines := []store.LedgerLine{
		{Account: clearing, Currency: pi.Currency, DebitCents: pi.AmountCents, Description: pi.OrderReference},
	}
	benAcct := pi.BeneficiaryAccount
	if benAcct == "" {
		benAcct = "merchant_revenue"
	}
	if pi.PlatformFeeCents > 0 {
		lines = append(lines, store.LedgerLine{Account: "platform_fee_revenue", Currency: pi.Currency, CreditCents: pi.PlatformFeeCents})
	}
	if pi.BeneficiaryCents > 0 {
		lines = append(lines, store.LedgerLine{Account: benAcct, Currency: pi.Currency, CreditCents: pi.BeneficiaryCents})
	} else {
		lines = append(lines, store.LedgerLine{Account: benAcct, Currency: pi.Currency, CreditCents: pi.AmountCents})
	}
	_, err := e.ledger.PostJournal(ctx, pi.TenantID, "payment", pi.ID, "Settlement "+pi.ExternalRef, lines)
	return err
}

func (e *Engine) applyToInvoice(ctx context.Context, pi *store.PaymentIntent) {
	if pi.InvoiceID == "" {
		return
	}
	inv, err := e.store.GetInvoice(ctx, pi.TenantID, pi.InvoiceID)
	if err != nil {
		return
	}
	inv.PaidCents += pi.AmountCents
	if inv.PaidCents >= inv.TotalCents {
		inv.Status = "paid"
		now := time.Now().UTC()
		inv.PaidAt = &now
	} else if inv.PaidCents > 0 {
		inv.Status = "partial"
	}
	_ = e.store.SaveInvoice(ctx, inv)
}

func (e *Engine) CreateInvoice(ctx context.Context, req CreateInvoiceRequest) (*store.Invoice, error) {
	if req.TenantID == "" || req.CustomerID == "" || len(req.Lines) == 0 {
		return nil, fmt.Errorf("tenant_id, customer_id, and invoice lines required")
	}
	var sub, vat int64
	for i := range req.Lines {
		ln := &req.Lines[i]
		if ln.Quantity <= 0 {
			ln.Quantity = 1
		}
		if ln.AmountCents == 0 {
			ln.AmountCents = ln.Quantity * ln.UnitPriceCents
		}
		lv, _ := money.CalculateKenyaVAT(ln.AmountCents, ln.VATExempt)
		sub += ln.AmountCents
		vat += lv
	}
	now := time.Now().UTC()
	dueDays := req.DueInDays
	if dueDays <= 0 {
		dueDays = 14
	}
	invNo := req.InvoiceNumber
	if invNo == "" {
		rawID, err := randID("")
		if err != nil {
			return nil, err
		}
		invNo = "INV-" + strings.ToUpper(rawID[1:9])
	}
	invID, err := randID("inv")
	if err != nil {
		return nil, err
	}
	inv := &store.Invoice{
		ID: invID, TenantID: req.TenantID, InvoiceNumber: invNo,
		CustomerID: req.CustomerID, CustomerName: req.CustomerName,
		CustomerKRAPIN: req.CustomerKRAPIN, SupplierKRAPIN: req.SupplierKRAPIN,
		Currency: "KES", Lines: req.Lines, SubtotalCents: sub, VATCents: vat, TotalCents: sub + vat,
		Status: "open", IssuedAt: now, DueAt: now.Add(time.Duration(dueDays) * 24 * time.Hour),
	}
	if err := e.store.SaveInvoice(ctx, inv); err != nil {
		return nil, err
	}
	e.log(ctx, req.TenantID, "invoice.created", "invoice", inv.ID, map[string]any{"total_cents": inv.TotalCents, "vat_cents": inv.VATCents})
	return inv, nil
}

func (e *Engine) RefundPayment(ctx context.Context, tenantID, paymentID, reason string) (*store.PaymentIntent, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	pi, err := e.store.GetPayment(ctx, tenantID, paymentID)
	if err != nil {
		return nil, err
	}
	if pi.Status != store.StatusSucceeded {
		return nil, fmt.Errorf("only succeeded payments can be refunded (status=%s)", pi.Status)
	}
	clearing := "mpesa_clearing"
	if pi.Rail == store.RailCard {
		clearing = "card_clearing"
	} else if pi.Rail == store.RailAirtelMoney {
		clearing = "airtel_clearing"
	}
	benAcct := pi.BeneficiaryAccount
	if benAcct == "" {
		benAcct = "merchant_revenue"
	}
	lines := []store.LedgerLine{
		{Account: clearing, Currency: pi.Currency, CreditCents: pi.AmountCents, Description: "Refund " + reason},
	}
	if pi.PlatformFeeCents > 0 {
		lines = append(lines, store.LedgerLine{Account: "platform_fee_revenue", Currency: pi.Currency, DebitCents: pi.PlatformFeeCents})
	}
	if pi.BeneficiaryCents > 0 {
		lines = append(lines, store.LedgerLine{Account: benAcct, Currency: pi.Currency, DebitCents: pi.BeneficiaryCents})
	} else {
		lines = append(lines, store.LedgerLine{Account: benAcct, Currency: pi.Currency, DebitCents: pi.AmountCents})
	}
	if _, err := e.ledger.PostJournal(ctx, tenantID, "refund", pi.ID, "Refund "+reason, lines); err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	pi.Status = store.StatusRefunded
	pi.RefundedAt = &now
	pi.UpdatedAt = now
	_ = e.store.SavePayment(ctx, pi)
	e.log(ctx, tenantID, "payment.refunded", "payment", pi.ID, map[string]any{"reason": reason})
	return pi, nil
}

func (e *Engine) InitiateB2CPayout(ctx context.Context, req PayoutRequest) (*store.Payout, error) {
	if req.TenantID == "" || req.RecipientID == "" {
		return nil, fmt.Errorf("tenant_id and recipient_id required")
	}
	if err := money.ValidateMpesaAmount(req.AmountCents); err != nil {
		return nil, err
	}
	msisdn, err := money.NormalizeKenyanMSISDN(req.Phone)
	if err != nil {
		return nil, err
	}
	if req.IdempotencyKey != "" {
		if ex, err := e.store.GetPayoutByIdempotencyKey(ctx, req.TenantID, req.IdempotencyKey); err == nil && ex != nil {
			return ex, nil
		}
	}
	payoutID, err := randID("po")
	if err != nil {
		return nil, err
	}
	res, err := e.b2c.SendB2C(ctx, gateway.B2CRequest{
		TenantID: req.TenantID, PayoutID: payoutID, MSISDN: msisdn,
		AmountKES: (req.AmountCents + 50) / 100, Remarks: req.Remarks,
	})
	if err != nil {
		return nil, err
	}
	src := req.SourceAccount
	if src == "" {
		src = "beneficiary:" + req.RecipientID
	}
	now := time.Now().UTC()
	status := store.PaymentStatus(res.Status)
	if status == "" {
		status = store.StatusSucceeded
	}
	po := &store.Payout{
		ID: payoutID, TenantID: req.TenantID, IdempotencyKey: req.IdempotencyKey,
		RecipientID: req.RecipientID, RecipientName: req.RecipientName, RecipientPhone: msisdn,
		SourceAccount: src, Currency: "KES", AmountCents: req.AmountCents,
		Rail: store.RailMpesaSTK, Provider: res.Provider,
		OriginatorConversationID: res.OriginatorConversationID, ExternalRef: res.ConversationID,
		Status: status, Reason: req.Remarks, CreatedAt: now, CompletedAt: &now,
	}
	if err := e.store.SavePayout(ctx, po); err != nil {
		return nil, err
	}
	if _, err := e.ledger.PostJournal(ctx, req.TenantID, "payout", po.ID, "B2C payout "+po.RecipientID, []store.LedgerLine{
		{Account: src, Currency: "KES", DebitCents: po.AmountCents},
		{Account: "mpesa_b2c_float", Currency: "KES", CreditCents: po.AmountCents},
	}); err != nil {
		return nil, err
	}
	e.log(ctx, req.TenantID, "payout.b2c.sent", "payout", po.ID, map[string]any{"recipient": po.RecipientID, "amount_cents": po.AmountCents})
	return po, nil
}

// GetLedgerTrialBalance is a convenience accessor for verifying postings.
func (e *Engine) GetLedgerTrialBalance(ctx context.Context, tenantID string) (*ledger.TrialBalance, error) {
	return e.ledger.GetTrialBalance(ctx, tenantID, "KES")
}

// GetAuditVerifier is a convenience accessor for verifying the audit chain.
func (e *Engine) GetAuditVerifier(ctx context.Context, tenantID string) (*audit.ChainVerification, error) {
	return e.audit.VerifyChain(ctx, tenantID)
}

func (e *Engine) log(ctx context.Context, tenantID, action, resType, resID string, details map[string]any) {
	if e.audit == nil {
		return
	}
	_, _ = e.audit.Record(ctx, audit.Event{
		TenantID: tenantID, ActorID: "engine", Action: action,
		ResourceType: resType, ResourceID: resID, Details: details,
	})
}

// randID never falls back to a predictable source: if the OS CSPRNG fails the
// operation fails instead of issuing guessable payment or webhook identifiers.
func randID(prefix string) (string, error) {
	b := make([]byte, 9)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("secure random ID generation failed: %w", err)
	}
	if prefix == "" {
		return hex.EncodeToString(b), nil
	}
	return prefix + "_" + hex.EncodeToString(b), nil
}
