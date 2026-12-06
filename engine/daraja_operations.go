package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/villefridus-ii-gitau/kenya-payments/gateway"
	"github.com/villefridus-ii-gitau/kenya-payments/money"
	"github.com/villefridus-ii-gitau/kenya-payments/store"
)

const (
	darajaB2B      = "mpesa_b2b"
	darajaReversal = "mpesa_reversal"
	airtelRefund   = "airtel_refund"
)

func (e *Engine) providerOperations() (store.ProviderOperationStore, error) {
	ops, ok := e.primaryStore().(store.ProviderOperationStore)
	if !ok {
		return nil, fmt.Errorf("%w: store requires ProviderOperationStore", ErrProviderUnavailable)
	}
	return ops, nil
}

// GetProviderOperation returns a tenant's current B2B, reversal, or refund state.
func (e *Engine) GetProviderOperation(ctx context.Context, tenantID, operationID string) (*store.ProviderOperation, error) {
	if err := e.ready(); err != nil {
		return nil, err
	}
	ctx = ctxOrBackground(ctx)
	ops, err := e.providerOperations()
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(tenantID) == "" || strings.TrimSpace(operationID) == "" {
		return nil, store.ErrNotFound
	}
	return ops.GetProviderOperation(ctx, strings.TrimSpace(tenantID), strings.TrimSpace(operationID))
}

func newProviderOperation(tenant, kind, key, originator string, request any) (*store.ProviderOperation, error) {
	if key == "" {
		var err error
		key, err = randID("")
		if err != nil {
			return nil, err
		}
	}
	raw, err := json.Marshal(request)
	if err != nil {
		return nil, err
	}
	id := "op_" + store.ProviderOperationKey(tenant, kind, key)
	if originator == "" {
		originator = "kp-" + id[3:35]
	}
	now := time.Now().UTC()
	return &store.ProviderOperation{
		ID: id, TenantID: tenant, Kind: kind, Status: store.StatusCreated,
		RequestHash: store.ProviderOperationKey(string(raw)), OriginatorConversationID: originator,
		CreatedAt: now, UpdatedAt: now,
	}, nil
}

func (e *Engine) reserveProviderOperation(ctx context.Context, ops store.ProviderOperationStore, op *store.ProviderOperation, check, afterReserve func(context.Context) error) (*store.ProviderOperation, bool, error) {
	var result *store.ProviderOperation
	var created bool
	err := e.update(ctx, func(ctx context.Context) error {
		created = false
		existing, err := ops.GetProviderOperation(ctx, op.TenantID, op.ID)
		if err == nil && existing != nil {
			if existing.RequestHash != op.RequestHash {
				return ErrIdempotencyConflict
			}
			result = existing
			return nil
		}
		if !errors.Is(err, store.ErrNotFound) {
			return err
		}
		if err := check(ctx); err != nil {
			return err
		}
		if err := ops.ReserveProviderOperation(ctx, op); err != nil {
			return err
		}
		if afterReserve != nil {
			if err := afterReserve(ctx); err != nil {
				return err
			}
		}
		result, created = op, true
		return nil
	})
	if errors.Is(err, store.ErrAlreadyExists) {
		// A concurrent reservation can become visible after the transaction exits.
		existing, lookupErr := ops.GetProviderOperation(ctx, op.TenantID, op.ID)
		if lookupErr == nil && existing != nil && existing.RequestHash == op.RequestHash {
			return existing, false, nil
		}
		if lookupErr != nil && !errors.Is(lookupErr, store.ErrNotFound) {
			return nil, false, lookupErr
		}
		err = ErrIdempotencyConflict
	}
	return result, created, err
}

func (e *Engine) acceptProviderOperation(ctx context.Context, ops store.ProviderOperationStore, op *store.ProviderOperation, originator, conversation, code, description string, confirmed bool) (*store.ProviderOperation, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	var current *store.ProviderOperation
	err := e.update(ctx, func(ctx context.Context) error {
		var err error
		current, err = ops.GetProviderOperation(ctx, op.TenantID, op.ID)
		if err != nil {
			return err
		}
		if current == nil {
			return store.ErrNotFound
		}
		if current.Status != store.StatusCreated {
			return nil // The result arrived before the initiation response.
		}
		current.ProviderOriginatorID, current.ConversationID = originator, conversation
		current.ResponseCode, current.ResponseDescription = code, description
		current.UpdatedAt = time.Now().UTC()
		current.Status = store.StatusPending
		if confirmed {
			if err := e.bookProviderOperation(ctx, current, true); err != nil {
				return err
			}
			current.Status = store.StatusSucceeded
		}
		if err := ops.SaveProviderOperation(ctx, current); err != nil {
			return err
		}
		return e.log(ctx, op.TenantID, op.Kind+".accepted", "provider_operation", op.ID, map[string]any{"status": current.Status})
	})
	if err != nil {
		return nil, &OperationPendingError{OperationID: op.ID, Cause: err}
	}
	return current, nil
}

func resolveProviderOperation(ctx context.Context, ops store.ProviderOperationStore, tenantID, kind string, result *gateway.ResultCallback) (*store.ProviderOperation, error) {
	var found *store.ProviderOperation
	for _, ref := range []string{result.OriginatorConversationID, result.ConversationID} {
		if ref == "" {
			continue
		}
		candidate, err := ops.GetProviderOperationByReference(ctx, tenantID, kind, ref)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if candidate == nil {
			continue
		}
		if candidate.Kind != kind || candidate.TenantID != tenantID {
			return nil, store.ErrNotFound
		}
		if found != nil && found.ID != candidate.ID {
			return nil, store.ErrNotFound
		}
		found = candidate
	}
	if found == nil || (found.ConversationID != "" && result.ConversationID != "" && found.ConversationID != result.ConversationID) ||
		(found.ProviderOriginatorID != "" && result.OriginatorConversationID != "" && found.OriginatorConversationID != result.OriginatorConversationID && found.ProviderOriginatorID != result.OriginatorConversationID) {
		return nil, store.ErrNotFound
	}
	return found, nil
}

func (e *Engine) finalizeProviderOperation(ctx context.Context, ops store.ProviderOperationStore, op *store.ProviderOperation, result *gateway.ResultCallback) (bool, error) {
	if op.Status == store.StatusSucceeded || op.Status == store.StatusFailed {
		// A terminal operation replaying the same outcome is a replay; a
		// contradictory redelivery (success after failure or vice versa,
		// or a different transaction ID) is a conflict, not a silent
		// replay - mirroring ConfirmAirtelRefund.
		if result.Succeeded() != (op.Status == store.StatusSucceeded) {
			return false, ErrIdempotencyConflict
		}
		if result.TransactionID != "" && op.TransactionID != "" && result.TransactionID != op.TransactionID {
			return false, ErrIdempotencyConflict
		}
		return true, nil
	}
	code := strconv.FormatInt(result.ResultCode, 10)
	if !result.Succeeded() && gateway.ClassifyProviderError(&gateway.ProviderError{Provider: "mpesa", StatusCode: 200, Code: code}).Kind == gateway.KindTransient {
		return false, &OperationPendingError{OperationID: op.ID}
	}
	if result.Succeeded() {
		if result.TransactionID == "" && e.caps.Production {
			return false, fmt.Errorf("provider confirmation requires a transaction ID")
		}
		amount, present, err := result.AmountCents("TransactionAmount", "ReversalAmount", "Amount")
		if err != nil || present && amount != op.AmountCents {
			return false, money.ErrAmountMismatch
		}
	}
	op.ConversationID = firstNonBlank(op.ConversationID, result.ConversationID)
	op.ProviderOriginatorID = firstNonBlank(op.ProviderOriginatorID, result.OriginatorConversationID)
	op.ResponseCode, op.ResponseDescription = code, result.ResultDesc
	return false, e.finishProviderOperation(ctx, ops, op, result.TransactionID, result.Succeeded())
}

func (e *Engine) finishProviderOperation(ctx context.Context, ops store.ProviderOperationStore, op *store.ProviderOperation, transactionID string, succeeded bool) error {
	if err := e.bookProviderOperation(ctx, op, succeeded); err != nil {
		return err
	}
	op.TransactionID, op.UpdatedAt = transactionID, time.Now().UTC()
	op.Status = store.StatusFailed
	if succeeded {
		op.Status = store.StatusSucceeded
	}
	if err := ops.SaveProviderOperation(ctx, op); err != nil {
		return err
	}
	return e.log(ctx, op.TenantID, op.Kind+".result", "provider_operation", op.ID, map[string]any{"status": op.Status, "result_code": op.ResponseCode})
}

func (e *Engine) bookProviderOperation(ctx context.Context, op *store.ProviderOperation, succeeded bool) error {
	if op.Kind == darajaReversal || op.Kind == airtelRefund {
		return e.bookReservedReversal(ctx, op, succeeded)
	}
	if !succeeded {
		return nil
	}
	return e.postOperationJournal(ctx, op, "b2b", "B2B transfer", []store.LedgerLine{
		{Account: "mpesa_working_capital", Currency: "KES", DebitCents: op.AmountCents},
		{Account: "b2b_recipient:" + op.TargetID, Currency: "KES", CreditCents: op.AmountCents},
	})
}

func (e *Engine) postOperationJournal(ctx context.Context, op *store.ProviderOperation, refType, memo string, lines []store.LedgerLine) error {
	journal, err := e.findJournal(ctx, op.TenantID, refType, op.ID)
	if err != nil {
		return err
	}
	if journal != nil {
		if journal.TotalDebits != op.AmountCents || journal.TotalCredits != op.AmountCents {
			return money.ErrAmountMismatch
		}
		return nil
	}
	return e.postJournalIdempotent(ctx, op.TenantID, refType, op.ID, memo, lines)
}
