// Package engine orchestrates M-Pesa/Card/Invoice/B2C payment workflows, replay-safe
// webhook deduplication, and automatic balanced double-entry ledger postings.
package engine

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"math"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/villefridus-ii-gitau/kenya-payments/audit"
	"github.com/villefridus-ii-gitau/kenya-payments/gateway"
	"github.com/villefridus-ii-gitau/kenya-payments/ledger"
	"github.com/villefridus-ii-gitau/kenya-payments/money"
	"github.com/villefridus-ii-gitau/kenya-payments/store"
	"github.com/villefridus-ii-gitau/kenya-payments/store/nosql"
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
// isNil treats typed-nil interfaces (for example (*MockGateway)(nil)) as
// absent, matching payments.New's behavior for direct engine.New callers.
func isNil(v any) bool {
	if v == nil {
		return true
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan:
		return rv.IsNil()
	default:
		return false
	}
}

func NewWithCapabilities(st store.Store, led *ledger.Service, aud *audit.Logger, stk gateway.STKProvider, b2c gateway.B2CProvider, card gateway.CardProvider, caps Capabilities) *Engine {
	// A nil dependency is a common integration mistake. Defaulting to an
	// in-memory store and a ledger bound to that same store keeps the engine
	// fully functional instead of panicking on the first operation.
	if isNil(st) {
		st = nosql.NewMemoryStore()
	}
	if isNil(led) {
		led = ledger.NewService(st)
	}
	if isNil(aud) {
		aud = nil
	}
	mock := gateway.NewMockGateway()
	if isNil(stk) {
		stk = mock
	}
	if isNil(b2c) {
		b2c = mock
	}
	if isNil(card) {
		card = mock
	}
	if isNil(caps.Airtel) {
		caps.Airtel = mock
	}
	if isNil(caps.STKQuery) {
		caps.STKQuery = mock
	}
	if isNil(caps.C2B) {
		caps.C2B = mock
	}
	if isNil(caps.B2B) {
		caps.B2B = mock
	}
	if isNil(caps.Reversal) {
		caps.Reversal = mock
	}
	if isNil(caps.Status) {
		caps.Status = mock
	}
	if isNil(caps.Balance) {
		caps.Balance = mock
	}
	if isNil(caps.Disbursement) {
		caps.Disbursement = mock
	}
	if isNil(caps.Refund) {
		caps.Refund = mock
	}
	if isNil(caps.AirtelTx) {
		caps.AirtelTx = mock
	}
	return &Engine{
		store: st, ledger: led, audit: aud,
		stk: stk, b2c: b2c, card: card, caps: caps, mock: mock,
	}
}

func (e *Engine) InitiateSTKPush(ctx context.Context, req STKPushRequest) (*store.PaymentIntent, error) {
	if err := e.ready(); err != nil {
		return nil, err
	}
	ctx = ctxOrBackground(ctx)
	req.TenantID = strings.TrimSpace(req.TenantID)
	req.OrderReference = strings.TrimSpace(req.OrderReference)
	req.InvoiceID = strings.TrimSpace(req.InvoiceID)
	req.BeneficiaryAccount = strings.TrimSpace(req.BeneficiaryAccount)
	req.IdempotencyKey = strings.TrimSpace(req.IdempotencyKey)
	if req.TenantID == "" || req.OrderReference == "" {
		return nil, fmt.Errorf("tenant_id and order_reference are required")
	}
	if err := validateFeeBps(req.PlatformFeeBps); err != nil {
		return nil, err
	}
	if err := money.ValidateMpesaAmount(req.AmountCents); err != nil {
		return nil, err
	}
	if err := validateWholeShillings(req.AmountCents); err != nil {
		return nil, err
	}
	msisdn, err := money.NormalizeKenyanMSISDN(req.Phone)
	if err != nil {
		return nil, err
	}
	rail, err := store.NormalizeRail(string(req.Rail))
	if err != nil {
		return nil, err
	}
	if rail != store.RailMpesaSTK && rail != store.RailAirtelMoney {
		return nil, fmt.Errorf("rail %q is not supported for STK push", req.Rail)
	}

	payID, err := randID("pay")
	if err != nil {
		return nil, err
	}
	fee, ben := money.SplitAmount(req.AmountCents, req.PlatformFeeBps)
	stkProvider := e.stk
	if rail == store.RailAirtelMoney {
		stkProvider = e.caps.Airtel
	}
	if err := e.requireProvider(stkProvider); err != nil {
		return nil, err
	}
	if err := e.requireIdempotencyKey(req.IdempotencyKey); err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	pi := &store.PaymentIntent{
		ID: payID, TenantID: req.TenantID, IdempotencyKey: req.IdempotencyKey,
		OrderReference: req.OrderReference, InvoiceID: req.InvoiceID,
		Rail: rail, Currency: "KES", AmountCents: req.AmountCents, PlatformFeeBps: req.PlatformFeeBps,
		PlatformFeeCents: fee, BeneficiaryCents: ben, BeneficiaryAccount: req.BeneficiaryAccount,
		CustomerPhone: msisdn, Status: store.StatusCreated, CreatedAt: now, UpdatedAt: now, Metadata: maps.Clone(req.Metadata),
	}
	if rail == store.RailAirtelMoney {
		pi.Provider = "airtel_money_ke"
	}
	unlock := e.dispatchLock()
	defer unlock()
	if existing, err := e.preparePayment(ctx, pi); err != nil || existing != nil {
		return existing, err
	}
	res, err := stkProvider.InitiateSTKPush(ctx, gateway.STKRequest{
		TenantID: req.TenantID, PaymentID: payID, MSISDN: msisdn,
		AmountKES: req.AmountCents / 100, AccountRef: req.OrderReference, Description: req.Description,
	})
	if err != nil {
		return nil, e.dispatchError(pi.ID, pi.IdempotencyKey != "", err)
	}
	if res == nil || strings.TrimSpace(res.CheckoutRequestID) == "" {
		err := fmt.Errorf("provider returned no checkout request ID")
		e.failReservedPayment(ctx, pi, err.Error())
		return nil, err
	}
	pi.Provider = strings.TrimSpace(res.Provider)
	if rail == store.RailAirtelMoney {
		// The mock adapter reports "mpesa"; tag from the resolved rail so an
		// Airtel payment is never reconciled as an M-Pesa payment.
		pi.Provider = "airtel_money_ke"
	}
	pi.CheckoutRequestID = strings.TrimSpace(res.CheckoutRequestID)
	pi.MerchantRequestID = strings.TrimSpace(res.MerchantRequestID)
	return e.completePaymentDispatch(ctx, pi, "payment.stk.initiated")
}

func (e *Engine) InitiateCardCheckout(ctx context.Context, req CardInitRequest) (*store.PaymentIntent, error) {
	if err := e.ready(); err != nil {
		return nil, err
	}
	ctx = ctxOrBackground(ctx)
	if err := e.requireProvider(e.card); err != nil {
		return nil, err
	}
	if err := e.requireIdempotencyKey(req.IdempotencyKey); err != nil {
		return nil, err
	}
	req.TenantID = strings.TrimSpace(req.TenantID)
	req.Email = strings.TrimSpace(req.Email)
	req.OrderReference = strings.TrimSpace(req.OrderReference)
	req.InvoiceID = strings.TrimSpace(req.InvoiceID)
	req.BeneficiaryAccount = strings.TrimSpace(req.BeneficiaryAccount)
	req.IdempotencyKey = strings.TrimSpace(req.IdempotencyKey)
	req.CallbackURL = strings.TrimSpace(req.CallbackURL)
	if req.TenantID == "" || !validateEmailAddress(req.Email) || req.AmountCents <= 0 {
		return nil, fmt.Errorf("tenant_id, a valid email, and positive amount_cents are required")
	}
	if req.CallbackURL != "" && !validCallbackURL(req.CallbackURL) {
		return nil, fmt.Errorf("callback_url must be an HTTPS URL (or HTTP on a loopback host)")
	}
	if err := validateFeeBps(req.PlatformFeeBps); err != nil {
		return nil, err
	}
	cur := strings.ToUpper(strings.TrimSpace(req.Currency))
	if cur == "" {
		cur = "KES"
	}
	if len(cur) != 3 {
		return nil, fmt.Errorf("currency %q must be a three-letter code such as KES", req.Currency)
	}
	for _, r := range cur {
		if r < 'A' || r > 'Z' {
			return nil, fmt.Errorf("currency %q must be a three-letter code such as KES", req.Currency)
		}
	}
	// The single-transaction ceiling is KES-denominated: apply it only
	// to KES card checkouts. Amounts in other currencies (UGX/TZS/...)
	// are not numerically comparable to a KES cap, and card rails are
	// otherwise governed by provider limits.
	if cur == "KES" && req.AmountCents > money.MaxMpesaSingleTxCents {
		return nil, fmt.Errorf("amount_cents exceeds the maximum of %d", money.MaxMpesaSingleTxCents)
	}
	payID, err := randID("pay")
	if err != nil {
		return nil, err
	}
	fee, ben := money.SplitAmount(req.AmountCents, req.PlatformFeeBps)
	now := time.Now().UTC()
	pi := &store.PaymentIntent{
		ID: payID, TenantID: req.TenantID, IdempotencyKey: req.IdempotencyKey,
		OrderReference: req.OrderReference, InvoiceID: req.InvoiceID,
		Rail: store.RailCard, Currency: cur,
		AmountCents: req.AmountCents, PlatformFeeBps: req.PlatformFeeBps,
		PlatformFeeCents: fee, BeneficiaryCents: ben, BeneficiaryAccount: req.BeneficiaryAccount,
		CustomerEmail: req.Email, Status: store.StatusCreated, CreatedAt: now, UpdatedAt: now,
	}
	reference := firstNonBlank(req.OrderReference, payID)
	if card, ok := e.card.(*gateway.CardGateway); ok && card.Name() == "paystack" {
		reference = gateway.PaystackReference(payID)
		pi.Provider, pi.CheckoutRequestID = "paystack", reference
	}
	unlock := e.dispatchLock()
	defer unlock()
	if existing, err := e.preparePayment(ctx, pi); err != nil || existing != nil {
		return existing, err
	}
	res, err := e.card.InitCheckout(ctx, gateway.CardCheckoutRequest{
		TenantID: req.TenantID, PaymentID: payID, Email: req.Email,
		AmountCents: req.AmountCents, Currency: cur, Reference: reference, CallbackURL: req.CallbackURL,
	})
	if err != nil {
		return nil, e.dispatchError(pi.ID, pi.IdempotencyKey != "", err)
	}
	if res == nil || strings.TrimSpace(res.Reference) == "" {
		err := fmt.Errorf("provider returned no card checkout reference")
		e.failReservedPayment(ctx, pi, err.Error())
		return nil, err
	}
	pi.Provider = strings.TrimSpace(res.Provider)
	pi.CheckoutURL = strings.TrimSpace(res.CheckoutURL)
	pi.CheckoutRequestID = strings.TrimSpace(res.Reference)
	return e.completePaymentDispatch(ctx, pi, "payment.card.initiated")
}

func (e *Engine) completePaymentDispatch(ctx context.Context, pi *store.PaymentIntent, action string) (*store.PaymentIntent, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	pi.Status, pi.UpdatedAt = store.StatusPending, time.Now().UTC()
	result := pi
	err := e.update(ctx, func(ctx context.Context) error {
		result = pi
		if pi.IdempotencyKey != "" && e.reserver() != nil {
			current, err := e.store.GetPayment(ctx, pi.TenantID, pi.ID)
			if err != nil {
				return err
			}
			if current != nil && current.Status != store.StatusCreated {
				current.CheckoutRequestID, current.MerchantRequestID = pi.CheckoutRequestID, pi.MerchantRequestID
				current.CheckoutURL = pi.CheckoutURL
				current.Provider, current.UpdatedAt = pi.Provider, time.Now().UTC()
				result = current
			}
		}
		if err := e.store.SavePayment(ctx, result); err != nil {
			return err
		}
		return e.log(ctx, pi.TenantID, action, "payment", pi.ID, map[string]any{"amount_cents": pi.AmountCents, "order_ref": pi.OrderReference})
	})
	if err != nil {
		return nil, fmt.Errorf("%w (id %s): %w", ErrOperationPending, pi.ID, err)
	}
	return result, nil
}

// HandleMpesaSTKCallback settles or fails an STK PaymentIntent with replay deduplication
// and posts balanced double-entry ledger entries once upon success.
func (e *Engine) HandleMpesaSTKCallback(ctx context.Context, rawBody []byte) (*store.PaymentIntent, bool, error) {
	if err := e.ready(); err != nil {
		return nil, false, err
	}
	ctx = ctxOrBackground(ctx)
	parsed, err := gateway.ParseSTKCallback(rawBody)
	if err != nil {
		return nil, false, err
	}
	return updateWebhook(e, ctx, func(ctx context.Context) (*store.PaymentIntent, bool, error) {
		return e.handleMpesaSTKCallback(ctx, parsed)
	})
}

func (e *Engine) handleMpesaSTKCallback(ctx context.Context, parsed *gateway.ParsedSTKCallback) (*store.PaymentIntent, bool, error) {
	// Include the outcome and receipt to distinguish exact redeliveries.
	eventKey := fmt.Sprintf("mpesa_stk::%s::%d::%s", parsed.CheckoutRequestID, parsed.ResultCode, parsed.MpesaReceipt)
	pi, err := e.store.GetPaymentByCheckoutRequestID(ctx, parsed.CheckoutRequestID)
	if err != nil || pi == nil {
		if err == nil {
			err = store.ErrNotFound
		}
		return nil, false, err
	}
	if pi.Rail != store.RailMpesaSTK || (parsed.MerchantRequestID != "" && pi.MerchantRequestID != "" && parsed.MerchantRequestID != pi.MerchantRequestID) {
		return nil, false, store.ErrNotFound
	}
	if dup, err := e.store.HasWebhookEvent(ctx, "mpesa_stk", eventKey); err != nil || dup {
		return pi, dup, err
	}
	if pi.Status == store.StatusSucceeded {
		if parsed.ResultCode == 0 && pi.ExternalRef == pi.CheckoutRequestID && parsed.MpesaReceipt != "" {
			if err := validateCallbackAmount(pi.AmountCents, parsed.AmountKES); err != nil {
				return nil, false, err
			}
			pi.ExternalRef, pi.UpdatedAt = parsed.MpesaReceipt, time.Now().UTC()
			if err := e.store.SavePayment(ctx, pi); err != nil {
				return nil, false, err
			}
		}
		return pi, true, nil
	}
	if pi.Status == store.StatusRefunded || pi.Status == store.StatusReversed || pi.Status == store.StatusFailed {
		return nil, false, fmt.Errorf("payment %s is %s; late callback cannot change its state", pi.ID, pi.Status)
	}

	now := time.Now().UTC()
	pi.UpdatedAt = now
	if parsed.ResultCode == 0 {
		// A successful Daraja callback always carries Amount, the Mpesa
		// receipt number and the payer phone. Settling without them
		// (the old optional-metadata behavior) booked the stored amount
		// with no verification against what the provider reported.
		cbErr := validateCallbackAmount(pi.AmountCents, parsed.AmountKES)
		if cbErr == nil && !parsed.AmountPresent {
			cbErr = fmt.Errorf("%w: success callback is missing Amount", money.ErrAmountMismatch)
		}
		if cbErr == nil && strings.TrimSpace(parsed.MpesaReceipt) == "" {
			cbErr = fmt.Errorf("%w: success callback is missing MpesaReceiptNumber", money.ErrAmountMismatch)
		}
		if cbErr == nil && strings.TrimSpace(parsed.PhoneNumber) != "" {
			phone, perr := money.NormalizeKenyanMSISDN(parsed.PhoneNumber)
			if perr != nil || phone != pi.CustomerPhone {
				cbErr = fmt.Errorf("%w: callback phone does not match the payment phone", money.ErrAmountMismatch)
			}
		}
		if cbErr != nil {
			pi.Status = store.StatusFailed
			pi.FailureReason = cbErr.Error()
			if saveErr := e.store.SavePayment(ctx, pi); saveErr != nil {
				return nil, false, saveErr
			}
			return nil, false, cbErr
		}
		if err := e.settlePayment(ctx, pi, parsed.MpesaReceipt); err != nil {
			return nil, false, err
		}
	} else {
		pi.Status = store.StatusFailed
		pi.FailureReason = parsed.ResultDesc
		if err := e.store.SavePayment(ctx, pi); err != nil {
			return nil, false, err
		}
		if err := e.log(ctx, pi.TenantID, "payment.failed", "payment", pi.ID, map[string]any{"reason": pi.FailureReason}); err != nil {
			return nil, false, err
		}
	}
	// Only mark the event as handled once all side effects have succeeded, so
	// a transient storage failure does not permanently drop the webhook.
	if err := e.saveWebhookEvent(ctx, pi.TenantID, "mpesa_stk", eventKey); err != nil {
		return nil, false, err
	}
	return pi, false, nil
}

func (e *Engine) postSettlementLedger(ctx context.Context, pi *store.PaymentIntent) error {
	// Settlement journals are keyed by payment ID; a retry after a partial
	// failure must not post the same money movement twice.
	if existing, err := e.findJournal(ctx, pi.TenantID, "payment", pi.ID); err != nil || existing != nil {
		return err
	}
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
	if beneficiary := pi.AmountCents - pi.PlatformFeeCents; beneficiary > 0 {
		lines = append(lines, store.LedgerLine{Account: benAcct, Currency: pi.Currency, CreditCents: beneficiary})
	}
	return e.postJournalIdempotent(ctx, pi.TenantID, "payment", pi.ID, "Settlement "+pi.ExternalRef, lines)
}

// validateInvoiceCapacity rejects a settlement that would overpay its linked
// invoice before any state (payment status, journal) is made durable.
func (e *Engine) validateInvoiceCapacity(ctx context.Context, pi *store.PaymentIntent) error {
	if pi.InvoiceID == "" || pi.AmountCents <= 0 {
		return nil
	}
	inv, err := e.store.GetInvoice(ctx, pi.TenantID, pi.InvoiceID)
	if errors.Is(err, store.ErrNotFound) || (err == nil && inv == nil) {
		return nil
	}
	if err != nil {
		return err
	}
	paid, err := addCents(inv.PaidCents, pi.AmountCents, "invoice paid amount")
	if err != nil {
		return err
	}
	if paid > inv.TotalCents {
		return fmt.Errorf("%w: payment %d cents would overpay invoice %s (paid %d of %d)", money.ErrAmountMismatch, pi.AmountCents, inv.ID, inv.PaidCents, inv.TotalCents)
	}
	return nil
}

func (e *Engine) applyToInvoice(ctx context.Context, pi *store.PaymentIntent) error {
	if pi.InvoiceID == "" || pi.AmountCents <= 0 {
		return nil
	}
	inv, err := e.store.GetInvoice(ctx, pi.TenantID, pi.InvoiceID)
	if errors.Is(err, store.ErrNotFound) || (err == nil && inv == nil) {
		return nil // the payment simply has no linked invoice
	}
	if err != nil {
		return err
	}
	paid, err := addCents(inv.PaidCents, pi.AmountCents, "invoice paid amount")
	if err != nil {
		return err
	}
	if paid > inv.TotalCents {
		return fmt.Errorf("%w: payment exceeds invoice total", money.ErrAmountMismatch)
	}
	inv.PaidCents = paid
	if inv.PaidCents >= inv.TotalCents {
		inv.Status = "paid"
		now := time.Now().UTC()
		inv.PaidAt = &now
	} else if inv.PaidCents > 0 {
		inv.Status = "partial"
	}
	return e.store.SaveInvoice(ctx, inv)
}

func (e *Engine) CreateInvoice(ctx context.Context, req CreateInvoiceRequest) (*store.Invoice, error) {
	if err := e.ready(); err != nil {
		return nil, err
	}
	ctx = ctxOrBackground(ctx)
	req.TenantID = strings.TrimSpace(req.TenantID)
	req.CustomerID = strings.TrimSpace(req.CustomerID)
	req.CustomerName = strings.TrimSpace(req.CustomerName)
	req.InvoiceNumber = strings.TrimSpace(req.InvoiceNumber)
	req.CustomerKRAPIN = strings.TrimSpace(req.CustomerKRAPIN)
	req.SupplierKRAPIN = strings.TrimSpace(req.SupplierKRAPIN)
	if req.TenantID == "" || req.CustomerID == "" || len(req.Lines) == 0 {
		return nil, fmt.Errorf("tenant_id, customer_id, and invoice lines required")
	}
	if len(req.Lines) > 10000 {
		return nil, fmt.Errorf("invoice has %d lines, maximum is 10000", len(req.Lines))
	}
	if req.CustomerKRAPIN != "" && !validKRAPIN(req.CustomerKRAPIN) {
		return nil, fmt.Errorf("customer_kra_pin %q is not a valid KRA PIN", req.CustomerKRAPIN)
	}
	if req.SupplierKRAPIN != "" && !validKRAPIN(req.SupplierKRAPIN) {
		return nil, fmt.Errorf("supplier_kra_pin %q is not a valid KRA PIN", req.SupplierKRAPIN)
	}
	if req.DueInDays < 0 || req.DueInDays > 3650 {
		return nil, fmt.Errorf("due_in_days must be between 0 and 3650")
	}
	// Normalize a copy so callers never find their request slice mutated.
	lines := make([]store.InvoiceLine, len(req.Lines))
	copy(lines, req.Lines)
	var sub, vat int64
	for i := range lines {
		ln := &lines[i]
		if ln.Quantity < 0 {
			return nil, fmt.Errorf("invoice line %d has a negative quantity", i+1)
		}
		if ln.Quantity == 0 {
			ln.Quantity = 1
		}
		if ln.UnitPriceCents < 0 {
			return nil, fmt.Errorf("invoice line %d has a negative unit price", i+1)
		}
		if ln.AmountCents == 0 {
			if ln.UnitPriceCents > math.MaxInt64/ln.Quantity {
				return nil, fmt.Errorf("invoice line %d amount overflows", i+1)
			}
			ln.AmountCents = ln.Quantity * ln.UnitPriceCents
		}
		if ln.AmountCents < 0 {
			return nil, fmt.Errorf("invoice line %d has a negative amount", i+1)
		}
		lv, _ := money.CalculateKenyaVAT(ln.AmountCents, ln.VATExempt)
		var err error
		sub, err = addCents(sub, ln.AmountCents, "invoice subtotal")
		if err != nil {
			return nil, err
		}
		vat, err = addCents(vat, lv, "invoice VAT")
		if err != nil {
			return nil, err
		}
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
	total, err := addCents(sub, vat, "invoice total")
	if err != nil {
		return nil, err
	}
	invID, err := randID("inv")
	if err != nil {
		return nil, err
	}
	inv := &store.Invoice{
		ID: invID, TenantID: req.TenantID, InvoiceNumber: invNo,
		CustomerID: req.CustomerID, CustomerName: req.CustomerName,
		CustomerKRAPIN: req.CustomerKRAPIN, SupplierKRAPIN: req.SupplierKRAPIN,
		Currency: "KES", Lines: lines, SubtotalCents: sub, VATCents: vat, TotalCents: total,
		Status: "open", IssuedAt: now, DueAt: now.Add(time.Duration(dueDays) * 24 * time.Hour),
	}
	if err := e.store.SaveInvoice(ctx, inv); err != nil {
		return nil, err
	}
	if err := e.log(ctx, req.TenantID, "invoice.created", "invoice", inv.ID, map[string]any{"total_cents": inv.TotalCents, "vat_cents": inv.VATCents}); err != nil {
		return nil, err
	}
	return inv, nil
}

func (e *Engine) RefundPayment(ctx context.Context, tenantID, paymentID, reason string) (*store.PaymentIntent, error) {
	if err := e.ready(); err != nil {
		return nil, err
	}
	ctx = ctxOrBackground(ctx)
	tenantID, paymentID = strings.TrimSpace(tenantID), strings.TrimSpace(paymentID)
	reason = strings.TrimSpace(reason)
	if tenantID == "" || paymentID == "" {
		return nil, fmt.Errorf("tenant_id and payment_id are required")
	}
	if reason == "" {
		return nil, fmt.Errorf("reason is required for a refund")
	}
	if len(reason) > 500 {
		return nil, fmt.Errorf("reason must be at most 500 characters")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	var payment *store.PaymentIntent
	err := e.update(ctx, func(ctx context.Context) error {
		var err error
		payment, err = e.refundPayment(ctx, tenantID, paymentID, reason)
		return err
	})
	if err != nil {
		return nil, err
	}
	return payment, nil
}

func (e *Engine) refundPayment(ctx context.Context, tenantID, paymentID, reason string) (*store.PaymentIntent, error) {
	pi, err := e.store.GetPayment(ctx, tenantID, paymentID)
	if err != nil {
		return nil, err
	}
	if pi == nil { // a store returning (nil, nil) must not panic settlement
		return nil, store.ErrNotFound
	}
	if pi.Status == store.StatusRefunded {
		return pi, nil
	}
	if pi.PendingReversalID != "" {
		return nil, ErrOperationPending
	}
	if pi.Status != store.StatusSucceeded || pi.ReversedCents != 0 {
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
	if beneficiary := pi.AmountCents - pi.PlatformFeeCents; beneficiary > 0 {
		lines = append(lines, store.LedgerLine{Account: benAcct, Currency: pi.Currency, DebitCents: beneficiary})
	}
	if err := e.postJournalIdempotent(ctx, tenantID, "refund", pi.ID, "Refund "+reason, lines); err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	pi.Status = store.StatusRefunded
	pi.RefundedAt = &now
	pi.UpdatedAt = now
	if err := e.store.SavePayment(ctx, pi); err != nil {
		return nil, err
	}
	if err := e.log(ctx, tenantID, "payment.refunded", "payment", pi.ID, map[string]any{"reason": reason}); err != nil {
		return nil, err
	}
	return pi, nil
}

func (e *Engine) InitiateB2CPayout(ctx context.Context, req PayoutRequest) (*store.Payout, error) {
	if err := e.ready(); err != nil {
		return nil, err
	}
	ctx = ctxOrBackground(ctx)
	if err := e.requireProvider(e.b2c); err != nil {
		return nil, err
	}
	if err := e.requireIdempotencyKey(req.IdempotencyKey); err != nil {
		return nil, err
	}
	req.TenantID, req.RecipientID = strings.TrimSpace(req.TenantID), strings.TrimSpace(req.RecipientID)
	req.IdempotencyKey = strings.TrimSpace(req.IdempotencyKey)
	req.RecipientName = strings.TrimSpace(req.RecipientName)
	req.SourceAccount = strings.TrimSpace(req.SourceAccount)
	if req.TenantID == "" || req.RecipientID == "" {
		return nil, fmt.Errorf("tenant_id and recipient_id required")
	}
	if err := money.ValidateMpesaAmount(req.AmountCents); err != nil {
		return nil, err
	}
	if err := validateWholeShillings(req.AmountCents); err != nil {
		return nil, err
	}
	msisdn, err := money.NormalizeKenyanMSISDN(req.Phone)
	if err != nil {
		return nil, err
	}
	payoutID, err := randID("po")
	if err != nil {
		return nil, err
	}
	po := &store.Payout{
		ID: payoutID, TenantID: req.TenantID, IdempotencyKey: req.IdempotencyKey,
		RecipientID: req.RecipientID, RecipientName: req.RecipientName, RecipientPhone: msisdn,
		SourceAccount: firstNonBlank(req.SourceAccount, "beneficiary:"+req.RecipientID),
		Currency:      "KES", AmountCents: req.AmountCents, Rail: store.RailMpesaSTK,
		OriginatorConversationID: payoutID, Status: store.StatusCreated, Reason: req.Remarks, CreatedAt: time.Now().UTC(),
	}
	unlock := e.dispatchLock()
	defer unlock()
	if existing, err := e.preparePayout(ctx, po); err != nil || existing != nil {
		return existing, err
	}
	res, err := e.b2c.SendB2C(ctx, gateway.B2CRequest{
		TenantID: req.TenantID, PayoutID: payoutID, MSISDN: msisdn,
		AmountKES: req.AmountCents / 100, Remarks: req.Remarks,
	})
	if err != nil {
		return nil, e.dispatchError(po.ID, true, err)
	}
	if res == nil {
		err := fmt.Errorf("provider returned no payout response")
		e.failReservedPayout(ctx, po, err.Error())
		return nil, err
	}
	po.Provider, po.ExternalRef = strings.TrimSpace(res.Provider), strings.TrimSpace(res.ConversationID)
	po.OriginatorConversationID = firstNonBlank(res.OriginatorConversationID, payoutID)
	return e.completePayoutDispatch(ctx, po, res.Status, "payout.b2c.sent")
}

// GetLedgerTrialBalance is a convenience accessor for verifying postings.
func (e *Engine) GetLedgerTrialBalance(ctx context.Context, tenantID string) (*ledger.TrialBalance, error) {
	if err := e.ready(); err != nil {
		return nil, err
	}
	ctx = ctxOrBackground(ctx)
	if e == nil || e.ledger == nil {
		return nil, fmt.Errorf("ledger is not configured")
	}
	return e.ledger.GetTrialBalance(ctx, tenantID, "KES")
}

// GetAuditVerifier is a convenience accessor for verifying the audit chain.
func (e *Engine) GetAuditVerifier(ctx context.Context, tenantID string) (*audit.ChainVerification, error) {
	if err := e.ready(); err != nil {
		return nil, err
	}
	ctx = ctxOrBackground(ctx)
	if e == nil || e.audit == nil {
		return nil, fmt.Errorf("audit logger is not configured")
	}
	return e.audit.VerifyChain(ctx, tenantID)
}

func (e *Engine) log(ctx context.Context, tenantID, action, resType, resID string, details map[string]any) error {
	if e.audit == nil {
		return nil
	}
	_, err := e.audit.Record(ctx, audit.Event{
		TenantID: tenantID, ActorID: "engine", Action: action,
		ResourceType: resType, ResourceID: resID, Details: details,
	})
	return err
}

// postJournalIdempotent treats a unique-key conflict as "another process
// already posted this journal" so concurrent refunds/payouts/reversals remain
// safe across connections.
func (e *Engine) postJournalIdempotent(ctx context.Context, tenantID, refType, refID, memo string, lines []store.LedgerLine) error {
	_, err := e.ledger.PostJournal(ctx, tenantID, refType, refID, memo, lines)
	if errors.Is(err, store.ErrAlreadyExists) {
		if existing, lookupErr := e.findJournal(ctx, tenantID, refType, refID); lookupErr != nil || existing != nil {
			return lookupErr
		}
	}
	return err
}

// saveWebhookEvent is called only after a webhook's side effects have
// succeeded, so a transient failure never marks an undelivered event as
// handled. Its error is propagated so retries are not silently dropped.
func (e *Engine) saveWebhookEvent(ctx context.Context, tenantID, provider, eventKey string) error {
	id, err := randID("wh")
	if err != nil {
		return err
	}
	return e.store.SaveWebhookEvent(ctx, &store.WebhookRecord{
		ID: id, TenantID: tenantID, Provider: provider, EventKey: eventKey, ReceivedAt: time.Now().UTC(),
	})
}

// validateWholeShillings keeps the amount sent to Daraja/Airtel (whole KES)
// identical to the cents stored in the payment intent and ledger. Without it a
// payment of KES 1500.50 was stored as 150050 cents but sent as KES 1500.
func validateWholeShillings(cents int64) error {
	if cents%100 != 0 {
		return fmt.Errorf("%w: got %s", money.ErrNonWholeShilling, money.Format(cents, "KES"))
	}
	return nil
}

// validateCallbackAmount rejects a successful callback whose reported amount
// differs from the amount booked for the payment.
func validateCallbackAmount(cents int64, reportedKES float64) error {
	if math.IsNaN(reportedKES) || math.IsInf(reportedKES, 0) {
		return fmt.Errorf("%w: non-finite callback amount %v", money.ErrAmountMismatch, reportedKES)
	}
	if reportedKES <= 0 {
		return nil // optional metadata; absence is not a mismatch
	}
	expected := float64(cents) / 100
	if math.Abs(reportedKES-expected) > 0.005 {
		return fmt.Errorf("%w: callback %.2f KES, stored %.2f KES", money.ErrAmountMismatch, reportedKES, expected)
	}
	return nil
}

// validateFeeBps rejects marketplace fees outside 0..10000 basis points. Values
// outside that range used to be silently clamped by SplitAmount, taking the
// whole payment or ignoring the fee without telling the caller.
func validateFeeBps(bps int) error {
	if bps < 0 || bps > 10000 {
		return fmt.Errorf("platform_fee_bps must be between 0 and 10000 (got %d)", bps)
	}
	return nil
}

// addCents performs checked int64 addition for monetary values.
func addCents(a, b int64, what string) (int64, error) {
	if b > 0 && a > math.MaxInt64-b {
		return 0, fmt.Errorf("%s overflows int64 cents", what)
	}
	if b < 0 && a < math.MinInt64-b {
		return 0, fmt.Errorf("%s overflows int64 cents", what)
	}
	return a + b, nil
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
