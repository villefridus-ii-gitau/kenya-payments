package sql

import (
	"context"
	stdsql "database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/villefridus-ii-gitau/kenya-payments/store"
)

func (s *Store) ReserveProviderOperation(ctx context.Context, op *store.ProviderOperation) error {
	if err := s.ready(); err != nil {
		return err
	}
	ctx = ctxOrBackground(ctx)
	return s.writeProviderOperation(ctx, op, true)
}

func (s *Store) SaveProviderOperation(ctx context.Context, op *store.ProviderOperation) error {
	if err := s.ready(); err != nil {
		return err
	}
	ctx = ctxOrBackground(ctx)
	return s.writeProviderOperation(ctx, op, false)
}

func (s *Store) writeProviderOperation(ctx context.Context, op *store.ProviderOperation, reserve bool) error {
	if op == nil || !validRecordIDs(op.TenantID, op.ID) || !validIDPart(op.Kind) || !validIDPart(op.OriginatorConversationID) {
		return fmt.Errorf("provider operation requires an ID, tenant, kind, and originator reference")
	}
	return s.Transact(ctx, func(ctx context.Context) error {
		if reserve {
			raw, err := json.Marshal(op)
			if err != nil {
				return err
			}
			if err := s.insert(ctx, "provider_operations", op.ID, op.TenantID, nil, raw); err != nil {
				return err
			}
		} else if err := s.upsert(ctx, "provider_operations", op.ID, op.TenantID, "", op); err != nil {
			return err
		}
		refPayload, _ := json.Marshal(op.ID)
		for _, ref := range op.References() {
			key := store.ProviderOperationKey(op.TenantID, op.Kind, ref)
			err := s.insert(ctx, "provider_operation_refs", key, op.TenantID, nil, refPayload)
			if !errors.Is(err, store.ErrAlreadyExists) {
				if err != nil {
					return err
				}
				continue
			}
			id, err := s.providerOperationReference(ctx, key)
			if err != nil {
				return err
			}
			if id != op.ID {
				return store.ErrAlreadyExists
			}
		}
		return nil
	})
}

func (s *Store) providerOperationReference(ctx context.Context, key string) (string, error) {
	var raw string
	query := fmt.Sprintf("SELECT payload FROM %s WHERE id=%s", s.table("provider_operation_refs"), s.ph(1))
	if err := s.scanRowRetryBusy(ctx, &raw, query, key); err != nil {
		if errors.Is(err, stdsql.ErrNoRows) {
			return "", store.ErrNotFound
		}
		return "", err
	}
	var id string
	if err := json.Unmarshal([]byte(raw), &id); err != nil {
		return "", err
	}
	return id, nil
}

func (s *Store) GetProviderOperation(ctx context.Context, tenantID, id string) (*store.ProviderOperation, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	ctx = ctxOrBackground(ctx)
	var raw string
	query := fmt.Sprintf("SELECT payload FROM %s WHERE id=%s AND tenant_id=%s", s.table("provider_operations"), s.ph(1), s.ph(2))
	if err := s.scanRowRetryBusy(ctx, &raw, query, id, tenantID); err != nil {
		if errors.Is(err, stdsql.ErrNoRows) {
			return nil, store.ErrNotFound
		}
		return nil, err
	}
	var op store.ProviderOperation
	if err := json.Unmarshal([]byte(raw), &op); err != nil {
		return nil, fmt.Errorf("corrupt stored provider operation: %w", err)
	}
	if op.TenantID != tenantID || op.ID != id {
		return nil, store.ErrNotFound
	}
	return &op, nil
}

func (s *Store) GetProviderOperationByReference(ctx context.Context, tenantID, kind, reference string) (*store.ProviderOperation, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	ctx = ctxOrBackground(ctx)
	id, err := s.providerOperationReference(ctx, store.ProviderOperationKey(tenantID, kind, reference))
	if err != nil {
		return nil, err
	}
	return s.GetProviderOperation(ctx, tenantID, id)
}
