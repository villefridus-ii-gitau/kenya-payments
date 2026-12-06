package nosql

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/villefridus-ii-gitau/kenya-payments/store"
)

const providerOperations = "provider_operations"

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
	s.mu.Lock()
	defer s.mu.Unlock()
	refs := op.References()
	records, err := s.col.List(ctx, providerOperations)
	if err != nil {
		return err
	}
	for _, raw := range records {
		var existing store.ProviderOperation
		if err := json.Unmarshal(raw, &existing); err != nil {
			return err
		}
		if existing.TenantID != op.TenantID || existing.Kind != op.Kind {
			continue
		}
		if existing.ID == op.ID {
			if reserve {
				return store.ErrAlreadyExists
			}
			continue
		}
		for _, ref := range existing.References() {
			if slices.Contains(refs, ref) {
				return store.ErrAlreadyExists
			}
		}
	}
	return s.putTenant(ctx, providerOperations, op.TenantID, op.ID, op)
}

func (s *Store) GetProviderOperation(ctx context.Context, tenantID, id string) (*store.ProviderOperation, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	ctx = ctxOrBackground(ctx)
	s.mu.RLock()
	defer s.mu.RUnlock()
	raw, err := s.col.Get(ctx, providerOperations, tenantID+"::"+id)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	if len(raw) == 0 {
		return nil, store.ErrNotFound
	}
	var op store.ProviderOperation
	if err := json.Unmarshal(raw, &op); err != nil {
		return nil, err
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
	s.mu.RLock()
	defer s.mu.RUnlock()
	records, err := s.col.List(ctx, providerOperations)
	if err != nil {
		return nil, err
	}
	for _, raw := range records {
		var op store.ProviderOperation
		if err := json.Unmarshal(raw, &op); err != nil {
			return nil, err
		}
		if op.TenantID == tenantID && op.Kind == kind && slices.Contains(op.References(), reference) {
			return &op, nil
		}
	}
	return nil, store.ErrNotFound
}
