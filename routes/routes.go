// Package routes defines canonical endpoint paths, category lookup, and smart 404 typo suggestions.
package routes

import (
	"fmt"
	"strings"
)

const (
	PathHealth            = "/health"
	PathRoutes            = "/v1/routes"
	PathPaymentsSTK       = "/v1/payments/stk-push"
	PathPaymentsCard      = "/v1/payments/card"
	PathPayments          = "/v1/payments"
	PathInvoices          = "/v1/invoices"
	PathPayoutsB2C        = "/v1/payouts/b2c"
	PathPayouts           = "/v1/payouts"
	PathLedgerJournals    = "/v1/ledger/journals"
	PathLedgerBalance     = "/v1/ledger/balance"
	PathLedgerTrialBal    = "/v1/ledger/trial-balance"
	PathReconcile         = "/v1/reconcile"
	PathWebhookMpesaSTK   = "/v1/webhooks/mpesa/stk"
	PathWebhookCard       = "/v1/webhooks/card"
	PathAudit             = "/v1/audit"
	PathAuditVerify       = "/v1/audit/verify"
	PathVerifyRun         = "/v1/verify/run"
	PathUI                = "/ui/"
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
	{ID: "webhooks.mpesa_stk", Category: "webhooks", Method: "POST", Path: PathWebhookMpesaSTK, Description: "Ingest Daraja Body.stkCallback with replay deduplication"},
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
	c := strings.ToLower(strings.TrimSpace(cat))
	if c == "" || c == "all" {
		return AllRoutes(), nil
	}
	var out []RouteSpec
	for _, r := range registry {
		if r.Category == c {
			out = append(out, r)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("unknown route category %q (available: all, system, payments, invoices, payouts, ledger, reconcile, webhooks, audit)", cat)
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
	return strings.TrimRight(p, "/")
}

func SuggestClosestPath(target string, candidates []string) string {
	bestDist := 999
	best := ""
	t := strings.ToLower(target)
	for _, c := range candidates {
		d := levenshtein(t, strings.ToLower(c))
		if d < bestDist {
			bestDist = d
			best = c
		}
	}
	if bestDist <= 6 {
		return best
	}
	return ""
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
