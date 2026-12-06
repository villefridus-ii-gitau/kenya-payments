package store

import (
	"fmt"
	"strings"

	"github.com/villefridus-ii-gitau/kenya-payments/normalize"
)

// NormalizeProvider maps a provider label (including alternate gateway spellings
// and common misspellings such as "MPESA", "m-pesa" or "mpsea") to a canonical
// family: "mpesa", "airtel", "card" or "bank". It returns an error for labels
// that cannot be recognized, so a typo never produces a misleadingly empty
// reconciliation report.
func NormalizeProvider(raw string) (string, error) {
	f := normalize.ProviderFamily(raw)
	if f == "" {
		return "", fmt.Errorf("unknown provider %q (expected mpesa, airtel, card, or bank)", raw)
	}
	return f, nil
}

// SameProvider reports whether two provider labels name the same provider,
// tolerating casing, separators, gateway suffixes and small typos.
func SameProvider(a, b string) bool { return normalize.SameProvider(a, b) }

// NormalizeRail maps a caller-supplied rail spelling to one of the defined
// PaymentRail values. Empty input yields the M-Pesa STK default. Unknown values
// return an error instead of silently using the M-Pesa rail.
func NormalizeRail(raw string) (PaymentRail, error) {
	if strings.TrimSpace(raw) == "" {
		return RailMpesaSTK, nil
	}
	canonical := normalize.CanonicalRail(string(raw))
	switch PaymentRail(canonical) {
	case RailMpesaSTK, RailMpesaC2B, RailAirtelMoney, RailCard, RailBank:
		return PaymentRail(canonical), nil
	default:
		return "", fmt.Errorf("unknown payment rail %q (expected mpesa_stk, mpesa_c2b, airtel_money, card, or bank_pesalink)", raw)
	}
}

// NormalizeStatus maps provider status words and small typos to a canonical
// PaymentStatus. Empty input means "any status" for filters.
func NormalizeStatus(raw string) (PaymentStatus, error) {
	if strings.TrimSpace(raw) == "" {
		return "", nil
	}
	canonical := normalize.CanonicalStatus(string(raw))
	switch PaymentStatus(canonical) {
	case StatusCreated, StatusPending, StatusSucceeded, StatusFailed, StatusRefunded, StatusReversed:
		return PaymentStatus(canonical), nil
	default:
		return "", fmt.Errorf("unknown payment status %q (expected created, pending, succeeded, failed, refunded, or reversed)", raw)
	}
}

// NormalizeProviderLabel returns the internal provider string used by the
// bundled gateways for a provider family.
func NormalizeProviderLabel(raw string) (string, error) {
	f, err := NormalizeProvider(raw)
	if err != nil {
		return "", err
	}
	switch f {
	case normalize.ProviderMpesa:
		return "mpesa_daraja", nil
	case normalize.ProviderAirtel:
		return "airtel_money_ke", nil
	case normalize.ProviderCard:
		return "card_gateway", nil
	default:
		return "bank_pesalink", nil
	}
}
