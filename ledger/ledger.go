// Package ledger implements a strict double-entry general ledger enforcing zero
// unbalanced postings (SUM(debits) == SUM(credits)) and Trial Balance auditing.
package ledger

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/villefridus-ii-gitau/kenya-payments/store"
)

var ErrUnbalancedJournal = errors.New("double-entry violation: total debits must equal total credits and be > 0")

type AccountBalance struct {
	Account      string `json:"account"`
	Currency     string `json:"currency"`
	DebitsCents  int64  `json:"debits_cents"`
	CreditsCents int64  `json:"credits_cents"`
	NetCents     int64  `json:"net_cents"`
	Exists       bool   `json:"exists"`
}

type TrialBalance struct {
	TenantID     string           `json:"tenant_id"`
	Currency     string           `json:"currency"`
	Balanced     bool             `json:"balanced"`
	HasPostings  bool             `json:"has_postings"`
	TotalDebits  int64            `json:"total_debits"`
	TotalCredits int64            `json:"total_credits"`
	Accounts     []AccountBalance `json:"accounts"`
}

type Service struct {
	store store.Store
}

func NewService(st store.Store) *Service { return &Service{store: st} }

// maxJournalLines bounds a single posting. Real journals are a handful of
// lines; the cap stops a caller mistake from turning into an unbounded
// validation/store operation.
const maxJournalLines = 10000

// PostJournal validates debits and credits by currency and saves an immutable journal.
func (s *Service) PostJournal(ctx context.Context, tenantID, refType, refID, memo string, lines []store.LedgerLine) (*store.JournalEntry, error) {
	if s == nil || s.store == nil {
		return nil, fmt.Errorf("ledger service is not configured")
	}
	tenantID = strings.TrimSpace(tenantID)
	if tenantID == "" || len(lines) < 2 {
		return nil, fmt.Errorf("%w: tenant_id and at least 2 lines required", ErrUnbalancedJournal)
	}
	if len(lines) > maxJournalLines {
		return nil, fmt.Errorf("%w: journal has %d lines, maximum is %d", ErrUnbalancedJournal, len(lines), maxJournalLines)
	}
	ctx = ctxOrBackground(ctx)
	// Copy and canonicalize the caller's lines: the stored journal must not
	// change when the caller later mutates its slice, and padded accounts
	// or currencies must not fragment one account into several.
	canonical := make([]store.LedgerLine, len(lines))
	for i, l := range lines {
		l.Account = strings.TrimSpace(l.Account)
		cur, err := normalizeCurrency(l.Currency)
		if err != nil {
			return nil, err
		}
		l.Currency = cur
		canonical[i] = l
	}
	lines = canonical
	var sumD, sumC int64
	netByCurrency := make(map[string]int64)
	for _, l := range lines {
		if l.Account == "" || l.DebitCents < 0 || l.CreditCents < 0 || (l.DebitCents == 0) == (l.CreditCents == 0) {
			return nil, fmt.Errorf("%w: invalid line %+v", ErrUnbalancedJournal, l)
		}
		if l.DebitCents > math.MaxInt64-sumD || l.CreditCents > math.MaxInt64-sumC {
			return nil, fmt.Errorf("%w: journal totals overflow int64 cents", ErrUnbalancedJournal)
		}
		sumD += l.DebitCents
		sumC += l.CreditCents
		netByCurrency[l.Currency] += l.DebitCents - l.CreditCents
	}
	if sumD == 0 || sumD != sumC {
		return nil, fmt.Errorf("%w: debits=%d credits=%d", ErrUnbalancedJournal, sumD, sumC)
	}
	for currency, net := range netByCurrency {
		if net != 0 {
			return nil, fmt.Errorf("%w: %s balance differs by %d cents", ErrUnbalancedJournal, currency, net)
		}
	}
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return nil, fmt.Errorf("secure random journal ID generation failed: %w", err)
	}
	entry := &store.JournalEntry{
		ID:            "jr_" + hex.EncodeToString(b),
		TenantID:      tenantID,
		ReferenceType: strings.TrimSpace(refType),
		ReferenceID:   strings.TrimSpace(refID),
		Lines:         lines,
		TotalDebits:   sumD,
		TotalCredits:  sumC,
		PostedAt:      time.Now().UTC(),
		Memo:          strings.TrimSpace(memo),
	}
	if err := s.store.SaveJournal(ctx, entry); err != nil {
		return nil, err
	}
	return entry, nil
}

// GetAccountBalance computes cumulative debits, credits, and net balance for an account.
func (s *Service) GetAccountBalance(ctx context.Context, tenantID, account, currency string) (*AccountBalance, error) {
	tb, err := s.GetTrialBalance(ctx, tenantID, currency)
	if err != nil {
		return nil, err
	}
	for _, a := range tb.Accounts {
		if strings.EqualFold(a.Account, strings.TrimSpace(account)) {
			cp := a
			cp.Exists = true
			return &cp, nil
		}
	}
	// A fabricated zero balance is indistinguishable from a real account with
	// no activity; callers must know the account has never been posted.
	return nil, store.ErrNotFound
}

// GetTrialBalance sums all ledger postings and confirms TotalDebits == TotalCredits.
func (s *Service) GetTrialBalance(ctx context.Context, tenantID, currency string) (*TrialBalance, error) {
	if s == nil || s.store == nil {
		return nil, fmt.Errorf("ledger service is not configured")
	}
	tenantID = strings.TrimSpace(tenantID)
	if tenantID == "" {
		// An empty filter means "all tenants" in the stores. A trial
		// balance merging every tenant's journals into one set of totals
		// would be a fabricated financial statement.
		return nil, fmt.Errorf("tenant_id is required for trial balance")
	}
	currency, err := normalizeCurrency(currency)
	if err != nil {
		return nil, err
	}
	ctx = ctxOrBackground(ctx)
	entries, err := s.store.ListJournals(ctx, store.Filter{TenantID: tenantID})
	if err != nil {
		return nil, err
	}
	// Aggregate case-insensitively: legacy postings written directly via
	// SaveJournal may carry "Cash" and "cash" for one account, and a
	// case-sensitive map would report two accounts and let
	// GetAccountBalance silently return only one variant's balance.
	agg := map[string]*AccountBalance{}
	var totD, totC int64
	for _, j := range entries {
		if j == nil {
			return nil, fmt.Errorf("store returned a nil journal entry")
		}
		for _, l := range j.Lines {
			if l.DebitCents < 0 || l.CreditCents < 0 || (l.DebitCents > 0 && l.CreditCents > 0) {
				// Journals written directly via SaveJournal bypass
				// PostJournal validation; aggregating them would
				// produce plausible-looking but fabricated totals.
				return nil, fmt.Errorf("store returned an invalid journal line %+v", l)
			}
			lineCurrency, err := normalizeCurrency(l.Currency)
			if err != nil {
				return nil, err
			}
			if lineCurrency != currency {
				continue
			}
			account := strings.TrimSpace(l.Account)
			key := strings.ToLower(account)
			ab, ok := agg[key]
			if !ok {
				ab = &AccountBalance{Account: account, Currency: currency}
				agg[key] = ab
			}
			if l.DebitCents > math.MaxInt64-ab.DebitsCents || l.CreditCents > math.MaxInt64-ab.CreditsCents ||
				l.DebitCents > math.MaxInt64-totD || l.CreditCents > math.MaxInt64-totC {
				return nil, fmt.Errorf("trial balance totals overflow int64 cents for account %s", l.Account)
			}
			ab.DebitsCents += l.DebitCents
			ab.CreditsCents += l.CreditCents
			ab.NetCents = ab.DebitsCents - ab.CreditsCents
			totD += l.DebitCents
			totC += l.CreditCents
		}
	}
	accounts := make([]AccountBalance, 0, len(agg))
	for _, a := range agg {
		accounts = append(accounts, *a)
	}
	sort.Slice(accounts, func(i, j int) bool { return accounts[i].Account < accounts[j].Account })
	for i := range accounts {
		accounts[i].Exists = true
	}
	return &TrialBalance{
		TenantID: tenantID, Currency: strings.ToUpper(currency),
		Balanced: totD == totC, HasPostings: len(accounts) > 0,
		TotalDebits: totD, TotalCredits: totC, Accounts: accounts,
	}, nil
}

// normalizeCurrency upper-cases and validates a currency code. An empty
// value defaults to KES (the library's settlement currency); anything that
// is not a three-letter code ("XXX" is a real code, "K ES" and "KES1" are
// not) is rejected instead of silently forming its own money bucket.
func normalizeCurrency(currency string) (string, error) {
	currency = strings.ToUpper(strings.TrimSpace(currency))
	if currency == "" {
		return "KES", nil
	}
	if len(currency) != 3 {
		return "", fmt.Errorf("invalid currency %q: expected a three-letter code such as KES", currency)
	}
	for _, r := range currency {
		if r < 'A' || r > 'Z' {
			return "", fmt.Errorf("invalid currency %q: expected a three-letter code such as KES", currency)
		}
	}
	return currency, nil
}

// ctxOrBackground keeps a nil context (a common caller mistake) from
// panicking inside database/sql, which rejects nil contexts.
func ctxOrBackground(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}
