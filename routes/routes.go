// Package routes defines canonical endpoint paths, category lookup, and smart 404 typo suggestions.
package routes

import (
	"fmt"
	"strings"
	"unicode"

	"github.com/villefridus-ii-gitau/kenya-payments/normalize"
)

const (
	PathHealth             = "/health"
	PathRoutes             = "/v1/routes"
	PathPaymentsSTK        = "/v1/payments/stk-push"
	PathPaymentsCard       = "/v1/payments/card"
	PathPayments           = "/v1/payments"
	PathInvoices           = "/v1/invoices"
	PathPayoutsB2C         = "/v1/payouts/b2c"
	PathPayouts            = "/v1/payouts"
	PathLedgerJournals     = "/v1/ledger/journals"
	PathLedgerBalance      = "/v1/ledger/balance"
	PathLedgerTrialBal     = "/v1/ledger/trial-balance"
	PathReconcile          = "/v1/reconcile"
	PathWebhookMpesaSTK    = "/v1/webhooks/mpesa/stk"
	PathWebhookMpesaC2B    = "/v1/webhooks/mpesa/c2b"
	PathWebhookMpesaB2C    = "/v1/webhooks/mpesa/b2c"
	PathWebhookMpesaB2B    = "/v1/webhooks/mpesa/b2b"
	PathWebhookMpesaRev    = "/v1/webhooks/mpesa/reversal"
	PathWebhookCard        = "/v1/webhooks/card"
	PathWebhookAirtel      = "/v1/webhooks/airtel"
	PathMpesaSTKQuery      = "/v1/mpesa/stk/query"
	PathMpesaC2BRegister   = "/v1/mpesa/c2b/register"
	PathMpesaC2BSimulate   = "/v1/mpesa/c2b/simulate"
	PathMpesaB2B           = "/v1/mpesa/b2b"
	PathMpesaReversal      = "/v1/mpesa/reversal"
	PathProviderOperations = "/v1/provider-operations"
	PathMpesaStatus        = "/v1/mpesa/transaction-status"
	PathMpesaBalance       = "/v1/mpesa/account-balance"
	PathMpesaB2CHakikisha  = "/v1/mpesa/b2c/hakikisha"
	PathMpesaB2BHakikisha  = "/v1/mpesa/b2b/hakikisha"
	PathAirtelSTK          = "/v1/airtel/stk-push"
	PathAirtelPayout       = "/v1/airtel/payout"
	PathAirtelRefund       = "/v1/airtel/refund"
	PathAirtelStatus       = "/v1/airtel/transaction-status"
	PathAirtelBalance      = "/v1/airtel/balance"
	PathAudit              = "/v1/audit"
	PathAuditVerify        = "/v1/audit/verify"
	PathVerifyRun          = "/v1/verify/run"
	PathUI                 = "/ui/"
)

type RouteSpec struct {
	ID          string `json:"id"`
	Category    string `json:"category"`
	Method      string `json:"method"`
	Path        string `json:"path"`
	Description string `json:"description"`
}

var registry = []RouteSpec{
	{ID: "system.health", Category: "system", Method: "GET", Path: PathHealth, Description: "Service health and active DB driver info"},
	{ID: "system.routes", Category: "system", Method: "GET", Path: PathRoutes, Description: "List predefined routes"},
	{ID: "system.verify", Category: "system", Method: "POST", Path: PathVerifyRun, Description: "Execute live DB, Daraja callback, double-entry & reconciliation verification"},
	{ID: "payments.stk", Category: "payments", Method: "POST", Path: PathPaymentsSTK, Description: "Initiate Safaricom M-Pesa STK Push"},
	{ID: "payments.card", Category: "payments", Method: "POST", Path: PathPaymentsCard, Description: "Initiate Card checkout session"},
	{ID: "payments.list", Category: "payments", Method: "GET", Path: PathPayments, Description: "List PaymentIntents"},
	{ID: "invoices.manage", Category: "invoices", Method: "GET/POST", Path: PathInvoices, Description: "Create KRA 16% VAT / medical VAT-exempt invoices or list"},
	{ID: "payouts.b2c", Category: "payouts", Method: "POST", Path: PathPayoutsB2C, Description: "Disburse M-Pesa B2C payout & post double-entry journal"},
	{ID: "payouts.list", Category: "payouts", Method: "GET", Path: PathPayouts, Description: "List payouts"},
	{ID: "ledger.journals", Category: "ledger", Method: "GET", Path: PathLedgerJournals, Description: "List balanced double-entry journals"},
	{ID: "ledger.balance", Category: "ledger", Method: "GET", Path: PathLedgerBalance, Description: "Query ledger account balance"},
	{ID: "ledger.trial_balance", Category: "ledger", Method: "GET", Path: PathLedgerTrialBal, Description: "Verify SUM(debits) == SUM(credits) trial balance"},
	{ID: "reconcile.run", Category: "reconcile", Method: "POST", Path: PathReconcile, Description: "Reconcile M-Pesa / Bank statement lines against vault"},
	{ID: "mpesa.stk_query", Category: "mpesa", Method: "POST", Path: PathMpesaSTKQuery, Description: "Query M-Pesa STK Push state"},
	{ID: "mpesa.c2b_register", Category: "mpesa", Method: "POST", Path: PathMpesaC2BRegister, Description: "Register Daraja C2B confirmation/validation URLs"},
	{ID: "mpesa.c2b_simulate", Category: "mpesa", Method: "POST", Path: PathMpesaC2BSimulate, Description: "Simulate an inbound C2B transaction (sandbox)"},
	{ID: "mpesa.b2b", Category: "mpesa", Method: "POST", Path: PathMpesaB2B, Description: "Send a Daraja B2B transfer"},
	{ID: "mpesa.reversal", Category: "mpesa", Method: "POST", Path: PathMpesaReversal, Description: "Reverse an M-Pesa transaction"},
	{ID: "operations.get", Category: "payments", Method: "GET", Path: PathProviderOperations, Description: "Read a provider operation by ID"},
	{ID: "mpesa.status", Category: "mpesa", Method: "POST", Path: PathMpesaStatus, Description: "Query M-Pesa transaction status"},
	{ID: "mpesa.balance", Category: "mpesa", Method: "POST", Path: PathMpesaBalance, Description: "Query M-Pesa account balance"},
	{ID: "mpesa.b2c_hakikisha", Category: "mpesa", Method: "POST", Path: PathMpesaB2CHakikisha, Description: "Look up the registered name before an M-Pesa B2C payout"},
	{ID: "mpesa.b2b_hakikisha", Category: "mpesa", Method: "POST", Path: PathMpesaB2BHakikisha, Description: "Look up the M-Pesa organization for a till or shortcode"},
	{ID: "airtel.stk", Category: "airtel", Method: "POST", Path: PathAirtelSTK, Description: "Initiate Airtel Money collection (STK/USSD prompt)"},
	{ID: "airtel.payout", Category: "airtel", Method: "POST", Path: PathAirtelPayout, Description: "Disburse an Airtel Money B2C payout"},
	{ID: "airtel.refund", Category: "airtel", Method: "POST", Path: PathAirtelRefund, Description: "Refund/reverse an Airtel Money collection"},
	{ID: "airtel.status", Category: "airtel", Method: "POST", Path: PathAirtelStatus, Description: "Query Airtel Money transaction status"},
	{ID: "airtel.balance", Category: "airtel", Method: "POST", Path: PathAirtelBalance, Description: "Query Airtel Money wallet balance"},
	{ID: "webhooks.mpesa_stk", Category: "webhooks", Method: "POST", Path: PathWebhookMpesaSTK, Description: "Ingest Daraja Body.stkCallback with replay deduplication"},
	{ID: "webhooks.mpesa_c2b", Category: "webhooks", Method: "POST", Path: PathWebhookMpesaC2B, Description: "Ingest Daraja C2B validation/confirmation callback"},
	{ID: "webhooks.mpesa_b2c", Category: "webhooks", Method: "POST", Path: PathWebhookMpesaB2C, Description: "Ingest Daraja B2C/B2B result callback"},
	{ID: "webhooks.mpesa_b2b", Category: "webhooks", Method: "POST", Path: PathWebhookMpesaB2B, Description: "Ingest Daraja B2B result callback"},
	{ID: "webhooks.mpesa_reversal", Category: "webhooks", Method: "POST", Path: PathWebhookMpesaRev, Description: "Ingest Daraja reversal result callback"},
	{ID: "webhooks.airtel", Category: "webhooks", Method: "POST", Path: PathWebhookAirtel, Description: "Ingest HMAC-signed Airtel Money callback"},
	{ID: "webhooks.card", Category: "webhooks", Method: "POST", Path: PathWebhookCard, Description: "Ingest HMAC-signed card gateway webhook"},
	{ID: "audit.list", Category: "audit", Method: "GET", Path: PathAudit, Description: "List PII-redacted financial audit trail"},
	{ID: "audit.verify", Category: "audit", Method: "GET", Path: PathAuditVerify, Description: "Verify SHA-256 financial audit chain"},
}

func AllRoutes() []RouteSpec {
	out := make([]RouteSpec, len(registry))
	copy(out, registry)
	return out
}

func ResolvePredefined(cat string) ([]RouteSpec, error) {
	if strings.TrimSpace(cat) == "" {
		return AllRoutes(), nil
	}
	c := normalize.Category(cat)
	if c == "" {
		msg := fmt.Sprintf("unknown route category %q (available: all, system, payments, invoices, payouts, ledger, reconcile, mpesa, airtel, webhooks, audit)", cat)
		if suggestion := normalize.Closest(cat, []string{"all", "system", "payments", "invoices", "payouts", "ledger", "reconcile", "mpesa", "airtel", "webhooks", "audit"}); suggestion != "" {
			msg += fmt.Sprintf("; did you mean %q?", suggestion)
		}
		return nil, fmt.Errorf("%s", msg)
	}
	if c == "all" {
		return AllRoutes(), nil
	}
	var out []RouteSpec
	for _, r := range registry {
		if r.Category == c {
			out = append(out, r)
		}
	}
	if len(out) == 0 {
		msg := fmt.Sprintf("unknown route category %q (available: all, system, payments, invoices, payouts, ledger, reconcile, mpesa, airtel, webhooks, audit)", cat)
		if suggestion := normalize.Closest(cat, []string{"all", "system", "payments", "invoices", "payouts", "ledger", "reconcile", "mpesa", "airtel", "webhooks", "audit"}); suggestion != "" {
			msg += fmt.Sprintf("; did you mean %q?", suggestion)
		}
		return nil, fmt.Errorf("%s", msg)
	}
	return out, nil
}

func NormalizePrefix(prefix string) string {
	p := strings.TrimSpace(prefix)
	if p == "" || p == "/" {
		return ""
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	for strings.Contains(p, "//") {
		p = strings.ReplaceAll(p, "//", "/")
	}
	return strings.TrimRight(p, "/")
}

// ValidatePrefix rejects mount prefixes that would panic ServeMux registration
// or create a wildcard subtree that StripPrefix could never match.
func ValidatePrefix(prefix string) error {
	p := strings.TrimSpace(prefix)
	if p == "" || p == "/" {
		return nil
	}
	if strings.ContainsAny(p, "{}?#*$\\%") || strings.Contains(p, "://") || strings.Contains(p, "..") ||
		strings.IndexFunc(p, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }) >= 0 {
		return fmt.Errorf("invalid mount prefix %q", prefix)
	}
	return nil
}

func SuggestClosestPath(target string, candidates []string) string {
	bestDist := 999
	best := ""
	t := strings.ToLower(strings.TrimSpace(target))
	// The acceptance threshold below is 3 edits: a target longer than any
	// candidate by more than that can never qualify, and an unbounded
	// target length would make every 404 a quadratic CPU sink.
	maxCandidate := 0
	for _, c := range candidates {
		if len(c) > maxCandidate {
			maxCandidate = len(c)
		}
	}
	if len(t) > maxCandidate+3 {
		return ""
	}
	for _, c := range candidates {
		cl := strings.ToLower(c)
		if firstSegment(t) != firstSegment(cl) {
			continue // never suggest a path from an unrelated namespace
		}
		if abs(len(t)-len(cl)) >= bestDist {
			continue // cannot beat the current best; skip the DP entirely
		}
		d := levenshtein(t, cl)
		if d < bestDist {
			bestDist = d
			best = c
		}
	}
	// A loose threshold suggested /health for random URLs, which is worse than
	// no suggestion at all for a financial API.
	if bestDist <= 3 {
		return best
	}
	return ""
}

func firstSegment(path string) string {
	p := strings.TrimPrefix(strings.TrimSpace(path), "/")
	if i := strings.IndexByte(p, '/'); i >= 0 {
		return p[:i]
	}
	return p
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

func levenshtein(a, b string) int {
	la, lb := len(a), len(b)
	dp := make([]int, lb+1)
	for j := 0; j <= lb; j++ {
		dp[j] = j
	}
	for i := 1; i <= la; i++ {
		prev := dp[0]
		dp[0] = i
		for j := 1; j <= lb; j++ {
			cur := dp[j]
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			m := dp[j] + 1
			if dp[j-1]+1 < m {
				m = dp[j-1] + 1
			}
			if prev+cost < m {
				m = prev + cost
			}
			dp[j] = m
			prev = cur
		}
	}
	return dp[lb]
}
