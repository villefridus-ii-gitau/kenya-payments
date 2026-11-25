package engine

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/kenya-payments/kenya-payments/gateway"
	"github.com/kenya-payments/kenya-payments/money"
	"github.com/kenya-payments/kenya-payments/store"
)

// ---------------------------------------------------------------------------
// M-Pesa extended endpoints.
// ---------------------------------------------------------------------------

// QuerySTKPush checks an STK prompt and settles the linked payment when the
// provider reports ResultCode 0, without waiting for the webhook.
func (e *Engine) QuerySTKPush(ctx context.Context, tenantID, checkoutID string) (*gateway.STKQueryResponse, error) {
	if tenantID == "" || strings.TrimSpace(checkoutID) == "" {
		return nil, fmt.Errorf("tenant_id and checkout_request_id are required")
	}
	res, err := e.caps.STKQuery.QuerySTKPush(ctx, checkoutID)
	if err != nil {
		return nil, err
	}
	if res.Settled {
		if pi, err := e.store.GetPaymentByCheckoutRequestID(ctx, checkoutID); err == nil && pi.Status != store.StatusSucceeded {
			if err := e.settlePayment(ctx, pi, pi.ExternalRef); err != nil {
				return nil, err
			}
		}
	}
	e.log(ctx, tenantID, "mpesa.stk.queried", "payment", checkoutID, map[string]any{"result_code": res.ResultCode})
	return res, nil
}

// RegisterC2BURLs registers Daraja C2B confirmation/validation callbacks.
func (e *Engine) RegisterC2BURLs(ctx context.Context, req gateway.C2BRegisterRequest) (*gateway.C2BRegisterResponse, error) {
	if req.TenantID == "" {
		return nil, fmt.Errorf("tenant_id is required")
	}
	res, err := e.caps.C2B.RegisterC2BURLs(ctx, req)
	if err != nil {
		return nil, err
	}
	e.log(ctx, req.TenantID, "mpesa.c2b.registered", "webhook", res.OriginatorConversationID, map[string]any{"response_code": res.ResponseCode})
	return res, nil
}

// SimulateC2B injects a sandbox C2B transaction.
func (e *Engine) SimulateC2B(ctx context.Context, req gateway.C2BSimulateRequest) (*gateway.C2BSimulateResponse, error) {
	if req.TenantID == "" {
		return nil, fmt.Errorf("tenant_id is required")
	}
	if err := money.ValidateMpesaAmount(req.AmountCents); err != nil {
		return nil, err
	}
	res, err := e.caps.C2B.SimulateC2B(ctx, req)
	if err != nil {
		return nil, err
	}
	e.log(ctx, req.TenantID, "mpesa.c2b.simulated", "payment", res.ConversationID, map[string]any{"amount_cents": req.AmountCents})
	return res, nil
}

// HandleC2BCallback settles an inbound customer-pay-bill payment. Replays are
// ignored using the immutable webhook event ledger.
func (e *Engine) HandleC2BCallback(ctx context.Context, tenantID string, raw []byte) (*store.PaymentIntent, bool, error) {
	cb, err := gateway.ParseC2BCallback(raw)
	if err != nil {
		return nil, false, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if tenantID == "" {
		tenantID = "default"
	}
	eventKey := "mpesa_c2b::" + cb.TransactionID
	if dup, _ := e.store.HasWebhookEvent(ctx, "mpesa_c2b", eventKey); dup {
		pi, err := e.findPaymentByRef(ctx, tenantID, cb.TransactionID, cb.BillRefNumber)
		return pi, true, err
	}
	pi, err := e.findPaymentByRef(ctx, tenantID, cb.TransactionID, cb.BillRefNumber)
	if err != nil || pi == nil {
		payID, err := randID("pay")
		if err != nil {
			return nil, false, err
		}
		phone, _ := money.NormalizeKenyanMSISDN(cb.MSISDN)
		now := time.Now().UTC()
		pi = &store.PaymentIntent{
			ID: payID, TenantID: tenantID, OrderReference: firstNonBlank(cb.BillRefNumber, cb.InvoiceNumber, cb.TransactionID),
			Rail: store.RailMpesaC2B, Provider: "mpesa_daraja", Currency: "KES",
			AmountCents: cb.AmountCents, CustomerPhone: phone, Status: store.StatusPending,
			CreatedAt: now, UpdatedAt: now,
		}
		if err := e.store.SavePayment(ctx, pi); err != nil {
			return nil, false, err
		}
	}
	whID, err := randID("wh")
	if err != nil {
		return nil, false, err
	}
	_ = e.store.SaveWebhookEvent(ctx, &store.WebhookRecord{
		ID: whID, TenantID: pi.TenantID, Provider: "mpesa_c2b", EventKey: eventKey, ReceivedAt: time.Now().UTC(),
	})
	if err := e.settlePayment(ctx, pi, cb.TransactionID); err != nil {
		return nil, false, err
	}
	return pi, false, nil
}

// HandleB2CResult updates a payout from a Daraja B2C result callback.
func (e *Engine) HandleB2CResult(ctx context.Context, tenantID string, raw []byte) (*store.Payout, bool, error) {
	result, err := gateway.ParseB2CResult(raw)
	if err != nil {
		return nil, false, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if tenantID == "" {
		tenantID = "default"
	}
	eventKey := "mpesa_b2c_result::" + firstNonBlank(result.OriginatorConversationID, result.ConversationID, result.TransactionID)
	if dup, _ := e.store.HasWebhookEvent(ctx, "mpesa_b2c_result", eventKey); dup {
		return nil, true, nil
	}
	list, err := e.store.ListPayouts(ctx, store.Filter{TenantID: tenantID})
	if err != nil {
		return nil, false, err
	}
	var found *store.Payout
	for _, p := range list {
		if p.OriginatorConversationID == result.OriginatorConversationID || p.ExternalRef == result.ConversationID {
			found = p
			break
		}
	}
	whID, err := randID("wh")
	if err != nil {
		return nil, false, err
	}
	_ = e.store.SaveWebhookEvent(ctx, &store.WebhookRecord{
		ID: whID, TenantID: tenantID, Provider: "mpesa_b2c_result", EventKey: eventKey, ReceivedAt: time.Now().UTC(),
	})
	if found == nil {
		return nil, false, store.ErrNotFound
	}
	now := time.Now().UTC()
	if result.Succeeded() {
		found.Status, found.ExternalRef, found.CompletedAt = store.StatusSucceeded, result.TransactionID, &now
	} else {
		found.Status, found.Reason = store.StatusFailed, result.ResultDesc
	}
	if err := e.store.SavePayout(ctx, found); err != nil {
		return nil, false, err
	}
	e.log(ctx, tenantID, "payout.b2c.result", "payout", found.ID, map[string]any{"result_code": result.ResultCode})
	return found, false, nil
}

// HandleReversalResult finalizes a reversal and posts its balancing journal.
func (e *Engine) HandleReversalResult(ctx context.Context, tenantID string, raw []byte) (*store.PaymentIntent, bool, error) {
	result, err := gateway.ParseReversalResult(raw)
	if err != nil {
		return nil, false, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if tenantID == "" {
		tenantID = "default"
	}
	eventKey := "mpesa_reversal::" + firstNonBlank(result.TransactionID, result.ConversationID)
	if dup, _ := e.store.HasWebhookEvent(ctx, "mpesa_reversal", eventKey); dup {
		return nil, true, nil
	}
	pi, err := e.findPaymentByRef(ctx, tenantID, result.TransactionID, "")
	if err != nil || pi == nil {
		return nil, false, store.ErrNotFound
	}
	whID, err := randID("wh")
	if err != nil {
		return nil, false, err
	}
	_ = e.store.SaveWebhookEvent(ctx, &store.WebhookRecord{
		ID: whID, TenantID: tenantID, Provider: "mpesa_reversal", EventKey: eventKey, ReceivedAt: time.Now().UTC(),
	})
	if !result.Succeeded() || pi.Status == store.StatusReversed {
		return pi, false, nil
	}
	if err := e.reversePayment(ctx, pi, "Daraja reversal result"); err != nil {
		return nil, false, err
	}
	return pi, false, nil
}

// ReversePayment initiates and books a full or partial M-Pesa reversal.
func (e *Engine) ReversePayment(ctx context.Context, req gateway.ReversalRequest) (*store.PaymentIntent, error) {
	if req.TenantID == "" || strings.TrimSpace(req.TransactionID) == "" {
		return nil, fmt.Errorf("tenant_id and transaction_id are required")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	pi, err := e.findPaymentByRef(ctx, req.TenantID, req.TransactionID, "")
	if err != nil || pi == nil {
		return nil, store.ErrNotFound
	}
	if pi.Status == store.StatusReversed {
		return pi, nil
	}
	if pi.Status != store.StatusSucceeded {
		return nil, fmt.Errorf("only succeeded payments can be reversed (status=%s)", pi.Status)
	}
	if _, err := e.caps.Reversal.Reverse(ctx, req); err != nil {
		return nil, err
	}
	if err := e.reversePayment(ctx, pi, firstNonBlank(req.Remarks, "Reversal")); err != nil {
		return nil, err
	}
	e.log(ctx, req.TenantID, "mpesa.payment.reversed", "payment", pi.ID, map[string]any{"transaction_id": req.TransactionID})
	return pi, nil
}

// InitiateB2B posts an M-Pesa business-to-business transfer and its journal.
func (e *Engine) InitiateB2B(ctx context.Context, req gateway.B2BRequest) (*gateway.B2BResponse, error) {
	if req.TenantID == "" || req.RecipientShortCode == "" {
		return nil, fmt.Errorf("tenant_id and recipient_short_code are required")
	}
	if err := money.ValidateMpesaAmount(req.AmountCents); err != nil {
		return nil, err
	}
	if req.OriginatorConversationID == "" {
		id, err := randID("b2b")
		if err != nil {
			return nil, err
		}
		req.OriginatorConversationID = id
	}
	res, err := e.caps.B2B.SendB2B(ctx, req)
	if err != nil {
		return nil, err
	}
	if _, err := e.ledger.PostJournal(ctx, req.TenantID, "b2b", req.OriginatorConversationID, "B2B transfer", []store.LedgerLine{
		{Account: "mpesa_working_capital", Currency: "KES", DebitCents: req.AmountCents},
		{Account: "b2b_recipient:" + req.RecipientShortCode, Currency: "KES", CreditCents: req.AmountCents},
	}); err != nil {
		return nil, err
	}
	e.log(ctx, req.TenantID, "mpesa.b2b.sent", "transfer", req.OriginatorConversationID, map[string]any{"amount_cents": req.AmountCents})
	return res, nil
}

// TransactionStatus queries an M-Pesa transaction.
func (e *Engine) TransactionStatus(ctx context.Context, req gateway.TransactionStatusRequest) (*gateway.TransactionStatusResponse, error) {
	if req.TenantID == "" || req.TransactionID == "" {
		return nil, fmt.Errorf("tenant_id and transaction_id are required")
	}
	res, err := e.caps.Status.TransactionStatus(ctx, req)
	if err != nil {
		return nil, err
	}
	e.log(ctx, req.TenantID, "mpesa.status.queried", "payment", req.TransactionID, map[string]any{"response_code": res.ResponseCode})
	return res, nil
}

// AccountBalance queries the M-Pesa working account balance.
func (e *Engine) AccountBalance(ctx context.Context, req gateway.AccountBalanceRequest) (*gateway.AccountBalanceResponse, error) {
	if req.TenantID == "" {
		return nil, fmt.Errorf("tenant_id is required")
	}
	res, err := e.caps.Balance.AccountBalance(ctx, req)
	if err != nil {
		return nil, err
	}
	e.log(ctx, req.TenantID, "mpesa.balance.queried", "account", "working_capital", map[string]any{"response_code": res.ResponseCode})
	return res, nil
}

// ---------------------------------------------------------------------------
// Airtel Money endpoints.
// ---------------------------------------------------------------------------

// InitiateAirtelPayout disburses funds via Airtel Money and books the journal.
func (e *Engine) InitiateAirtelPayout(ctx context.Context, req gateway.AirtelPayoutRequest) (*store.Payout, error) {
	if req.TenantID == "" || req.RecipientID == "" {
		return nil, fmt.Errorf("tenant_id and payout_id/recipient are required")
	}
	if err := money.ValidateMpesaAmount(req.AmountCents); err != nil {
		return nil, err
	}
	phone, err := money.NormalizeKenyanMSISDN(req.MSISDN)
	if err != nil {
		return nil, err
	}
	if req.IdempotencyKey != "" {
		if ex, err := e.store.GetPayoutByIdempotencyKey(ctx, req.TenantID, req.IdempotencyKey); err == nil && ex != nil {
			return ex, nil
		}
	}
	res, err := e.caps.Disbursement.Disburse(ctx, req)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	status := store.PaymentStatus(res.Status)
	if status == "" {
		status = store.StatusSucceeded
	}
	po := &store.Payout{
		ID: firstNonBlank(req.PayoutID, res.ReferenceID), TenantID: req.TenantID,
		IdempotencyKey: req.IdempotencyKey,
		RecipientID:    req.RecipientID, RecipientPhone: phone,
		SourceAccount: firstNonBlank(req.SourceAccount, "airtel_float"),
		Currency:      "KES", AmountCents: req.AmountCents, Rail: store.RailAirtelMoney,
		Provider: "airtel_money_ke", ExternalRef: res.TransactionID,
		Status: status, Reason: req.Remarks, CreatedAt: now, CompletedAt: &now,
	}
	if err := e.store.SavePayout(ctx, po); err != nil {
		return nil, err
	}
	if _, err := e.ledger.PostJournal(ctx, req.TenantID, "payout", po.ID, "Airtel payout", []store.LedgerLine{
		{Account: po.SourceAccount, Currency: "KES", DebitCents: po.AmountCents},
		{Account: "airtel_money_float", Currency: "KES", CreditCents: po.AmountCents},
	}); err != nil {
		return nil, err
	}
	e.log(ctx, req.TenantID, "airtel.payout.sent", "payout", po.ID, map[string]any{"amount_cents": po.AmountCents})
	return po, nil
}

// RefundAirtel reverses an Airtel Money collection and books the reversal.
func (e *Engine) RefundAirtel(ctx context.Context, req gateway.AirtelRefundRequest) (*store.PaymentIntent, error) {
	if req.TenantID == "" || req.OriginalTransactionID == "" {
		return nil, fmt.Errorf("tenant_id and original_transaction_id are required")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	pi, err := e.findPaymentByRef(ctx, req.TenantID, req.OriginalTransactionID, "")
	if err != nil || pi == nil {
		return nil, store.ErrNotFound
	}
	if pi.Status == store.StatusRefunded || pi.Status == store.StatusReversed {
		return pi, nil
	}
	if pi.Status != store.StatusSucceeded {
		return nil, fmt.Errorf("only succeeded payments can be refunded (status=%s)", pi.Status)
	}
	if _, err := e.caps.Refund.Refund(ctx, req); err != nil {
		return nil, err
	}
	if err := e.reversePayment(ctx, pi, firstNonBlank(req.Remarks, "Airtel refund")); err != nil {
		return nil, err
	}
	pi.Status = store.StatusRefunded
	now := time.Now().UTC()
	pi.RefundedAt, pi.UpdatedAt = &now, now
	if err := e.store.SavePayment(ctx, pi); err != nil {
		return nil, err
	}
	e.log(ctx, req.TenantID, "airtel.payment.refunded", "payment", pi.ID, map[string]any{"transaction_id": req.OriginalTransactionID})
	return pi, nil
}

// HandleAirtelCallback settles a payment from an Airtel Money callback.
func (e *Engine) HandleAirtelCallback(ctx context.Context, tenantID string, raw []byte) (*store.PaymentIntent, bool, error) {
	cb, err := gateway.ParseAirtelCallback(raw)
	if err != nil {
		return nil, false, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if tenantID == "" {
		tenantID = "default"
	}
	eventKey := "airtel_callback::" + firstNonBlank(cb.TransactionID, cb.ReferenceID)
	if dup, _ := e.store.HasWebhookEvent(ctx, "airtel", eventKey); dup {
		pi, err := e.findPaymentByRef(ctx, tenantID, cb.TransactionID, "")
		return pi, true, err
	}
	pi, err := e.findPaymentByRef(ctx, tenantID, cb.TransactionID, firstNonBlank(cb.ReferenceID, cb.TransactionID))
	if err != nil || pi == nil {
		return nil, false, store.ErrNotFound
	}
	whID, err := randID("wh")
	if err != nil {
		return nil, false, err
	}
	_ = e.store.SaveWebhookEvent(ctx, &store.WebhookRecord{
		ID: whID, TenantID: pi.TenantID, Provider: "airtel", EventKey: eventKey, ReceivedAt: time.Now().UTC(),
	})
	if !cb.Succeeded() {
		pi.Status, pi.FailureReason = store.StatusFailed, firstNonBlank(cb.ResultDesc, cb.Status)
		pi.UpdatedAt = time.Now().UTC()
		if err := e.store.SavePayment(ctx, pi); err != nil {
			return nil, false, err
		}
		e.log(ctx, tenantID, "airtel.payment.failed", "payment", pi.ID, map[string]any{"reason": pi.FailureReason})
		return pi, false, nil
	}
	if err := e.settlePayment(ctx, pi, cb.TransactionID); err != nil {
		return nil, false, err
	}
	return pi, false, nil
}

// QueryAirtelTransaction returns Airtel transaction state.
func (e *Engine) QueryAirtelTransaction(ctx context.Context, tenantID, msisdn, transactionID string) (*gateway.AirtelTransactionStatus, error) {
	if tenantID == "" {
		return nil, fmt.Errorf("tenant_id is required")
	}
	res, err := e.caps.AirtelTx.QueryTransaction(ctx, msisdn, transactionID)
	if err != nil {
		return nil, err
	}
	e.log(ctx, tenantID, "airtel.status.queried", "payment", transactionID, map[string]any{"status": res.Status})
	return res, nil
}

// QueryAirtelBalance returns an Airtel wallet balance.
func (e *Engine) QueryAirtelBalance(ctx context.Context, tenantID, msisdn string) (*gateway.AirtelBalanceResponse, error) {
	if tenantID == "" {
		return nil, fmt.Errorf("tenant_id is required")
	}
	res, err := e.caps.AirtelTx.QueryBalance(ctx, msisdn)
	if err != nil {
		return nil, err
	}
	e.log(ctx, tenantID, "airtel.balance.queried", "account", res.MSISDN, map[string]any{"currency": res.Currency})
	return res, nil
}

// ---------------------------------------------------------------------------
// Shared helpers.
// ---------------------------------------------------------------------------

func (e *Engine) settlePayment(ctx context.Context, pi *store.PaymentIntent, receipt string) error {
	if pi.Status == store.StatusSucceeded {
		return nil
	}
	now := time.Now().UTC()
	pi.Status = store.StatusSucceeded
	if receipt != "" {
		pi.ExternalRef = receipt
	}
	pi.PaidAt, pi.UpdatedAt = &now, now
	if err := e.store.SavePayment(ctx, pi); err != nil {
		return err
	}
	if err := e.postSettlementLedger(ctx, pi); err != nil {
		return err
	}
	e.applyToInvoice(ctx, pi)
	e.log(ctx, pi.TenantID, "payment.settled", "payment", pi.ID, map[string]any{"receipt": pi.ExternalRef, "amount_cents": pi.AmountCents})
	return nil
}

func (e *Engine) reversePayment(ctx context.Context, pi *store.PaymentIntent, reason string) error {
	clearing := "mpesa_clearing"
	if pi.Rail == store.RailCard {
		clearing = "card_clearing"
	} else if pi.Rail == store.RailAirtelMoney {
		clearing = "airtel_clearing"
	}
	benAcct := firstNonBlank(pi.BeneficiaryAccount, "merchant_revenue")
	lines := []store.LedgerLine{{Account: clearing, Currency: pi.Currency, CreditCents: pi.AmountCents, Description: "Reversal " + reason}}
	if pi.PlatformFeeCents > 0 {
		lines = append(lines, store.LedgerLine{Account: "platform_fee_revenue", Currency: pi.Currency, DebitCents: pi.PlatformFeeCents})
	}
	if pi.BeneficiaryCents > 0 {
		lines = append(lines, store.LedgerLine{Account: benAcct, Currency: pi.Currency, DebitCents: pi.BeneficiaryCents})
	} else {
		lines = append(lines, store.LedgerLine{Account: benAcct, Currency: pi.Currency, DebitCents: pi.AmountCents})
	}
	if _, err := e.ledger.PostJournal(ctx, pi.TenantID, "reversal", pi.ID, "Reversal "+reason, lines); err != nil {
		return err
	}
	now := time.Now().UTC()
	pi.Status, pi.RefundedAt, pi.UpdatedAt = store.StatusReversed, &now, now
	return e.store.SavePayment(ctx, pi)
}

func (e *Engine) findPaymentByRef(ctx context.Context, tenantID, externalRef, altRef string) (*store.PaymentIntent, error) {
	list, err := e.store.ListPayments(ctx, store.Filter{TenantID: tenantID})
	if err != nil {
		return nil, err
	}
	for _, p := range list {
		if (externalRef != "" && p.ExternalRef == externalRef) || (altRef != "" && (p.OrderReference == altRef || p.CheckoutRequestID == altRef || p.IdempotencyKey == altRef)) {
			return p, nil
		}
	}
	return nil, nil
}

func firstNonBlank(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
