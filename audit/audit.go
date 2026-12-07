// Package audit implements the tamper-evident, SHA-256 hash-chained audit
// trail for Kenya Payments financial events.
package audit

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/villefridus-ii-gitau/kenya-payments/redaction"
	"github.com/villefridus-ii-gitau/kenya-payments/store"
)

type Event struct {
	TenantID     string
	ActorID      string
	Action       string
	ResourceType string
	ResourceID   string
	Outcome      string
	Details      map[string]any
}

type ChainVerification struct {
	TenantID         string `json:"tenant_id"`
	Valid            bool   `json:"valid"`
	EntryCount       int    `json:"entry_count"`
	HeadHash         string `json:"head_hash,omitempty"`
	BrokenAtSequence int64  `json:"broken_at_sequence,omitempty"`
	Reason           string `json:"reason,omitempty"`
}

type Logger struct {
	mu    sync.Mutex
	store store.Store
}

func NewLogger(st store.Store) *Logger { return &Logger{store: st} }

func (l *Logger) Record(ctx context.Context, ev Event) (*store.AuditEntry, error) {
	if l == nil || l.store == nil {
		return nil, fmt.Errorf("audit logger is not configured")
	}
	ctx = ctxOrBackground(ctx)
	tenantID := strings.TrimSpace(ev.TenantID)
	if tenantID == "" {
		// An empty tenant would create a shadow hash chain that no
		// tenant-scoped verification can ever see.
		return nil, fmt.Errorf("tenant_id is required for audit events")
	}
	outcome := strings.TrimSpace(ev.Outcome)
	if outcome == "" {
		outcome = "ok"
	}
	id, err := randID("aud")
	if err != nil {
		return nil, err
	}
	details := redaction.RedactMap(ev.Details)
	if details != nil {
		// Fail here rather than hashing a constant empty payload: details
		// that cannot be marshaled (NaN, Inf, funcs, channels) would
		// otherwise all hash as sha256("") and become tamper-undetectable
		// with a store that does not marshal before persisting.
		if _, err := json.Marshal(details); err != nil {
			return nil, fmt.Errorf("audit details cannot be encoded: %w", err)
		}
	}
	entry := &store.AuditEntry{
		ID: id, TenantID: tenantID,
		Timestamp: time.Now().UTC(), ActorID: strings.TrimSpace(ev.ActorID), Action: strings.TrimSpace(ev.Action),
		ResourceType: strings.TrimSpace(ev.ResourceType), ResourceID: strings.TrimSpace(ev.ResourceID), Outcome: outcome,
		RedactedDetails: details,
	}
	if atomic, ok := l.store.(store.AtomicAuditAppender); ok {
		// The store assigns the sequence and previous hash inside its own
		// transaction/mutex, then calls back to finalize the entry hash before
		// committing. Two logger instances or processes cannot fork the chain.
		if err := atomic.AppendAuditAtomic(ctx, entry, func(e *store.AuditEntry) error {
			h, err := hashEntry(e)
			if err != nil {
				return err
			}
			e.EntryHash = h
			return nil
		}); err != nil {
			return nil, fmt.Errorf("append audit entry: %w", err)
		}
		return entry, nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	last, err := l.store.LastAudit(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	entry.Sequence, entry.PrevHash = 1, "GENESIS"
	if last != nil {
		entry.Sequence, entry.PrevHash = last.Sequence+1, last.EntryHash
	}
	h, err := hashEntry(entry)
	if err != nil {
		return nil, err
	}
	entry.EntryHash = h
	if err := l.store.AppendAudit(ctx, entry); err != nil {
		return nil, err
	}
	return entry, nil
}

func (l *Logger) List(ctx context.Context, f store.Filter) ([]*store.AuditEntry, error) {
	if l == nil || l.store == nil {
		return nil, fmt.Errorf("audit logger is not configured")
	}
	f.TenantID = strings.TrimSpace(f.TenantID)
	return l.store.ListAudit(ctxOrBackground(ctx), f)
}

func (l *Logger) VerifyChain(ctx context.Context, tenantID string) (*ChainVerification, error) {
	if l == nil || l.store == nil {
		return nil, fmt.Errorf("audit logger is not configured")
	}
	// "" verifies every tenant's chain (each subsequence independently);
	// a padded tenant is trimmed so it cannot silently verify an empty,
	// vacuously-valid chain for a tenant that does not exist under that
	// spelling.
	tenantID = strings.TrimSpace(tenantID)
	entries, err := l.store.ListAudit(ctxOrBackground(ctx), store.Filter{TenantID: tenantID})
	if err != nil {
		return nil, err
	}
	res := &ChainVerification{TenantID: tenantID, Valid: true}
	if len(entries) == 0 {
		return res, nil
	}
	// Each tenant owns an independent hash chain. Verifying all tenants as one
	// sequence would report a perfectly healthy multi-tenant audit log as
	// tampered. With no tenant filter, verify each tenant's subsequence.
	chains := map[string][]*store.AuditEntry{}
	order := []string{}
	for _, e := range entries {
		if e == nil {
			continue
		}
		res.EntryCount++
		if _, ok := chains[e.TenantID]; !ok {
			order = append(order, e.TenantID)
		}
		chains[e.TenantID] = append(chains[e.TenantID], e)
	}
	for _, tenant := range order {
		prev := "GENESIS"
		for i, e := range chains[tenant] {
			wantSeq := int64(i + 1)
			if e.Sequence != wantSeq {
				res.Valid = false
				res.BrokenAtSequence = e.Sequence
				res.Reason = fmt.Sprintf("expected sequence %d, got %d", wantSeq, e.Sequence)
				return res, nil
			}
			if e.PrevHash != prev {
				res.Valid = false
				res.BrokenAtSequence = e.Sequence
				res.Reason = fmt.Sprintf("prev_hash mismatch at seq %d", e.Sequence)
				return res, nil
			}
			h, herr := hashEntry(e)
			if herr != nil {
				res.Valid = false
				res.BrokenAtSequence = e.Sequence
				res.Reason = fmt.Sprintf("entry at seq %d cannot be hashed: %v", e.Sequence, herr)
				return res, nil
			}
			if h != e.EntryHash {
				res.Valid = false
				res.BrokenAtSequence = e.Sequence
				res.Reason = fmt.Sprintf("entry_hash tamper detected at seq %d", e.Sequence)
				return res, nil
			}
			prev = e.EntryHash
			res.HeadHash = e.EntryHash
		}
	}
	return res, nil
}

func ctxOrBackground(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

// hashEntry marshals the chain-committed fields. Marshal failures are
// reported (never hashed as an empty payload): two different entries must
// never collapse to the same hash because their details did not encode.
func hashEntry(e *store.AuditEntry) (string, error) {
	b, err := json.Marshal(struct {
		Sequence        int64          `json:"sequence"`
		ID              string         `json:"id"`
		TenantID        string         `json:"tenant_id"`
		Timestamp       string         `json:"timestamp"`
		ActorID         string         `json:"actor_id"`
		Action          string         `json:"action"`
		ResourceType    string         `json:"resource_type"`
		ResourceID      string         `json:"resource_id"`
		Outcome         string         `json:"outcome"`
		PrevHash        string         `json:"prev_hash"`
		RedactedDetails map[string]any `json:"redacted_details,omitempty"`
	}{
		Sequence: e.Sequence, ID: e.ID, TenantID: e.TenantID,
		Timestamp: e.Timestamp.UTC().Format(time.RFC3339Nano),
		ActorID:   e.ActorID, Action: e.Action, ResourceType: e.ResourceType,
		ResourceID: e.ResourceID, Outcome: e.Outcome, PrevHash: e.PrevHash,
		RedactedDetails: e.RedactedDetails,
	})
	if err != nil {
		return "", fmt.Errorf("encode audit entry: %w", err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

// randID fails rather than silently emitting a predictable audit ID.
func randID(prefix string) (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("secure random audit ID generation failed: %w", err)
	}
	return prefix + "_" + hex.EncodeToString(b), nil
}
