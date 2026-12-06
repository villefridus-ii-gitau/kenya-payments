package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"time"
)

// ProviderOperation is the durable state of an asynchronous provider request.
type ProviderOperation struct {
	ID                       string        `json:"id"`
	TenantID                 string        `json:"tenant_id"`
	Kind                     string        `json:"kind"`
	RequestHash              string        `json:"request_hash,omitempty"`
	OriginatorConversationID string        `json:"originator_conversation_id"`
	ProviderOriginatorID     string        `json:"provider_originator_id,omitempty"`
	ConversationID           string        `json:"conversation_id,omitempty"`
	TransactionID            string        `json:"transaction_id,omitempty"`
	TargetID                 string        `json:"target_id"`
	AmountCents              int64         `json:"amount_cents"`
	Status                   PaymentStatus `json:"status"`
	ResponseCode             string        `json:"response_code,omitempty"`
	ResponseDescription      string        `json:"response_description,omitempty"`
	CreatedAt                time.Time     `json:"created_at"`
	UpdatedAt                time.Time     `json:"updated_at"`
}

// ProviderOperationStore persists requests and their provider correlation IDs.
// Reservations and new correlation IDs must reject conflicts atomically.
type ProviderOperationStore interface {
	ReserveProviderOperation(context.Context, *ProviderOperation) error
	SaveProviderOperation(context.Context, *ProviderOperation) error
	GetProviderOperation(ctx context.Context, tenantID, id string) (*ProviderOperation, error)
	GetProviderOperationByReference(ctx context.Context, tenantID, kind, reference string) (*ProviderOperation, error)
}

// ProviderOperationKey makes exact, fixed-width keys for storage indexes.
func ProviderOperationKey(parts ...string) string {
	encoded, _ := json.Marshal(parts)
	digest := sha256.Sum256(encoded)
	return hex.EncodeToString(digest[:])
}

// References returns the identifiers a provider can use in a result callback.
func (p *ProviderOperation) References() []string {
	if p == nil {
		return nil
	}
	refs := make([]string, 0, 3)
	for _, value := range []string{p.OriginatorConversationID, p.ProviderOriginatorID, p.ConversationID} {
		if value != "" && !slices.Contains(refs, value) {
			refs = append(refs, value)
		}
	}
	return refs
}
