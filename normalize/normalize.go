// Package normalize contains the tolerant name matching used at the library's
// trust boundaries (HTTP query strings, reconciliation requests, request
// structs). Provider and rail identifiers are written by different gateways
// ("mpesa", "mpesa_daraja", "airtel_money_ke", "card_gateway", ...) and callers
// routinely send a different spelling, casing or separator. Matching by exact
// string would silently produce an empty, but apparently authoritative,
// reconciliation report or silently route an Airtel payment down the M-Pesa
// rail. Helpers here map common spellings and small typos to stable families.
package normalize

import "strings"

// Token reduces a user-supplied label to lower-case alphanumerics so that
// "M-Pesa STK", "mpesa_stk" and "MPESASTK" compare identically.
func Token(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// Closest returns the candidate closest to raw, or "" when nothing is close
// enough. It is deliberately conservative: a misleading match is worse than
// no match for financial identifiers.
func Closest(raw string, candidates []string) string {
	t := Token(raw)
	// Bound the quadratic DP: labels longer than this are never legitimate
	// provider/rail/status names, and an unbounded token from a hostile
	// query parameter would otherwise cost len(t)*len(candidate) work.
	if t == "" || len(t) > 128 {
		return ""
	}
	best, bestDist := "", 1<<30
	for _, c := range candidates {
		ct := Token(c)
		if len(ct) > 128 {
			continue
		}
		d := levenshtein(t, ct)
		if d < bestDist {
			best, bestDist = c, d
		}
	}
	if best == "" {
		return ""
	}
	// Longer names tolerate two edits ("mpsea" -> "mpesa"), shorter ones only
	// one ("card" -> "care").
	limit := 1
	if len(Token(best)) >= 5 {
		limit = 2
	}
	if bestDist <= limit {
		return best
	}
	return ""
}

func levenshtein(a, b string) int {
	la, lb := len(a), len(b)
	if la == 0 {
		return lb
	}
	if lb == 0 {
		return la
	}
	prev := make([]int, lb+1)
	cur := make([]int, lb+1)
	for j := 0; j <= lb; j++ {
		prev[j] = j
	}
	for i := 1; i <= la; i++ {
		cur[0] = i
		for j := 1; j <= lb; j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min3(cur[j-1]+1, prev[j]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[lb]
}

func min3(a, b, c int) int {
	if b < a {
		a = b
	}
	if c < a {
		a = c
	}
	return a
}

// Provider families are intentionally stable: the gateways themselves use
// several provider strings ("mpesa", "mpesa_daraja", "mpesa_b2c",
// "airtel_money_ke", "card_gateway") for the same provider.
const (
	ProviderMpesa  = "mpesa"
	ProviderAirtel = "airtel"
	ProviderCard   = "card"
	ProviderBank   = "bank"
)

var providerKeys = []string{"mpesa", "airtel", "card", "bank", "pesalink", "safaricom"}

var providerFamily = map[string]string{
	"mpesa":          ProviderMpesa,
	"mpesa daraja":   ProviderMpesa,
	"mpesadaraja":    ProviderMpesa,
	"mpesastk":       ProviderMpesa,
	"mpesab2c":       ProviderMpesa,
	"mpesac2b":       ProviderMpesa,
	"mpesab2b":       ProviderMpesa,
	"safaricom":      ProviderMpesa,
	"safaricommpesa": ProviderMpesa,
	"airtel":         ProviderAirtel,
	"airtelmoney":    ProviderAirtel,
	"airtelmoneyke":  ProviderAirtel,
	"airtelstk":      ProviderAirtel,
	"card":           ProviderCard,
	"cardgateway":    ProviderCard,
	"paystack":       ProviderCard,
	"pesalinkcard":   ProviderCard,
	"bank":           ProviderBank,
	"bankpesalink":   ProviderBank,
	"banktransfer":   ProviderBank,
	"pesalink":       ProviderBank,
}

// ProviderFamily maps provider labels, aliases, spellings and small typos to
// one of ProviderMpesa, ProviderAirtel, ProviderCard or ProviderBank. It
// returns "" when the label is unknown; callers decide whether to fail closed
// or to fall back to an exact match.
// providerSuffixes lists the only remainders allowed after a provider key
// token ("mpesa" + "daraja"). A bare prefix match classified garbage like
// "bankrupt" and "cardinal" as the bank/card families.
var providerSuffixes = map[string][]string{
	"mpesa":     {"daraja", "stk", "c2b", "b2c", "b2b", "kenya", "ke", "express"},
	"safaricom": {"mpesa", "daraja", "stk"},
	"airtel":    {"money", "moneyke", "kenya", "ke", "stk"},
	"card":      {"gateway", "checkout"},
	"bank":      {"pesalink", "transfer"},
	"pesalink":  {"card"},
}

var providerKeyFamily = map[string]string{
	"mpesa": ProviderMpesa, "safaricom": ProviderMpesa,
	"airtel": ProviderAirtel, "card": ProviderCard,
	"bank": ProviderBank, "pesalink": ProviderBank,
}

// keyWithKnownSuffix reports whether t begins with key (or a small-typo
// variant of it, e.g. "mpsea" for "mpesa") followed only by an allowed
// suffix. This resolves "mpsea_daraja" to mpesa while rejecting
// "mpesaxyz" and "bankrupt".
func keyWithKnownSuffix(t, key string, suffixes []string) bool {
	if len(t) < len(key) {
		return false
	}
	prefix := t[:len(key)]
	limit := 1
	if len(key) >= 5 {
		limit = 2
	}
	if levenshtein(prefix, key) > limit {
		return false
	}
	remainder := t[len(key):]
	if remainder == "" {
		return true
	}
	for _, s := range suffixes {
		if remainder == s {
			return true
		}
	}
	return false
}

func ProviderFamily(raw string) string {
	t := Token(raw)
	if t == "" {
		return ""
	}
	if f, ok := providerFamily[t]; ok {
		return f
	}
	for _, key := range providerKeys {
		if keyWithKnownSuffix(t, key, providerSuffixes[key]) {
			return providerKeyFamily[key]
		}
	}
	if c := Closest(t, providerKeys); c != "" {
		return providerFamily[c]
	}
	return ""
}

// SameProvider reports whether two provider labels refer to the same provider.
// Unknown labels still compare case-insensitively so custom providers keep
// working, but a known family never fails to match another spelling of itself.
func SameProvider(a, b string) bool {
	// Two missing providers are not "the same provider": an absent label
	// must never satisfy an equality gate.
	if strings.TrimSpace(a) == "" || strings.TrimSpace(b) == "" {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b)) {
		return true
	}
	fa, fb := ProviderFamily(a), ProviderFamily(b)
	return fa != "" && fa == fb
}

// CanonicalRail maps common rail spellings to the canonical values used by
// store.PaymentRail. An unknown rail yields "" so callers can reject it rather
// than silently treating it as M-Pesa.
func CanonicalRail(raw string) string {
	t := Token(raw)
	if t == "" {
		return ""
	}
	// B2C/B2B are payout flows with their own endpoints and records, not
	// collection rails. Mapping "mpesa_b2c" to mpesa_stk (the old prefix
	// behavior) silently filtered or initiated the wrong product.
	if strings.Contains(t, "b2c") || strings.Contains(t, "b2b") {
		return ""
	}
	switch {
	case keyWithKnownSuffix(t, "airtel", providerSuffixes["airtel"]):
		return "airtel_money"
	case strings.Contains(t, "c2b") && (t == "c2b" || strings.HasPrefix(t, "mpesa") || strings.HasPrefix(t, "safaricom") || strings.HasPrefix(t, "stk")):
		return "mpesa_c2b"
	case keyWithKnownSuffix(t, "mpesa", providerSuffixes["mpesa"]) ||
		keyWithKnownSuffix(t, "safaricom", providerSuffixes["safaricom"]) ||
		keyWithKnownSuffix(t, "stk", []string{"push"}):
		return "mpesa_stk"
	case keyWithKnownSuffix(t, "card", providerSuffixes["card"]):
		return "card"
	case keyWithKnownSuffix(t, "bank", providerSuffixes["bank"]) ||
		keyWithKnownSuffix(t, "pesalink", providerSuffixes["pesalink"]):
		return "bank_pesalink"
	case t == "c2b":
		return "mpesa_c2b"
	}
	// Small typos resolve like provider names do ("mpsea" -> mpesa_stk,
	// "airte" -> airtel_money) instead of being rejected.
	if c := Closest(t, []string{"mpesa", "mpesastk", "mpesac2b", "airtel", "airtelmoney", "card", "bank", "pesalink"}); c != "" {
		return map[string]string{
			"mpesa": "mpesa_stk", "mpesastk": "mpesa_stk", "mpesac2b": "mpesa_c2b",
			"airtel": "airtel_money", "airtelmoney": "airtel_money",
			"card": "card", "bank": "bank_pesalink", "pesalink": "bank_pesalink",
		}[c]
	}
	return ""
}

var statusAliases = map[string]string{
	"created": "created", "initiated": "created", "new": "created",
	"pending": "pending", "processing": "pending", "initiatedpending": "pending",
	"succeeded": "succeeded", "success": "succeeded", "successful": "succeeded",
	"succeess": "succeeded", "succeded": "succeeded", "succes": "succeeded",
	"completed": "succeeded", "complete": "succeeded", "paid": "succeeded",
	"settled": "succeeded",
	"failed":  "failed", "failure": "failed", "error": "failed", "errored": "failed",
	"cancelled": "failed",
	"canceled":  "failed", "declined": "failed",
	"refunded": "refunded", "reversed": "reversed", "reversal": "reversed",
	"void": "reversed", "voided": "reversed",
}

// CanonicalStatus maps provider-specific status words to the internal payment
// status vocabulary. Unknown values yield "".
func CanonicalStatus(raw string) string {
	t := Token(raw)
	if t == "" {
		return ""
	}
	if s, ok := statusAliases[t]; ok {
		return s
	}
	if c := Closest(t, []string{"created", "pending", "succeeded", "failed", "refunded", "reversed"}); c != "" {
		return statusAliases[c]
	}
	return ""
}

// Category maps route-category spellings (including common provider typos such
// as "mpse") to a canonical category, or "" when nothing is close.
func Category(raw string) string {
	t := Token(raw)
	if t == "" {
		return "all"
	}
	categories := []string{"all", "system", "payments", "invoices", "payouts", "ledger", "reconcile", "mpesa", "airtel", "webhooks", "audit"}
	for _, c := range categories {
		if t == c {
			return c
		}
	}
	// Accept the singular of a plural category ("webhook" -> "webhooks").
	for _, c := range categories {
		if strings.HasSuffix(c, "s") && t == strings.TrimSuffix(c, "s") {
			return c
		}
	}
	if len(t) < 4 {
		// Distance-1 fuzzy matches on very short tokens are too loose:
		// "al" must not silently widen to the "all" category.
		return ""
	}
	return Closest(t, categories)
}
