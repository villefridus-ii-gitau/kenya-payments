package engine

import (
	"context"
	"errors"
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
	tenantID, checkoutID = strings.TrimSpace(tenantID), strings.TrimSpace(checkoutID)
	if tenantID == "" || checkoutID == "" {
		return nil, fmt.Errorf("tenant_id and checkout_request_id are required")
	}
	res, err := e.caps.STKQuery.QuerySTKPush(ctx, checkoutID)
	if err != nil {
		return nil, err
	}
	if res.Settled {
		e.mu.Lock()
		pi, err := e.store.GetPaymentByCheckoutRequestID(ctx, checkoutID)
		if errors.Is(err, store.ErrNotFound) {
			// The provider may answer a query for a prompt we never stored;
			// report the provider result rather than failing the request.
			err, pi = nil, nil
		}
		if err == nil && pi != nil {
			// A checkout ID belongs to exactly one tenant; never settle
			// somebody else's payment on behalf of the caller.
			if pi.TenantID != tenantID {
				e.mu.Unlock()
				return nil, store.ErrNotFound
			}
			if pi.Status == store.StatusPending || pi.Status == store.StatusCreated {
				err = e.settlePayment(ctx, pi, firstNonBlank(pi.ExternalRef, checkoutID))
			}
		}
		e.mu.Unlock()
		if err != nil {
			return nil, err
		}
	}
	if err := e.log(ctx, tenantID, "mpesa.stk.queried", "payment", checkoutID, map[string]any{"result_code": res.ResultCode}); err != nil {
		return nil, err
	}
	return res, nil
}

// RegisterC2BURLs registers Daraja C2B confirmation/validation callbacks.
func (e *Engine) RegisterC2BURLs(ctx context.Context, req gateway.C2BRegisterRequest) (*gateway.C2BRegisterResponse, error) {
	req.TenantID = strings.TrimSpace(req.TenantID)
	if req.TenantID == "" {
		return nil, fmt.Errorf("tenant_id is required")
	}
	if req.ResponseType == "" {
		req.ResponseType = gateway.ResponseTypeCompleted
	}
	if strings.EqualFold(req.ResponseType, gateway.ResponseTypeCompleted) || strings.EqualFold(req.ResponseType, "Complete") {
		req.ResponseType = gateway.ResponseTypeCompleted
	} else if strings.EqualFold(req.ResponseType, gateway.ResponseTypeCancelled) || strings.EqualFold(req.ResponseType, "Cancel") {
		req.ResponseType = gateway.ResponseTypeCancelled
	} else {
		return nil, fmt.Errorf("invalid C2B response type %q (expected %q or %q)", req.ResponseType, gateway.ResponseTypeCompleted, gateway.ResponseTypeCancelled)
	}
	res, err := e.caps.C2B.RegisterC2BURLs(ctx, req)
	if err != nil {
		return nil, err
	}
	if err := e.log(ctx, req.TenantID, "mpesa.c2b.registered", "webhook", res.OriginatorConversationID, map[string]any{"response_code": res.ResponseCode}); err != nil {
		return nil, err
	}
	return res, nil
}

// SimulateC2B injects a sandbox C2B transaction.
func (e *Engine) SimulateC2B(ctx context.Context, req gateway.C2BSimulateRequest) (*gateway.C2BSimulateResponse, error) {
	req.TenantID = strings.TrimSpace(req.TenantID)
	if req.TenantID == "" {
		return nil, fmt.Errorf("tenant_id is required")
	}
	if err := money.ValidateMpesaAmount(req.AmountCents); err != nil {
		return nil, err
	}
	if err := validateWholeShillings(req.AmountCents); err != nil {
		return nil, err
	}
	cmd, err := validateCommandID(req.CommandID)
	if err != nil {
		return nil, err
	}
	req.CommandID = cmd
	res, err := e.caps.C2B.SimulateC2B(ctx, req)
	if err != nil {
		return nil, err
	}
	if err := e.log(ctx, req.TenantID, "mpesa.c2b.simulated", "payment", res.ConversationID, map[string]any{"amount_cents": req.AmountCents}); err != nil {
		return nil, err
	}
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
	if err := money.ValidateMpesaAmount(cb.AmountCents); err != nil {
		return nil, false, fmt.Errorf("invalid C2B callback amount: %w", err)
	}
	pi, err := e.findPaymentByRef(ctx, tenantID, cb.TransactionID, cb.BillRefNumber)
	if err != nil {
		return nil, false, err
	}
	if pi != nil && pi.AmountCents != cb.AmountCents {
		return nil, false, fmt.Errorf("%w: callback %d cents, stored %d cents", money.ErrAmountMismatch, cb.AmountCents, pi.AmountCents)
	}
	if pi == nil {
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
	if err := e.settlePayment(ctx, pi, cb.TransactionID); err != nil {
		return nil, false, err
	}
	if err := e.saveWebhookEvent(ctx, pi.TenantID, "mpesa_c2b", eventKey); err != nil {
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
	if found == nil {
		return nil, false, store.ErrNotFound
	}
	now := time.Now().UTC()
	if result.Succeeded() {
		found.Status, found.ExternalRef, found.CompletedAt = store.StatusSucceeded, result.TransactionID, &now
	} else {
		found.Status, found.Reason = store.StatusFailed, result.ResultDesc
		found.CompletedAt = nil
	}
	if err := e.store.SavePayout(ctx, found); err != nil {
		return nil, false, err
	}
	// Record the event only after the payout transition is durable: an early
	// record would make the retry look like a replay and strand the payout.
	if err := e.saveWebhookEvent(ctx, tenantID, "mpesa_b2c_result", eventKey); err != nil {
		return nil, false, err
	}
	if err := e.log(ctx, tenantID, "payout.b2c.result", "payout", found.ID, map[string]any{"result_code": result.ResultCode}); err != nil {
		return nil, false, err
	}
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
	if !result.Succeeded() || pi.Status == store.StatusReversed {
		if err := e.saveWebhookEvent(ctx, tenantID, "mpesa_reversal", eventKey); err != nil {
			return nil, false, err
		}
		return pi, false, nil
	}
	if err := e.reversePayment(ctx, pi, pi.AmountCents-pi.ReversedCents, "Daraja reversal result"); err != nil {
		return nil, false, err
	}
	if err := e.saveWebhookEvent(ctx, tenantID, "mpesa_reversal", eventKey); err != nil {
		return nil, false, err
	}
	return pi, false, nil
}

// ReversePayment initiates and books a full or partial M-Pesa reversal.
func (e *Engine) ReversePayment(ctx context.Context, req gateway.ReversalRequest) (*store.PaymentIntent, error) {
	req.TenantID, req.TransactionID = strings.TrimSpace(req.TenantID), strings.TrimSpace(req.TransactionID)
	if req.TenantID == "" || req.TransactionID == "" {
		return nil, fmt.Errorf("tenant_id and transaction_id are required")
	}
	revType, err := validateReversalType(req.ReversalType)
	if err != nil {
		return nil, err
	}
	req.ReversalType = revType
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
	reversalCents := req.AmountCents
	if reversalCents == 0 {
		reversalCents = pi.AmountCents - pi.ReversedCents
	}
	if err := validateReversalAmount(reversalCents, pi); err != nil {
		return nil, err
	}
	req.AmountCents = reversalCents
	if _, err := e.caps.Reversal.Reverse(ctx, req); err != nil {
		return nil, err
	}
	if err := e.reversePayment(ctx, pi, reversalCents, firstNonBlank(req.Remarks, "Reversal")); err != nil {
		return nil, err
	}
	if err := e.log(ctx, req.TenantID, "mpesa.payment.reversed", "payment", pi.ID, map[string]any{"transaction_id": req.TransactionID}); err != nil {
		return nil, err
	}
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
	if err := validateWholeShillings(req.AmountCents); err != nil {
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
	if err := e.postJournalIdempotent(ctx, req.TenantID, "b2b", req.OriginatorConversationID, "B2B transfer", []store.LedgerLine{
		{Account: "mpesa_working_capital", Currency: "KES", DebitCents: req.AmountCents},
		{Account: "b2b_recipient:" + req.RecipientShortCode, Currency: "KES", CreditCents: req.AmountCents},
	}); err != nil {
		return nil, err
	}
	if err := e.log(ctx, req.TenantID, "mpesa.b2b.sent", "transfer", req.OriginatorConversationID, map[string]any{"amount_cents": req.AmountCents}); err != nil {
		return nil, err
	}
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
	if err := e.log(ctx, req.TenantID, "mpesa.status.queried", "payment", req.TransactionID, map[string]any{"response_code": res.ResponseCode}); err != nil {
		return nil, err
	}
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
	if err := e.log(ctx, req.TenantID, "mpesa.balance.queried", "account", "working_capital", map[string]any{"response_code": res.ResponseCode}); err != nil {
		return nil, err
	}
	return res, nil
}

// ---------------------------------------------------------------------------
// Airtel Money endpoints.
// ---------------------------------------------------------------------------

// InitiateAirtelPayout disburses funds via Airtel Money and books the journal.
func (e *Engine) InitiateAirtelPayout(ctx context.Context, req gateway.AirtelPayoutRequest) (*store.Payout, error) {
	req.TenantID, req.RecipientID = strings.TrimSpace(req.TenantID), strings.TrimSpace(req.RecipientID)
	if req.TenantID == "" || req.RecipientID == "" {
		return nil, fmt.Errorf("tenant_id and recipient_id are required")
	}
	if err := money.ValidateMpesaAmount(req.AmountCents); err != nil {
		return nil, err
	}
	if err := validateWholeShillings(req.AmountCents); err != nil {
		return nil, err
	}
	phone, err := money.NormalizeKenyanMSISDN(req.MSISDN)
	if err != nil {
		return nil, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if req.IdempotencyKey != "" {
		ex, err := e.store.GetPayoutByIdempotencyKey(ctx, req.TenantID, req.IdempotencyKey)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return nil, err
		}
		if ex != nil {
			return ex, nil
		}
	}
	res, err := e.caps.Disbursement.Disburse(ctx, req)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	status, err := store.NormalizeStatus(res.Status)
	if err != nil {
		return nil, err
	}
	if status == "" {
		status = store.StatusSucceeded
	}
	payoutID := firstNonBlank(req.PayoutID, res.ReferenceID)
	if payoutID == "" {
		payoutID, err = randID("po")
		if err != nil {
			return nil, err
		}
	}
	po := &store.Payout{
		ID: payoutID, TenantID: req.TenantID,
		IdempotencyKey: req.IdempotencyKey,
		RecipientID:    req.RecipientID, RecipientPhone: phone,
		SourceAccount: firstNonBlank(req.SourceAccount, "airtel_float"),
		Currency:      "KES", AmountCents: req.AmountCents, Rail: store.RailAirtelMoney,
		Provider: "airtel_money_ke", ExternalRef: res.TransactionID,
		Status: status, Reason: req.Remarks, CreatedAt: now,
	}
	if status == store.StatusSucceeded {
		po.CompletedAt = &now
	}
	po, err = e.savePayoutIdempotent(ctx, req.TenantID, req.IdempotencyKey, po)
	if err != nil {
		return nil, err
	}
	if err := e.postJournalIdempotent(ctx, req.TenantID, "payout", po.ID, "Airtel payout", []store.LedgerLine{
		{Account: po.SourceAccount, Currency: "KES", DebitCents: po.AmountCents},
		{Account: "airtel_money_float", Currency: "KES", CreditCents: po.AmountCents},
	}); err != nil {
		return nil, err
	}
	if err := e.log(ctx, req.TenantID, "airtel.payout.sent", "payout", po.ID, map[string]any{"amount_cents": po.AmountCents}); err != nil {
		return nil, err
	}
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
	refundCents := req.AmountCents
	if refundCents == 0 {
		refundCents = pi.AmountCents - pi.ReversedCents
	}
	if err := validateReversalAmount(refundCents, pi); err != nil {
		return nil, err
	}
	req.AmountCents = refundCents
	if _, err := e.caps.Refund.Refund(ctx, req); err != nil {
		return nil, err
	}
	if err := e.reversePayment(ctx, pi, refundCents, firstNonBlank(req.Remarks, "Airtel refund")); err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	pi.UpdatedAt = now
	if pi.ReversedCents >= pi.AmountCents {
		pi.Status, pi.RefundedAt = store.StatusRefunded, &now
	}
	if err := e.store.SavePayment(ctx, pi); err != nil {
		return nil, err
	}
	if err := e.log(ctx, req.TenantID, "airtel.payment.refunded", "payment", pi.ID, map[string]any{"transaction_id": req.OriginalTransactionID}); err != nil {
		return nil, err
	}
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
	if !cb.Succeeded() {
		pi.Status, pi.FailureReason = store.StatusFailed, firstNonBlank(cb.ResultDesc, cb.Status)
		pi.UpdatedAt = time.Now().UTC()
		if err := e.store.SavePayment(ctx, pi); err != nil {
			return nil, false, err
		}
		if err := e.log(ctx, tenantID, "airtel.payment.failed", "payment", pi.ID, map[string]any{"reason": pi.FailureReason}); err != nil {
			return nil, false, err
		}
		if err := e.saveWebhookEvent(ctx, pi.TenantID, "airtel", eventKey); err != nil {
			return nil, false, err
		}
		return pi, false, nil
	}
	if cb.AmountCents > 0 && cb.AmountCents != pi.AmountCents {
		pi.Status, pi.FailureReason = store.StatusFailed, fmt.Sprintf("%v: callback %d cents, stored %d cents", money.ErrAmountMismatch, cb.AmountCents, pi.AmountCents)
		pi.UpdatedAt = time.Now().UTC()
		if err := e.store.SavePayment(ctx, pi); err != nil {
			return nil, false, err
		}
		return nil, false, fmt.Errorf("%s", pi.FailureReason)
	}
	if err := e.settlePayment(ctx, pi, cb.TransactionID); err != nil {
		return nil, false, err
	}
	if err := e.saveWebhookEvent(ctx, pi.TenantID, "airtel", eventKey); err != nil {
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
	if err := e.log(ctx, tenantID, "airtel.status.queried", "payment", transactionID, map[string]any{"status": res.Status}); err != nil {
		return nil, err
	}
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
	if err := e.log(ctx, tenantID, "airtel.balance.queried", "account", res.MSISDN, map[string]any{"currency": res.Currency}); err != nil {
		return nil, err
	}
	return res, nil
}

// ---------------------------------------------------------------------------
// Shared helpers.
// ---------------------------------------------------------------------------

func (e *Engine) settlePayment(ctx context.Context, pi *store.PaymentIntent, receipt string) error {
	if pi == nil {
		return store.ErrNotFound
	}
	switch pi.Status {
	case store.StatusSucceeded:
		return nil // replay of an already settled payment
	case store.StatusCreated, store.StatusPending:
		// only open payments may be settled
	default:
		return fmt.Errorf("cannot settle payment %s in terminal state %s", pi.ID, pi.Status)
	}
	if err := e.validateInvoiceCapacity(ctx, pi); err != nil {
		return err
	}
	// Post the ledger and invoice updates before marking the payment
	// succeeded: a failed side effect must leave the payment retryable.
	if err := e.postSettlementLedger(ctx, pi); err != nil {
		return err
	}
	if err := e.applyToInvoice(ctx, pi); err != nil {
		return err
	}
	now := time.Now().UTC()
	if receipt != "" {
		pi.ExternalRef = receipt
	}
	pi.PaidAt, pi.UpdatedAt = &now, now
	if err := e.log(ctx, pi.TenantID, "payment.settled", "payment", pi.ID, map[string]any{"receipt": pi.ExternalRef, "amount_cents": pi.AmountCents}); err != nil {
		return err
	}
	pi.Status = store.StatusSucceeded
	if err := e.store.SavePayment(ctx, pi); err != nil {
		return err
	}
	return nil
}

func (e *Engine) reversePayment(ctx context.Context, pi *store.PaymentIntent, amount int64, reason string) error {
	if amount <= 0 || amount > pi.AmountCents-pi.ReversedCents {
		return fmt.Errorf("%w: reversal amount %d cents exceeds remaining %d cents", money.ErrInvalidAmount, amount, pi.AmountCents-pi.ReversedCents)
	}
	if err := validateWholeShillings(amount); err != nil {
		return err
	}
	clearing := "mpesa_clearing"
	if pi.Rail == store.RailCard {
		clearing = "card_clearing"
	} else if pi.Rail == store.RailAirtelMoney {
		clearing = "airtel_clearing"
	}
	benAcct := firstNonBlank(pi.BeneficiaryAccount, "merchant_revenue")
	// Pro-rate the original fee/beneficiary split to the reversed amount so a
	// partial reversal leaves a balanced ledger and correct remaining balances.
	fee := pi.PlatformFeeCents * amount / pi.AmountCents
	beneficiary := amount - fee
	lines := []store.LedgerLine{{Account: clearing, Currency: pi.Currency, CreditCents: amount, Description: "Reversal " + reason}}
	if fee > 0 {
		lines = append(lines, store.LedgerLine{Account: "platform_fee_revenue", Currency: pi.Currency, DebitCents: fee})
	}
	if beneficiary > 0 {
		lines = append(lines, store.LedgerLine{Account: benAcct, Currency: pi.Currency, DebitCents: beneficiary})
	}
	if err := e.postJournalIdempotent(ctx, pi.TenantID, "reversal", pi.ID, "Reversal "+reason, lines); err != nil {
		return err
	}
	now := time.Now().UTC()
	pi.ReversedCents += amount
	pi.UpdatedAt = now
	if pi.ReversedCents >= pi.AmountCents {
		pi.Status, pi.RefundedAt = store.StatusReversed, &now
	}
	return e.store.SavePayment(ctx, pi)
}

func (e *Engine) findPaymentByRef(ctx context.Context, tenantID, externalRef, altRef string) (*store.PaymentIntent, error) {
	list, err := e.store.ListPayments(ctx, store.Filter{TenantID: tenantID})
	if err != nil {
		return nil, err
	}
	for _, p := range list {
		// Only provider-assigned / caller-visible payment identifiers may
		// match a callback. Idempotency keys are private to the caller and must
		// never let a webhook settle an unrelated payment.
		if (externalRef != "" && p.ExternalRef == externalRef) || (altRef != "" && (p.OrderReference == altRef || p.CheckoutRequestID == altRef)) {
			return p, nil
		}
	}
	return nil, nil
}

// validateCommandID accepts the canonical Daraja C2B command IDs in any case
// so a misspelled command is rejected here instead of only by the live gateway.
func validateCommandID(raw string) (string, error) {
	if raw == "" || strings.EqualFold(raw, gateway.CommandPayBill) {
		return gateway.CommandPayBill, nil
	}
	if strings.EqualFold(raw, gateway.CommandBuyGoods) {
		return gateway.CommandBuyGoods, nil
	}
	return "", fmt.Errorf("invalid C2B command_id %q (expected %q or %q)", raw, gateway.CommandPayBill, gateway.CommandBuyGoods)
}

// validateReversalAmount bounds a partial reversal/refund to the unrefunded
// balance of the payment, so the provider and the ledger never disagree.
func validateReversalAmount(amount int64, pi *store.PaymentIntent) error {
	if pi == nil {
		return store.ErrNotFound
	}
	if amount <= 0 || amount > pi.AmountCents-pi.ReversedCents {
		return fmt.Errorf("%w: reversal/refund %d cents exceeds remaining %d cents", money.ErrInvalidAmount, amount, pi.AmountCents-pi.ReversedCents)
	}
	return validateWholeShillings(amount)
}

// validateReversalType accepts full/partial reversals case-insensitively.
func validateReversalType(raw string) (string, error) {
	if raw == "" || strings.EqualFold(raw, gateway.ReversalFull) {
		return gateway.ReversalFull, nil
	}
	if strings.EqualFold(raw, gateway.ReversalPartial) {
		return gateway.ReversalPartial, nil
	}
	return "", fmt.Errorf("invalid reversal_type %q (expected %q or %q)", raw, gateway.ReversalFull, gateway.ReversalPartial)
}

func firstNonBlank(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
