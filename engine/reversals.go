package engine

import (
	"context"
	"errors"
	"fmt"
	"math/bits"
	"strings"
	"time"

	"github.com/villefridus-ii-gitau/kenya-payments/gateway"
	"github.com/villefridus-ii-gitau/kenya-payments/money"
	"github.com/villefridus-ii-gitau/kenya-payments/store"
)

var errAlreadyReversed = errors.New("payment already reversed")

// ReversePayment reserves a full or partial M-Pesa reversal. On acceptance the
// payment carries a pending operation ID until the provider confirms the result.
func (e *Engine) ReversePayment(ctx context.Context, req gateway.ReversalRequest) (*store.PaymentIntent, error) {
	if err := e.ready(); err != nil {
		return nil, err
	}
	ctx = ctxOrBackground(ctx)
	if err := e.requireProvider(e.caps.Reversal); err != nil {
		return nil, err
	}
	req.TenantID, req.TransactionID = strings.TrimSpace(req.TenantID), strings.TrimSpace(req.TransactionID)
	req.IdempotencyKey = strings.TrimSpace(req.IdempotencyKey)
	if req.TenantID == "" || req.TransactionID == "" {
		return nil, fmt.Errorf("tenant_id and transaction_id are required")
	}
	if err := e.requireIdempotencyKey(req.IdempotencyKey); err != nil {
		return nil, err
	}
	reversalType, err := validateReversalType(req.ReversalType)
	if err != nil {
		return nil, err
	}
	req.ReversalType = reversalType
	ops, err := e.providerOperations()
	if err != nil {
		return nil, err
	}
	op, err := newProviderOperation(req.TenantID, darajaReversal, req.IdempotencyKey, "", req)
	if err != nil {
		return nil, err
	}
	unlock := e.dispatchLock()
	defer unlock()
	op, payment, created, err := e.reserveReversal(ctx, ops, op, req.TransactionID, req.AmountCents,
		reversalType == gateway.ReversalFull, store.RailMpesaSTK, store.RailMpesaC2B)
	if errors.Is(err, errAlreadyReversed) {
		return payment, nil
	}
	if err != nil {
		return nil, err
	}
	if !created {
		if op.Status == store.StatusCreated {
			return nil, &OperationPendingError{OperationID: op.ID}
		}
		return e.store.GetPayment(ctx, op.TenantID, op.TargetID)
	}
	req.OriginatorConversationID, req.AmountCents = op.OriginatorConversationID, op.AmountCents
	if reversalType == gateway.ReversalFull && payment.ReversedCents > 0 {
		req.ReversalType = gateway.ReversalPartial // Send the exact remaining amount to Daraja.
	}
	res, err := e.caps.Reversal.Reverse(ctx, req)
	if err != nil {
		return nil, &OperationPendingError{OperationID: op.ID, Cause: err}
	}
	if res == nil {
		return nil, &OperationPendingError{OperationID: op.ID, Cause: errors.New("provider returned no reversal response")}
	}
	if _, err := e.acceptProviderOperation(ctx, ops, op, res.OriginatorConversationID, res.ConversationID,
		res.ResponseCode, res.ResponseDescription, res.Confirmed); err != nil {
		return nil, err
	}
	// The operation is persisted even if the original caller disconnects.
	return e.store.GetPayment(ctx, op.TenantID, op.TargetID)
}

func (e *Engine) reserveReversal(ctx context.Context, ops store.ProviderOperationStore, op *store.ProviderOperation, receipt string, requestedAmount int64, full bool, rails ...store.PaymentRail) (*store.ProviderOperation, *store.PaymentIntent, bool, error) {
	var payment *store.PaymentIntent
	reserved, created, err := e.reserveProviderOperation(ctx, ops, op, func(ctx context.Context) error {
		var err error
		payment, err = e.findPaymentByRef(ctx, op.TenantID, receipt, "", rails...)
		if err != nil {
			return err
		}
		if payment == nil {
			return store.ErrNotFound
		}
		if payment.Status == store.StatusReversed || (op.Kind == airtelRefund && payment.Status == store.StatusRefunded) {
			return errAlreadyReversed
		}
		if payment.PendingReversalID != "" {
			return &OperationPendingError{OperationID: payment.PendingReversalID}
		}
		if payment.Status != store.StatusSucceeded {
			return fmt.Errorf("only succeeded payments can be reversed (status=%s)", payment.Status)
		}
		remaining := payment.AmountCents - payment.ReversedCents
		amount := requestedAmount
		if full {
			if amount != 0 && amount != remaining {
				return fmt.Errorf("%w: full reversal requires the remaining amount", money.ErrInvalidAmount)
			}
			amount = remaining
		}
		if err := validateReversalAmount(amount, payment); err != nil {
			return err
		}
		op.TargetID, op.AmountCents = payment.ID, amount
		return nil
	}, func(ctx context.Context) error {
		payment.PendingReversalID, payment.UpdatedAt = op.ID, time.Now().UTC()
		return e.store.SavePayment(ctx, payment)
	})
	return reserved, payment, created, err
}

// HandleReversalResult applies a verified result using provider conversation IDs.
func (e *Engine) HandleReversalResult(ctx context.Context, tenantID string, raw []byte) (*store.PaymentIntent, bool, error) {
	if err := e.ready(); err != nil {
		return nil, false, err
	}
	ctx = ctxOrBackground(ctx)
	result, err := gateway.ParseReversalResult(raw)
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
			return nil, false, fmt.Errorf("tenant_id is required for reversal results in production")
		}
		tenantID = "default"
	}
	return updateWebhook(e, ctx, func(ctx context.Context) (*store.PaymentIntent, bool, error) {
		op, err := resolveProviderOperation(ctx, ops, tenantID, darajaReversal, result)
		if err != nil {
			return nil, false, err
		}
		replay, err := e.finalizeProviderOperation(ctx, ops, op, result)
		if err != nil {
			return nil, replay, err
		}
		payment, err := e.store.GetPayment(ctx, op.TenantID, op.TargetID)
		if err == nil && payment == nil {
			err = store.ErrNotFound
		}
		return payment, replay, err
	})
}

func (e *Engine) bookReservedReversal(ctx context.Context, op *store.ProviderOperation, succeeded bool) error {
	pi, err := e.store.GetPayment(ctx, op.TenantID, op.TargetID)
	if err != nil {
		return err
	}
	if pi == nil {
		return store.ErrNotFound
	}
	if pi.PendingReversalID != op.ID || pi.Status != store.StatusSucceeded {
		return ErrIdempotencyConflict
	}
	if succeeded {
		memo := "M-Pesa reversal"
		if op.Kind == airtelRefund {
			memo = "Airtel refund"
		}
		lines, err := reversalLines(pi, op.AmountCents, memo)
		if err != nil {
			return err
		}
		if err := e.postOperationJournal(ctx, op, "reversal", memo, lines); err != nil {
			return err
		}
		applyReversal(pi, op.AmountCents)
		if op.Kind == airtelRefund && pi.Status == store.StatusReversed {
			pi.Status = store.StatusRefunded
		}
	}
	pi.PendingReversalID, pi.UpdatedAt = "", time.Now().UTC()
	return e.store.SavePayment(ctx, pi)
}

func reversalLines(pi *store.PaymentIntent, amount int64, reason string) ([]store.LedgerLine, error) {
	if err := validateReversalAmount(amount, pi); err != nil {
		return nil, err
	}
	if pi.PlatformFeeCents < 0 || pi.PlatformFeeCents > pi.AmountCents {
		return nil, fmt.Errorf("invalid recorded platform fee")
	}
	clearing := "mpesa_clearing"
	switch pi.Rail {
	case store.RailCard:
		clearing = "card_clearing"
	case store.RailAirtelMoney:
		clearing = "airtel_clearing"
	}
	// Prorate the cumulative reversal and subtract previous cents so a full
	// sequence of partial reversals always returns the original fee exactly.
	prorate := func(cents int64) int64 {
		high, low := bits.Mul64(uint64(pi.PlatformFeeCents), uint64(cents))
		fee, _ := bits.Div64(high, low, uint64(pi.AmountCents))
		return int64(fee)
	}
	fee := prorate(pi.ReversedCents+amount) - prorate(pi.ReversedCents)
	beneficiary := amount - fee
	lines := []store.LedgerLine{{Account: clearing, Currency: pi.Currency, CreditCents: amount, Description: reason}}
	if fee > 0 {
		lines = append(lines, store.LedgerLine{Account: "platform_fee_revenue", Currency: pi.Currency, DebitCents: fee})
	}
	if beneficiary > 0 {
		account := firstNonBlank(pi.BeneficiaryAccount, "merchant_revenue")
		lines = append(lines, store.LedgerLine{Account: account, Currency: pi.Currency, DebitCents: beneficiary})
	}
	return lines, nil
}

func applyReversal(pi *store.PaymentIntent, amount int64) {
	now := time.Now().UTC()
	pi.ReversedCents += amount
	pi.UpdatedAt = now
	if pi.ReversedCents == pi.AmountCents {
		pi.Status, pi.RefundedAt = store.StatusReversed, &now
	}
}
