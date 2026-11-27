package audit

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"github.com/kenya-payments/kenya-payments/redaction"
	"github.com/kenya-payments/kenya-payments/store"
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
	l.mu.Lock()
	defer l.mu.Unlock()
	last, err := l.store.LastAudit(ctx, ev.TenantID)
	if err != nil {
		return nil, err
	}
	var seq int64 = 1
	prevHash := "GENESIS"
	if last != nil {
		seq = last.Sequence + 1
		prevHash = last.EntryHash
	}
	outcome := ev.Outcome
	if outcome == "" {
		outcome = "ok"
	}
	id, err := randID("aud")
	if err != nil {
		return nil, err
	}
	entry := &store.AuditEntry{
		Sequence: seq, ID: id, TenantID: ev.TenantID,
		Timestamp: time.Now().UTC(), ActorID: ev.ActorID, Action: ev.Action,
		ResourceType: ev.ResourceType, ResourceID: ev.ResourceID, Outcome: outcome,
		PrevHash: prevHash, RedactedDetails: redaction.RedactMap(ev.Details),
	}
	if atomic, ok := l.store.(store.AtomicAuditAppender); ok {
		// The store assigns the sequence and previous hash inside its own
		// transaction/mutex, then calls back to finalize the entry hash before
		// committing. Two logger instances or processes cannot fork the chain.
		if err := atomic.AppendAuditAtomic(ctx, entry, func(e *store.AuditEntry) error {
			e.EntryHash = hashEntry(e)
			return nil
		}); err != nil {
			return nil, fmt.Errorf("append audit entry: %w", err)
		}
		return entry, nil
	}
	entry.EntryHash = hashEntry(entry)
	if err := l.store.AppendAudit(ctx, entry); err != nil {
		return nil, err
	}
	return entry, nil
}

func (l *Logger) List(ctx context.Context, f store.Filter) ([]*store.AuditEntry, error) {
	if l == nil || l.store == nil {
		return nil, fmt.Errorf("audit logger is not configured")
	}
	return l.store.ListAudit(ctx, f)
}

func (l *Logger) VerifyChain(ctx context.Context, tenantID string) (*ChainVerification, error) {
	if l == nil || l.store == nil {
		return nil, fmt.Errorf("audit logger is not configured")
	}
	entries, err := l.store.ListAudit(ctx, store.Filter{TenantID: tenantID})
	if err != nil {
		return nil, err
	}
	res := &ChainVerification{TenantID: tenantID, Valid: true, EntryCount: len(entries)}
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
			if hashEntry(e) != e.EntryHash {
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

func hashEntry(e *store.AuditEntry) string {
	b, _ := json.Marshal(struct {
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
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// randID fails rather than silently emitting a predictable audit ID.
func randID(prefix string) (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("secure random audit ID generation failed: %w", err)
	}
	return prefix + "_" + hex.EncodeToString(b), nil
}
