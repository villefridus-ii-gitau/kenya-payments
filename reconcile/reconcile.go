// Package reconcile automates settlement reconciliation between Kenya Payments
// vault transactions and external M-Pesa / PesaLink / Card settlement statements.
package reconcile

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"time"

	"github.com/kenya-payments/kenya-payments/audit"
	"github.com/kenya-payments/kenya-payments/store"
)

type StatementLine struct {
	ExternalRef string `json:"external_ref"`
	Phone       string `json:"phone,omitempty"`
	AmountCents int64  `json:"amount_cents"`
	Currency    string `json:"currency,omitempty"`
}

type Service struct {
	store store.Store
	audit *audit.Logger
}

func NewService(st store.Store, aud *audit.Logger) *Service {
	return &Service{store: st, audit: aud}
}

func (s *Service) Reconcile(ctx context.Context, tenantID, provider string, lines []StatementLine) (*store.ReconciliationReport, error) {
	payments, err := s.store.ListPayments(ctx, store.Filter{TenantID: tenantID, Status: store.StatusSucceeded})
	if err != nil {
		return nil, err
	}
	vaultByRef := map[string]*store.PaymentIntent{}
	for _, p := range payments {
		if provider != "" && p.Provider != "" && p.Provider != provider {
			continue
		}
		ref := p.ExternalRef
		if ref == "" {
			ref = p.ID
		}
		vaultByRef[ref] = p
	}

	seen := map[string]bool{}
	var items []store.ReconciliationItem
	var matched, mismatch, missingVault, missingStmt int

	for _, ln := range lines {
		seen[ln.ExternalRef] = true
		p, ok := vaultByRef[ln.ExternalRef]
		if !ok {
			missingVault++
			items = append(items, store.ReconciliationItem{
				ExternalRef: ln.ExternalRef, StatementCents: ln.AmountCents, Status: "missing_in_vault",
			})
			continue
		}
		if p.AmountCents != ln.AmountCents {
			mismatch++
			items = append(items, store.ReconciliationItem{
				ExternalRef: ln.ExternalRef, VaultCents: p.AmountCents, StatementCents: ln.AmountCents, Status: "amount_mismatch",
			})
			continue
		}
		matched++
		items = append(items, store.ReconciliationItem{
			ExternalRef: ln.ExternalRef, VaultCents: p.AmountCents, StatementCents: ln.AmountCents, Status: "matched",
		})
	}
	for ref, p := range vaultByRef {
		if !seen[ref] {
			missingStmt++
			items = append(items, store.ReconciliationItem{
				ExternalRef: ref, VaultCents: p.AmountCents, Status: "missing_in_statement",
			})
		}
	}

	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return nil, fmt.Errorf("secure random reconciliation ID generation failed: %w", err)
	}
	rep := &store.ReconciliationReport{
		ID: "rec_" + hex.EncodeToString(b), TenantID: tenantID, Provider: provider,
		MatchedCount: matched, MismatchCount: mismatch,
		MissingInVault: missingVault, MissingInStatement: missingStmt,
		Items: items, GeneratedAt: time.Now().UTC(),
	}
	if err := s.store.SaveReconciliation(ctx, rep); err != nil {
		return nil, err
	}
	if s.audit != nil {
		_, _ = s.audit.Record(ctx, audit.Event{
			TenantID: tenantID, ActorID: "reconciler", Action: "reconciliation.completed",
			ResourceType: "reconciliation", ResourceID: rep.ID,
			Details: map[string]any{"matched": matched, "mismatch": mismatch, "missing_vault": missingVault, "missing_statement": missingStmt},
		})
	}
	return rep, nil
}
