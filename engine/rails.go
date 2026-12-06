package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/villefridus-ii-gitau/kenya-payments/gateway"
	"github.com/villefridus-ii-gitau/kenya-payments/money"
	"github.com/villefridus-ii-gitau/kenya-payments/store"
)

// ---------------------------------------------------------------------------
// M-Pesa extended endpoints.
// ---------------------------------------------------------------------------

// QuerySTKPush checks an STK prompt and settles the linked payment when the
// provider reports ResultCode 0, without waiting for the webhook.
func (e *Engine) QuerySTKPush(ctx context.Context, tenantID, checkoutID string) (*gateway.STKQueryResponse, error) {
	if err := e.ready(); err != nil {
		return nil, err
	}
	ctx = ctxOrBackground(ctx)
	if err := e.requireProvider(e.caps.STKQuery); err != nil {
		return nil, err
	}
	tenantID, checkoutID = strings.TrimSpace(tenantID), strings.TrimSpace(checkoutID)
	if tenantID == "" || checkoutID == "" {
		return nil, fmt.Errorf("tenant_id and checkout_request_id are required")
	}
	pi, err := e.store.GetPaymentByCheckoutRequestID(ctx, checkoutID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	if pi == nil && e.caps.Production || pi != nil && (pi.TenantID != tenantID || pi.Rail != store.RailMpesaSTK) {
		return nil, store.ErrNotFound
	}
	res, err := e.caps.STKQuery.QuerySTKPush(ctx, checkoutID)
	if err != nil {
		return nil, err
	}
	if res == nil {
		return nil, fmt.Errorf("provider returned no STK query response")
	}
	if strings.TrimSpace(res.CheckoutRequestID) != checkoutID {
		// Never settle a payment from a query response about a different
		// (or no) checkout request.
		return nil, fmt.Errorf("provider STK query response does not match the requested checkout request")
	}
	if res.Settled && pi != nil {
		e.mu.Lock()
		err = e.update(ctx, func(ctx context.Context) error {
			current, err := e.store.GetPayment(ctx, tenantID, pi.ID)
			if err != nil {
				return err
			}
			if current == nil {
				return store.ErrNotFound
			}
			if current.Status == store.StatusPending || current.Status == store.StatusCreated {
				return e.settlePayment(ctx, current, firstNonBlank(current.ExternalRef, checkoutID))
			}
			return nil
		})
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
	if err := e.ready(); err != nil {
		return nil, err
	}
	ctx = ctxOrBackground(ctx)
	if err := e.requireProvider(e.caps.C2B); err != nil {
		return nil, err
	}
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
	if res == nil {
		return nil, fmt.Errorf("provider returned no response")
	}
	if err := e.log(ctx, req.TenantID, "mpesa.c2b.registered", "webhook", res.OriginatorConversationID, map[string]any{"response_code": res.ResponseCode}); err != nil {
		return nil, err
	}
	return res, nil
}

// SimulateC2B injects a sandbox C2B transaction.
func (e *Engine) SimulateC2B(ctx context.Context, req gateway.C2BSimulateRequest) (*gateway.C2BSimulateResponse, error) {
	if err := e.ready(); err != nil {
		return nil, err
	}
	ctx = ctxOrBackground(ctx)
	if err := e.requireProvider(e.caps.C2B); err != nil {
		return nil, err
	}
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
	if res == nil {
		return nil, fmt.Errorf("provider returned no response")
	}
	if err := e.log(ctx, req.TenantID, "mpesa.c2b.simulated", "payment", res.ConversationID, map[string]any{"amount_cents": req.AmountCents}); err != nil {
		return nil, err
	}
	return res, nil
}

// HandleC2BCallback settles an inbound customer-pay-bill payment. Replays are
// ignored using the immutable webhook event ledger.
func (e *Engine) HandleC2BCallback(ctx context.Context, tenantID string, raw []byte) (*store.PaymentIntent, bool, error) {
	if err := e.ready(); err != nil {
		return nil, false, err
	}
	ctx = ctxOrBackground(ctx)
	cb, err := gateway.ParseC2BCallback(raw)
	if err != nil {
		return nil, false, err
	}
	if cb.CallbackType == "Validation" {
		return nil, false, fmt.Errorf("C2B settlement requires a confirmation callback")
	}
	return updateWebhook(e, ctx, func(ctx context.Context) (*store.PaymentIntent, bool, error) {
		return e.handleC2BCallback(ctx, tenantID, cb)
	})
}

func (e *Engine) handleC2BCallback(ctx context.Context, tenantID string, cb *gateway.C2BCallback) (*store.PaymentIntent, bool, error) {
	tenantID = strings.TrimSpace(tenantID)
	if tenantID == "" {
		if e.caps.Production {
			return nil, false, fmt.Errorf("tenant_id is required for C2B callbacks in production")
		}
		tenantID = "default"
	}
	eventKey := "mpesa_c2b::" + cb.TransactionID
	if dup, err := e.store.HasWebhookEvent(ctx, "mpesa_c2b", eventKey); err != nil {
		return nil, false, err
	} else if dup {
		pi, err := e.findPaymentByRef(ctx, tenantID, cb.TransactionID, "", store.RailMpesaC2B)
		return pi, true, err
	}
	if err := money.ValidateMpesaAmount(cb.AmountCents); err != nil {
		return nil, false, fmt.Errorf("invalid C2B callback amount: %w", err)
	}
	pi, err := e.findPaymentByRef(ctx, tenantID, cb.TransactionID, "", store.RailMpesaC2B)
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
		phone, phoneErr := money.NormalizeKenyanMSISDN(cb.MSISDN)
		if cb.MSISDN != "" && phoneErr != nil {
			return nil, false, fmt.Errorf("invalid MSISDN in C2B callback: %w", phoneErr)
		}
		now := time.Now().UTC()
		pi = &store.PaymentIntent{
			ID: payID, TenantID: tenantID, OrderReference: firstNonBlank(cb.BillRefNumber, cb.InvoiceNumber, cb.TransactionID),
			Rail: store.RailMpesaC2B, Provider: "mpesa_daraja", Currency: "KES",
			AmountCents: cb.AmountCents, CustomerPhone: phone, Status: store.StatusPending, ExternalRef: cb.TransactionID,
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
	if err := e.ready(); err != nil {
		return nil, false, err
	}
	ctx = ctxOrBackground(ctx)
	result, err := gateway.ParseB2CResult(raw)
	if err != nil {
		return nil, false, err
	}
	return updateWebhook(e, ctx, func(ctx context.Context) (*store.Payout, bool, error) {
		return e.handleB2CResult(ctx, tenantID, result)
	})
}

func (e *Engine) handleB2CResult(ctx context.Context, tenantID string, result *gateway.ResultCallback) (*store.Payout, bool, error) {
	tenantID = strings.TrimSpace(tenantID)
	if tenantID == "" {
		if e.caps.Production {
			return nil, false, fmt.Errorf("tenant_id is required for B2C results in production")
		}
		tenantID = "default"
	}
	eventKey := "mpesa_b2c_result::" + firstNonBlank(result.OriginatorConversationID, result.ConversationID, result.TransactionID)
	if dup, err := e.store.HasWebhookEvent(ctx, "mpesa_b2c_result", eventKey); err != nil || dup {
		return nil, dup, err
	}
	list, err := e.store.ListPayouts(ctx, store.Filter{TenantID: tenantID})
	if err != nil {
		return nil, false, err
	}
	var found *store.Payout
	for _, p := range list {
		if p == nil {
			continue
		}
		matchOriginator := result.OriginatorConversationID != "" && p.OriginatorConversationID == result.OriginatorConversationID
		matchConversation := result.ConversationID != "" && p.ExternalRef == result.ConversationID
		if p.Rail == store.RailMpesaSTK && (matchOriginator || matchConversation) {
			found = p
			break
		}
	}
	if found == nil {
		return nil, false, store.ErrNotFound
	}
	if found.Status == store.StatusFailed || found.Status == store.StatusSucceeded && !result.Succeeded() {
		return found, true, nil
	}
	now := time.Now().UTC()
	if result.Succeeded() {
		amount, present, err := result.AmountCents("TransactionAmount", "TransactionCompletedAmount", "Amount")
		if err != nil || present && amount != found.AmountCents {
			return nil, false, money.ErrAmountMismatch
		}
		if result.TransactionID == "" && e.caps.Production {
			return nil, false, fmt.Errorf("B2C confirmation requires a transaction ID")
		}
		found.Status, found.ExternalRef, found.CompletedAt = store.StatusSucceeded, result.TransactionID, &now
	} else {
		found.Status, found.Reason = store.StatusFailed, result.ResultDesc
		found.CompletedAt = nil
	}
	if err := e.savePayoutResult(ctx, found); err != nil {
		return nil, false, err
	}
	if err := e.log(ctx, tenantID, "payout.b2c.result", "payout", found.ID, map[string]any{"result_code": result.ResultCode}); err != nil {
		return nil, false, err
	}
	if err := e.saveWebhookEvent(ctx, tenantID, "mpesa_b2c_result", eventKey); err != nil {
		return nil, false, err
	}
	return found, false, nil
}

// InitiateB2B reserves and submits an M-Pesa business-to-business transfer.
func (e *Engine) InitiateB2B(ctx context.Context, req gateway.B2BRequest) (*gateway.B2BResponse, error) {
	if err := e.ready(); err != nil {
		return nil, err
	}
	ctx = ctxOrBackground(ctx)
	if err := e.requireProvider(e.caps.B2B); err != nil {
		return nil, err
	}
	req.TenantID, req.RecipientShortCode = strings.TrimSpace(req.TenantID), strings.TrimSpace(req.RecipientShortCode)
	req.IdempotencyKey, req.OriginatorConversationID = strings.TrimSpace(req.IdempotencyKey), strings.TrimSpace(req.OriginatorConversationID)
	if req.TenantID == "" || req.RecipientShortCode == "" {
		return nil, fmt.Errorf("tenant_id and recipient_short_code are required")
	}
	if err := req.ValidateRecipientIdentifierType(); err != nil {
		return nil, err
	}
	if err := money.ValidateMpesaAmount(req.AmountCents); err != nil {
		return nil, err
	}
	if err := validateWholeShillings(req.AmountCents); err != nil {
		return nil, err
	}
	b2bCmd, err := validateB2BCommandID(req.CommandID)
	if err != nil {
		return nil, err
	}
	req.CommandID = b2bCmd
	key := firstNonBlank(req.IdempotencyKey, req.OriginatorConversationID)
	if err := e.requireIdempotencyKey(key); err != nil {
		return nil, err
	}
	ops, err := e.providerOperations()
	if err != nil {
		return nil, err
	}
	op, err := newProviderOperation(req.TenantID, darajaB2B, key, req.OriginatorConversationID, req)
	if err != nil {
		return nil, err
	}
	op.TargetID, op.AmountCents = req.RecipientShortCode, req.AmountCents
	unlock := e.dispatchLock()
	defer unlock()
	op, created, err := e.reserveProviderOperation(ctx, ops, op, func(ctx context.Context) error {
		if req.OriginatorConversationID == "" {
			return nil
		}
		legacy, err := e.findJournal(ctx, req.TenantID, "b2b", req.OriginatorConversationID)
		if legacy != nil {
			return ErrIdempotencyConflict
		}
		return err
	}, nil)
	if err != nil {
		return nil, err
	}
	if !created {
		if op.Status == store.StatusCreated {
			return nil, &OperationPendingError{OperationID: op.ID}
		}
		return b2bResponse(op), nil
	}
	req.OriginatorConversationID = op.OriginatorConversationID
	res, err := e.caps.B2B.SendB2B(ctx, req)
	if err != nil {
		return nil, &OperationPendingError{OperationID: op.ID, Cause: err}
	}
	if res == nil {
		return nil, &OperationPendingError{OperationID: op.ID, Cause: errors.New("provider returned no B2B response")}
	}
	op, err = e.acceptProviderOperation(ctx, ops, op, res.OriginatorConversationID, res.ConversationID,
		res.ResponseCode, res.ResponseDescription, res.Status == string(store.StatusSucceeded))
	if err != nil {
		return nil, err
	}
	return b2bResponse(op), nil
}

func b2bResponse(op *store.ProviderOperation) *gateway.B2BResponse {
	return &gateway.B2BResponse{
		OperationID: op.ID, Status: string(op.Status), ConversationID: op.ConversationID,
		OriginatorConversationID: firstNonBlank(op.ProviderOriginatorID, op.OriginatorConversationID),
		ResponseCode:             op.ResponseCode, ResponseDescription: op.ResponseDescription,
	}
}

// HandleB2BResult applies a verified Daraja result to its reserved transfer.
func (e *Engine) HandleB2BResult(ctx context.Context, tenantID string, raw []byte) (*store.ProviderOperation, bool, error) {
	if err := e.ready(); err != nil {
		return nil, false, err
	}
	ctx = ctxOrBackground(ctx)
	result, err := gateway.ParseB2BResult(raw)
	if err != nil {
		return nil, false, err
	}
	ops, err := e.providerOperations()
	if err != nil {
		return nil, false, err
	}
	tenantID = strings.TrimSpace(tenantID)
	if tenantID == "" {
		if e.caps.Production {
			return nil, false, fmt.Errorf("tenant_id is required for B2B results in production")
		}
		tenantID = "default"
	}
	return updateWebhook(e, ctx, func(ctx context.Context) (*store.ProviderOperation, bool, error) {
		op, err := resolveProviderOperation(ctx, ops, tenantID, darajaB2B, result)
		if err != nil {
			return nil, false, err
		}
		replay, err := e.finalizeProviderOperation(ctx, ops, op, result)
		return op, replay, err
	})
}

// TransactionStatus queries an M-Pesa transaction.
func (e *Engine) TransactionStatus(ctx context.Context, req gateway.TransactionStatusRequest) (*gateway.TransactionStatusResponse, error) {
	if err := e.ready(); err != nil {
		return nil, err
	}
	ctx = ctxOrBackground(ctx)
	if err := e.requireProvider(e.caps.Status); err != nil {
		return nil, err
	}
	ref := firstNonBlank(req.TransactionID, req.OriginalConversationID)
	if req.TenantID == "" || ref == "" {
		return nil, fmt.Errorf("tenant_id and a transaction_id or original_conversation_id are required")
	}
	res, err := e.caps.Status.TransactionStatus(ctx, req)
	if err != nil {
		return nil, err
	}
	if res == nil {
		return nil, fmt.Errorf("provider returned no response")
	}
	if err := e.log(ctx, req.TenantID, "mpesa.status.queried", "payment", ref, map[string]any{"response_code": res.ResponseCode}); err != nil {
		return nil, err
	}
	return res, nil
}

// AccountBalance queries the M-Pesa working account balance.
func (e *Engine) AccountBalance(ctx context.Context, req gateway.AccountBalanceRequest) (*gateway.AccountBalanceResponse, error) {
	if err := e.ready(); err != nil {
		return nil, err
	}
	ctx = ctxOrBackground(ctx)
	if err := e.requireProvider(e.caps.Balance); err != nil {
		return nil, err
	}
	if req.TenantID == "" {
		return nil, fmt.Errorf("tenant_id is required")
	}
	res, err := e.caps.Balance.AccountBalance(ctx, req)
	if err != nil {
		return nil, err
	}
	if res == nil {
		return nil, fmt.Errorf("provider returned no response")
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
	if err := e.ready(); err != nil {
		return nil, err
	}
	ctx = ctxOrBackground(ctx)
	if err := e.requireProvider(e.caps.Disbursement); err != nil {
		return nil, err
	}
	if err := e.requireIdempotencyKey(req.IdempotencyKey); err != nil {
		return nil, err
	}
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
	req.MSISDN = phone // the provider must receive the normalized number, not the caller's spelling
	req.IdempotencyKey = strings.TrimSpace(req.IdempotencyKey)
	req.SourceAccount = strings.TrimSpace(req.SourceAccount)
	req.PayoutID = strings.TrimSpace(req.PayoutID)
	if req.PayoutID == "" {
		req.PayoutID, err = randID("po")
		if err != nil {
			return nil, err
		}
	}
	po := &store.Payout{
		ID: req.PayoutID, TenantID: req.TenantID, IdempotencyKey: req.IdempotencyKey,
		RecipientID: req.RecipientID, RecipientPhone: phone,
		SourceAccount: firstNonBlank(req.SourceAccount, "airtel_float"), Currency: "KES",
		AmountCents: req.AmountCents, Rail: store.RailAirtelMoney, Provider: "airtel_money_ke",
		OriginatorConversationID: req.PayoutID,
		Status:                   store.StatusCreated, Reason: req.Remarks, CreatedAt: time.Now().UTC(),
	}
	unlock := e.dispatchLock()
	defer unlock()
	if existing, err := e.preparePayout(ctx, po); err != nil || existing != nil {
		return existing, err
	}
	res, err := e.caps.Disbursement.Disburse(ctx, req)
	if err != nil {
		return nil, e.dispatchError(po.ID, true, err)
	}
	if res == nil {
		err := fmt.Errorf("provider returned no payout response")
		e.failReservedPayout(ctx, po, err.Error())
		return nil, err
	}
	po.ExternalRef = strings.TrimSpace(res.TransactionID)
	if ref := strings.TrimSpace(res.ReferenceID); ref != "" && ref != po.ID {
		err := fmt.Errorf("provider payout reference %q does not match payout %q", ref, po.ID)
		e.failReservedPayout(ctx, po, err.Error())
		return nil, err
	}
	return e.completePayoutDispatch(ctx, po, res.Status, "airtel.payout.sent")
}

// HandleAirtelCallback settles a payment from an Airtel Money callback.
func (e *Engine) HandleAirtelCallback(ctx context.Context, tenantID string, raw []byte) (*store.PaymentIntent, bool, error) {
	if err := e.ready(); err != nil {
		return nil, false, err
	}
	ctx = ctxOrBackground(ctx)
	cb, err := gateway.ParseAirtelCallback(raw)
	if err != nil {
		return nil, false, err
	}
	return updateWebhook(e, ctx, func(ctx context.Context) (*store.PaymentIntent, bool, error) {
		return e.handleAirtelCallback(ctx, tenantID, cb)
	})
}

func (e *Engine) handleAirtelCallback(ctx context.Context, tenantID string, cb *gateway.AirtelCallback) (*store.PaymentIntent, bool, error) {
	tenantID = strings.TrimSpace(tenantID)
	if tenantID == "" {
		if e.caps.Production {
			return nil, false, fmt.Errorf("tenant_id is required for Airtel callbacks in production")
		}
		tenantID = "default"
	}
	eventKey := "airtel_callback::" + firstNonBlank(cb.TransactionID, cb.ReferenceID)
	pi, err := e.findPaymentByRef(ctx, tenantID, cb.TransactionID, firstNonBlank(cb.ReferenceID, cb.TransactionID), store.RailAirtelMoney)
	if err != nil {
		return nil, false, err
	}
	if pi == nil {
		return nil, false, store.ErrNotFound
	}
	if dup, err := e.store.HasWebhookEvent(ctx, "airtel", eventKey); err != nil || dup {
		return pi, dup, err
	}
	if pi.Status != store.StatusCreated && pi.Status != store.StatusPending {
		return pi, true, nil
	}
	if !strings.EqualFold(pi.Currency, cb.Currency) {
		return nil, false, fmt.Errorf("callback currency does not match the payment currency")
	}
	switch strings.ToUpper(strings.TrimSpace(cb.Status)) {
	case "TIP", "PENDING", "PROCESSING", "IN_PROGRESS", "IN PROGRESS":
		return pi, false, nil
	}
	if cb.Failed() {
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
	if !cb.Succeeded() {
		// Unknown status words (including provider typos) must not
		// terminally fail the payment: leave it pending so a corrected
		// redelivery can still settle it.
		return nil, false, fmt.Errorf("unrecognized Airtel callback status %q", cb.Status)
	}
	if !cb.AmountPresent || cb.AmountCents != pi.AmountCents {
		pi.Status, pi.FailureReason = store.StatusFailed, fmt.Sprintf("%v: callback %d cents, stored %d cents", money.ErrAmountMismatch, cb.AmountCents, pi.AmountCents)
		pi.UpdatedAt = time.Now().UTC()
		if err := e.store.SavePayment(ctx, pi); err != nil {
			return nil, false, err
		}
		return nil, false, fmt.Errorf("%w: callback %d cents, stored %d cents", money.ErrAmountMismatch, cb.AmountCents, pi.AmountCents)
	}
	if strings.TrimSpace(cb.MSISDN) != "" {
		phone, perr := money.NormalizeKenyanMSISDN(cb.MSISDN)
		if perr != nil || phone != pi.CustomerPhone {
			pi.Status, pi.FailureReason = store.StatusFailed, fmt.Sprintf("%v: callback phone does not match the payment phone", money.ErrAmountMismatch)
			pi.UpdatedAt = time.Now().UTC()
			if err := e.store.SavePayment(ctx, pi); err != nil {
				return nil, false, err
			}
			return nil, false, fmt.Errorf("%w: callback phone does not match the payment phone", money.ErrAmountMismatch)
		}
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
	if err := e.ready(); err != nil {
		return nil, err
	}
	ctx = ctxOrBackground(ctx)
	if err := e.requireProvider(e.caps.AirtelTx); err != nil {
		return nil, err
	}
	tenantID = strings.TrimSpace(tenantID)
	transactionID = strings.TrimSpace(transactionID)
	if tenantID == "" || transactionID == "" {
		return nil, fmt.Errorf("tenant_id and transaction_id are required")
	}
	normalized, err := money.NormalizeKenyanMSISDN(msisdn)
	if err != nil {
		return nil, err
	}
	msisdn = normalized
	res, err := e.caps.AirtelTx.QueryTransaction(ctx, msisdn, transactionID)
	if err != nil {
		return nil, err
	}
	if res == nil {
		return nil, fmt.Errorf("provider returned no response")
	}
	if err := e.log(ctx, tenantID, "airtel.status.queried", "payment", transactionID, map[string]any{"status": res.Status}); err != nil {
		return nil, err
	}
	return res, nil
}

// QueryAirtelBalance returns an Airtel wallet balance.
func (e *Engine) QueryAirtelBalance(ctx context.Context, tenantID, msisdn string) (*gateway.AirtelBalanceResponse, error) {
	if err := e.ready(); err != nil {
		return nil, err
	}
	ctx = ctxOrBackground(ctx)
	if err := e.requireProvider(e.caps.AirtelTx); err != nil {
		return nil, err
	}
	tenantID = strings.TrimSpace(tenantID)
	if tenantID == "" {
		return nil, fmt.Errorf("tenant_id is required")
	}
	msisdn, err := money.NormalizeKenyanMSISDN(msisdn)
	if err != nil {
		return nil, err
	}
	res, err := e.caps.AirtelTx.QueryBalance(ctx, msisdn)
	if err != nil {
		return nil, err
	}
	if res == nil {
		return nil, fmt.Errorf("provider returned no response")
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
	if receipt != "" {
		pi.ExternalRef = receipt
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

func (e *Engine) findPaymentByRef(ctx context.Context, tenantID, externalRef, altRef string, rails ...store.PaymentRail) (*store.PaymentIntent, error) {
	list, err := e.store.ListPayments(ctx, store.Filter{TenantID: tenantID})
	if err != nil {
		return nil, err
	}
	for _, p := range list {
		if p == nil || !slices.Contains(rails, p.Rail) {
			continue
		}
		// Only provider-assigned / caller-visible payment identifiers may
		// match a callback. Idempotency keys are private to the caller and must
		// never let a webhook settle an unrelated payment.
		matchExternal := externalRef != "" && (p.ExternalRef == externalRef || altRef != "" && p.Rail == store.RailAirtelMoney && p.ID == altRef)
		matchAlternate := altRef != "" && (p.CheckoutRequestID == altRef || !e.caps.Production && p.OrderReference == altRef)
		if matchExternal || matchAlternate {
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
	if pi.AmountCents <= 0 || pi.ReversedCents < 0 || pi.ReversedCents > pi.AmountCents {
		return fmt.Errorf("%w: inconsistent stored reversal amount", money.ErrInvalidAmount)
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
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// validateB2BCommandID canonicalizes Daraja B2B command IDs. Empty keeps
// the gateway default (BusinessPayment); anything else unknown is rejected
// before an operation is reserved, so a typo cannot strand a Created
// provider operation.
func validateB2BCommandID(raw string) (string, error) {
	for _, cmd := range []string{"BusinessPayment", "BusinessPayBill", "BusinessBuyGoods", "DisburseFundsToBusiness"} {
		if strings.EqualFold(strings.TrimSpace(raw), cmd) {
			return cmd, nil
		}
	}
	if strings.TrimSpace(raw) == "" {
		return "", nil
	}
	return "", fmt.Errorf("invalid B2B command_id %q (expected BusinessPayment, BusinessPayBill, BusinessBuyGoods, or DisburseFundsToBusiness)", raw)
}
