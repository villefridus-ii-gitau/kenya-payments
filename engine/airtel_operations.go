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

// AirtelConfirmation is a final result from the host's authenticated Airtel
// result or status integration. A success includes the exact amount and currency.
type AirtelConfirmation struct {
	ReferenceID   string
	TransactionID string
	Status        store.PaymentStatus
	AmountCents   int64
	Currency      string
}

// RefundAirtel submits an Airtel refund. An accepted refund remains pending
// until ConfirmAirtelRefund receives a verified final result.
func (e *Engine) RefundAirtel(ctx context.Context, req gateway.AirtelRefundRequest) (*store.PaymentIntent, error) {
	if err := e.ready(); err != nil {
		return nil, err
	}
	ctx = ctxOrBackground(ctx)
	if err := e.requireProvider(e.caps.Refund); err != nil {
		return nil, err
	}
	req.TenantID = strings.TrimSpace(req.TenantID)
	req.OriginalTransactionID = strings.TrimSpace(req.OriginalTransactionID)
	req.IdempotencyKey = strings.TrimSpace(req.IdempotencyKey)
	if req.TenantID == "" || req.OriginalTransactionID == "" {
		return nil, fmt.Errorf("tenant_id and original_transaction_id are required")
	}
	if req.AmountCents < 0 {
		return nil, fmt.Errorf("amount_cents cannot be negative")
	}
	if strings.TrimSpace(req.MSISDN) != "" {
		// Validate before reserving: a locally detectable phone error
		// used to strand the operation in Created forever.
		phone, err := money.NormalizeKenyanMSISDN(req.MSISDN)
		if err != nil {
			return nil, err
		}
		req.MSISDN = phone
	}
	if err := e.requireIdempotencyKey(req.IdempotencyKey); err != nil {
		return nil, err
	}
	ops, err := e.providerOperations()
	if err != nil {
		return nil, err
	}
	ref, err := gateway.NewAirtelReference()
	if err != nil {
		return nil, err
	}
	op, err := newProviderOperation(req.TenantID, airtelRefund, req.IdempotencyKey, ref, req)
	if err != nil {
		return nil, err
	}
	unlock := e.dispatchLock()
	defer unlock()
	op, payment, created, err := e.reserveReversal(ctx, ops, op, req.OriginalTransactionID, req.AmountCents, req.AmountCents == 0, store.RailAirtelMoney)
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
	req.ReferenceID, req.AmountCents = op.OriginatorConversationID, op.AmountCents
	res, err := e.caps.Refund.Refund(ctx, req)
	if err != nil {
		return nil, &OperationPendingError{OperationID: op.ID, Cause: err}
	}
	if res == nil || res.AmountCents != 0 && res.AmountCents != op.AmountCents {
		return nil, &OperationPendingError{OperationID: op.ID, Cause: errors.New("invalid Airtel refund acknowledgement")}
	}
	status, err := store.NormalizeStatus(res.Status)
	if err != nil {
		return nil, &OperationPendingError{OperationID: op.ID, Cause: err}
	}
	if _, err := e.acceptProviderOperation(ctx, ops, op, res.ReferenceID, "", "", "", status == store.StatusSucceeded); err != nil {
		return nil, err
	}
	return e.store.GetPayment(ctx, op.TenantID, op.TargetID)
}

// ConfirmAirtelRefund replaces a pending reversal with a verified final result.
func (e *Engine) ConfirmAirtelRefund(ctx context.Context, tenantID, operationID string, result AirtelConfirmation) (*store.ProviderOperation, bool, error) {
	if err := e.ready(); err != nil {
		return nil, false, err
	}
	ctx = ctxOrBackground(ctx)
	ops, err := e.providerOperations()
	if err != nil {
		return nil, false, err
	}
	return updateWebhook(e, ctx, func(ctx context.Context) (*store.ProviderOperation, bool, error) {
		op, err := ops.GetProviderOperation(ctx, strings.TrimSpace(tenantID), operationID)
		if err != nil {
			return nil, false, err
		}
		if op == nil {
			return nil, false, store.ErrNotFound
		}
		if op.Kind != airtelRefund || result.ReferenceID == "" || !slices.Contains(op.References(), result.ReferenceID) {
			return nil, false, store.ErrNotFound
		}
		if err := validateAirtelConfirmation(result, op.AmountCents, "KES"); err != nil {
			return nil, false, err
		}
		if op.Status == store.StatusSucceeded || op.Status == store.StatusFailed {
			if op.Status != result.Status || op.TransactionID != "" && op.TransactionID != result.TransactionID {
				return nil, false, ErrIdempotencyConflict
			}
			return op, true, nil
		}
		err = e.finishProviderOperation(ctx, ops, op, result.TransactionID, result.Status == store.StatusSucceeded)
		return op, false, err
	})
}

// ConfirmAirtelPayout records a verified final payout result and its journal.
func (e *Engine) ConfirmAirtelPayout(ctx context.Context, tenantID, payoutID string, result AirtelConfirmation) (*store.Payout, bool, error) {
	if err := e.ready(); err != nil {
		return nil, false, err
	}
	ctx = ctxOrBackground(ctx)
	return updateWebhook(e, ctx, func(ctx context.Context) (*store.Payout, bool, error) {
		payout, err := e.store.GetPayout(ctx, strings.TrimSpace(tenantID), payoutID)
		if err != nil {
			return nil, false, err
		}
		if payout == nil {
			return nil, false, store.ErrNotFound
		}
		if payout.Rail != store.RailAirtelMoney || result.ReferenceID == "" ||
			(result.ReferenceID != payout.ID && result.ReferenceID != payout.OriginatorConversationID && result.ReferenceID != payout.ExternalRef) {
			return nil, false, store.ErrNotFound
		}
		if err := validateAirtelConfirmation(result, payout.AmountCents, payout.Currency); err != nil {
			return nil, false, err
		}
		if payout.Status == store.StatusSucceeded || payout.Status == store.StatusFailed {
			if payout.Status != result.Status || result.Status == store.StatusSucceeded && payout.ExternalRef != "" && payout.ExternalRef != result.TransactionID {
				return nil, false, ErrIdempotencyConflict
			}
			return payout, true, nil
		}
		payout.Status = result.Status
		if payout.Status == store.StatusSucceeded {
			now := time.Now().UTC()
			payout.ExternalRef, payout.CompletedAt = result.TransactionID, &now
		}
		if err := e.savePayoutResult(ctx, payout); err != nil {
			return nil, false, err
		}
		err = e.log(ctx, payout.TenantID, "airtel.payout.result", "payout", payout.ID, map[string]any{"status": payout.Status})
		return payout, false, err
	})
}

func validateAirtelConfirmation(result AirtelConfirmation, amount int64, currency string) error {
	switch result.Status {
	case store.StatusFailed:
		// A failed confirmation may omit amount/currency, but values it
		// does carry must agree with the operation - a failed result for
		// a different amount must not be booked against this operation.
		if result.AmountCents != 0 && result.AmountCents != amount {
			return money.ErrAmountMismatch
		}
		if result.Currency != "" && !strings.EqualFold(result.Currency, currency) {
			return money.ErrAmountMismatch
		}
		return nil
	case store.StatusSucceeded:
		if strings.TrimSpace(result.TransactionID) == "" {
			return fmt.Errorf("a successful Airtel result requires a transaction ID")
		}
		if result.AmountCents != amount || !strings.EqualFold(result.Currency, currency) {
			return money.ErrAmountMismatch
		}
		return nil
	default:
		return fmt.Errorf("Airtel confirmation requires a terminal succeeded or failed status")
	}
}
