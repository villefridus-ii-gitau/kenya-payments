// Package money provides integer-cent KES money math, CBK / M-Pesa transaction limit
// guards, Kenyan MSISDN normalization, Kenya 16% VAT / medical VAT-exempt calculations,
// and exact basis-point marketplace escrow splits.
package money

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"unicode"
)

const (
	// MinMpesaCents is KES 1.00 (100 cents).
	MinMpesaCents int64 = 100
	// MaxMpesaSingleTxCents is Safaricom/CBK single-transaction ceiling KES 250,000.00.
	MaxMpesaSingleTxCents int64 = 25000000
	// StandardKenyaVATRate is 16% (Kenya Value Added Tax Act).
	StandardKenyaVATBps int64 = 1600
)

var (
	ErrInvalidAmount      = errors.New("amount out of permissible Kenyan payment limits")
	ErrInvalidKenyanPhone = errors.New("invalid Kenyan MSISDN (expected 07xx/01xx/+254xx)")
)

// FromMajor converts KES major units (e.g. 1500.50) to integer cents (150050).
func FromMajor(major float64) int64 {
	return int64(math.Round(major * 100))
}

// ToMajor converts cents to whole KES integer or float representation.
func ToMajor(cents int64) float64 {
	return float64(cents) / 100.0
}

// Format formats cents as "KES 1,500.50" style string ("KES 1500.50").
func Format(cents int64, currency string) string {
	if currency == "" {
		currency = "KES"
	}
	sign := ""
	abs := cents
	if abs < 0 {
		sign = "-"
		abs = -abs
	}
	return fmt.Sprintf("%s %s%d.%02d", strings.ToUpper(currency), sign, abs/100, abs%100)
}

// ValidateMpesaAmount enforces positive integer cents within CBK/Safaricom M-Pesa limits (KES 1 - 250,000).
func ValidateMpesaAmount(cents int64) error {
	if cents < MinMpesaCents || cents > MaxMpesaSingleTxCents {
		return fmt.Errorf("%w: got %s (allowed KES 1.00 to KES 250000.00)", ErrInvalidAmount, Format(cents, "KES"))
	}
	return nil
}

// NormalizeKenyanMSISDN converts 07xx, 01xx, 7xx, 1xx, +254xx into Daraja MSISDN "254XXXXXXXXX".
func NormalizeKenyanMSISDN(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("%w: empty input", ErrInvalidKenyanPhone)
	}
	var digits strings.Builder
	for _, r := range trimmed {
		if unicode.IsDigit(r) {
			digits.WriteRune(r)
		} else if r == '+' || r == ' ' || r == '-' || r == '(' || r == ')' {
			continue
		} else {
			return "", fmt.Errorf("%w: unexpected %q", ErrInvalidKenyanPhone, r)
		}
	}
	d := digits.String()
	var msisdn string
	switch {
	case strings.HasPrefix(d, "254") && len(d) == 12:
		msisdn = d
	case strings.HasPrefix(d, "0") && len(d) == 10:
		msisdn = "254" + d[1:]
	case (strings.HasPrefix(d, "7") || strings.HasPrefix(d, "1")) && len(d) == 9:
		msisdn = "254" + d
	default:
		return "", fmt.Errorf("%w: %q", ErrInvalidKenyanPhone, raw)
	}
	if msisdn[3] != '7' && msisdn[3] != '1' {
		return "", fmt.Errorf("%w: %q", ErrInvalidKenyanPhone, raw)
	}
	return msisdn, nil
}

// CalculateKenyaVAT applies Kenya's 16% standard VAT unless exempt (e.g. qualified healthcare/medical services).
func CalculateKenyaVAT(subtotalCents int64, exempt bool) (vatCents int64, totalCents int64) {
	if exempt || subtotalCents <= 0 {
		return 0, subtotalCents
	}
	vatCents = (subtotalCents*StandardKenyaVATBps + 5000) / 10000
	return vatCents, subtotalCents + vatCents
}

// SplitAmount divides totalCents into platformFeeCents (feeBps/10000) and beneficiaryCents so sums always reconcile to the cent.
func SplitAmount(totalCents int64, feeBps int) (platformFeeCents int64, beneficiaryCents int64) {
	if feeBps <= 0 || totalCents <= 0 {
		return 0, totalCents
	}
	if feeBps >= 10000 {
		return totalCents, 0
	}
	platformFeeCents = (totalCents*int64(feeBps) + 5000) / 10000
	return platformFeeCents, totalCents - platformFeeCents
}
