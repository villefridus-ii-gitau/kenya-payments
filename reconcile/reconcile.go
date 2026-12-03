// Package reconcile automates settlement reconciliation between Kenya Payments
// vault transactions and external M-Pesa / PesaLink / Card settlement statements.
package reconcile

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/villefridus-ii-gitau/kenya-payments/audit"
	"github.com/villefridus-ii-gitau/kenya-payments/store"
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
	if s == nil || s.store == nil {
		return nil, fmt.Errorf("reconciliation service is not configured")
	}
	tenantID = strings.TrimSpace(tenantID)
	if tenantID == "" {
		// An empty filter means "all tenants" in the store. Reconciling it
		// would silently mix other tenants' money into this report.
		return nil, fmt.Errorf("tenant_id is required for reconciliation")
	}
	if len(lines) == 0 {
		// An empty statement would mark every vault payment as missing and
		// persist a misleadingly authoritative report.
		return nil, fmt.Errorf("statement must contain at least one line")
	}
	provider = strings.TrimSpace(provider)
	canonicalProvider := ""
	if provider != "" {
		var err error
		canonicalProvider, err = store.NormalizeProvider(provider)
		if err != nil {
			return nil, err
		}
	}

	payments, err := s.store.ListPayments(ctx, store.Filter{TenantID: tenantID, Status: store.StatusSucceeded})
	if err != nil {
		return nil, err
	}
	vaultByRef := map[string][]*store.PaymentIntent{}
	for _, p := range payments {
		if p == nil {
			continue
		}
		if canonicalProvider != "" && p.Provider != "" && !store.SameProvider(canonicalProvider, p.Provider) {
			continue
		}
		ref := p.ExternalRef
		if ref == "" {
			ref = p.ID
		}
		vaultByRef[ref] = append(vaultByRef[ref], p)
	}

	seen := map[string]bool{}
	used := map[string]bool{}
	var items []store.ReconciliationItem
	var matched, mismatch, missingVault, missingStmt int

	for _, ln := range lines {
		ln.ExternalRef = strings.TrimSpace(ln.ExternalRef)
		if ln.ExternalRef == "" {
			return nil, fmt.Errorf("statement line requires external_ref")
		}
		if ln.AmountCents <= 0 {
			return nil, fmt.Errorf("statement line %q has a non-positive amount", ln.ExternalRef)
		}
		if seen[ln.ExternalRef] {
			// Counting the same statement row twice would report a successful
			// match twice and hide a genuine discrepancy.
			mismatch++
			items = append(items, store.ReconciliationItem{
				ExternalRef: ln.ExternalRef, StatementCents: ln.AmountCents, Status: "duplicate_in_statement",
			})
			continue
		}
		seen[ln.ExternalRef] = true
		candidates := vaultByRef[ln.ExternalRef]
		var found *store.PaymentIntent
		for _, p := range candidates {
			if !used[p.ID] {
				found = p
				break
			}
		}
		if found == nil {
			missingVault++
			items = append(items, store.ReconciliationItem{
				ExternalRef: ln.ExternalRef, StatementCents: ln.AmountCents, Status: "missing_in_vault",
			})
			continue
		}
		used[found.ID] = true
		if found.AmountCents != ln.AmountCents {
			mismatch++
			items = append(items, store.ReconciliationItem{
				ExternalRef: ln.ExternalRef, VaultCents: found.AmountCents, StatementCents: ln.AmountCents, Status: "amount_mismatch",
			})
			continue
		}
		statementCurrency := strings.ToUpper(strings.TrimSpace(ln.Currency))
		if statementCurrency == "" {
			statementCurrency = "KES"
		}
		vaultCurrency := strings.ToUpper(strings.TrimSpace(found.Currency))
		if vaultCurrency == "" {
			vaultCurrency = "KES"
		}
		if statementCurrency != vaultCurrency {
			mismatch++
			items = append(items, store.ReconciliationItem{
				ExternalRef: ln.ExternalRef, VaultCents: found.AmountCents, StatementCents: ln.AmountCents,
				Status: "currency_mismatch",
			})
			continue
		}
		matched++
		items = append(items, store.ReconciliationItem{
			ExternalRef: ln.ExternalRef, VaultCents: found.AmountCents, StatementCents: ln.AmountCents, Status: "matched",
		})
	}
	for ref, peers := range vaultByRef {
		for _, p := range peers {
			if !used[p.ID] {
				missingStmt++
				items = append(items, store.ReconciliationItem{
					ExternalRef: ref, VaultCents: p.AmountCents, Status: "missing_in_statement",
				})
			}
		}
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].ExternalRef == items[j].ExternalRef {
			return items[i].Status < items[j].Status
		}
		return items[i].ExternalRef < items[j].ExternalRef
	})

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
