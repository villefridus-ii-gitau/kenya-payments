// Package money provides integer-cent KES money math, CBK / M-Pesa transaction limit
// guards, Kenyan MSISDN normalization, Kenya 16% VAT / medical VAT-exempt calculations,
// and exact basis-point marketplace escrow splits.
package money

import (
	"errors"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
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
	// ErrNonWholeShilling is returned when an amount cannot be represented by
	// the provider's whole-shilling Amount field without silent rounding.
	ErrNonWholeShilling = errors.New("amount must be a whole number of shillings")
	// ErrAmountMismatch means a provider callback reported a different amount
	// than the stored payment; settling it would corrupt the ledger.
	ErrAmountMismatch = errors.New("callback amount does not match the stored payment")
)

// FromMajor converts KES major units (e.g. 1500.50) to integer cents (150050).
// Non-finite input yields 0 and out-of-range input saturates at the int64
// limit: converting a NaN/Inf directly to int64 is implementation-defined and
// used to produce math.MinInt64, a valid-looking negative payment amount.
func FromMajor(major float64) int64 {
	if math.IsNaN(major) || math.IsInf(major, 0) {
		return 0
	}
	// FormatFloat produces the shortest decimal that round-trips the input,
	// avoiding binary artifacts such as 1.005*100 == 100.49999999999999.
	decimal := strconv.FormatFloat(major, 'f', -1, 64)
	rat, ok := new(big.Rat).SetString(decimal)
	if !ok {
		return 0
	}
	rat.Mul(rat, big.NewRat(100, 1))
	quotient, remainder := new(big.Int).QuoRem(rat.Num(), rat.Denom(), new(big.Int))
	if new(big.Int).Lsh(new(big.Int).Abs(remainder), 1).Cmp(rat.Denom()) >= 0 {
		if rat.Sign() < 0 {
			quotient.Sub(quotient, big.NewInt(1)) // half away from zero
		} else {
			quotient.Add(quotient, big.NewInt(1))
		}
	}
	if !quotient.IsInt64() {
		if rat.Sign() < 0 {
			return math.MinInt64
		}
		return math.MaxInt64
	}
	return quotient.Int64()
}

// ToMajor converts cents to whole KES integer or float representation.
func ToMajor(cents int64) float64 {
	return float64(cents) / 100.0
}

// Format formats cents as "KES 1,500.50" style string ("KES 1500.50").
// The currency is trimmed and upper-cased; anything that is not a
// three-letter code (whitespace-only, padded, embedded newlines or other
// control characters, overlong strings) falls back to KES instead of
// being emitted verbatim into logs or headers.
func Format(cents int64, currency string) string {
	currency = strings.ToUpper(strings.TrimSpace(currency))
	if !validCurrencyCode(currency) {
		currency = "KES"
	}
	sign := ""
	abs := uint64(cents)
	if cents < 0 {
		sign = "-"
		// Negating math.MinInt64 overflows; work in the unsigned domain so
		// every int64 (including the smallest one) formats correctly.
		abs = uint64(-(cents + 1)) + 1
	}
	return fmt.Sprintf("%s %s%d.%02d", currency, sign, abs/100, abs%100)
}

func validCurrencyCode(code string) bool {
	if len(code) != 3 {
		return false
	}
	for _, r := range code {
		if r < 'A' || r > 'Z' {
			return false
		}
	}
	return true
}

// ValidateMpesaAmount enforces positive integer cents within CBK/Safaricom M-Pesa limits (KES 1 - 250,000).
func ValidateMpesaAmount(cents int64) error {
	if cents < MinMpesaCents || cents > MaxMpesaSingleTxCents {
		return fmt.Errorf("%w: got %s (allowed KES 1.00 to KES 250000.00)", ErrInvalidAmount, Format(cents, "KES"))
	}
	return nil
}

// NormalizeKenyanMSISDN converts 07xx, 01xx, 7xx, 1xx, +254xx into Daraja MSISDN "254XXXXXXXXX".
// The international forms 00254xx and +254 (0)7xx (with the trunk zero in
// parentheses) are also accepted. A single leading '+' is allowed; '+'
// anywhere else is an error.
func NormalizeKenyanMSISDN(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("%w: empty input", ErrInvalidKenyanPhone)
	}
	if len(trimmed) > 64 {
		// Reject before consuming the whole string, and never echo an
		// unbounded input back in the error.
		return "", fmt.Errorf("%w: %q...", ErrInvalidKenyanPhone, trimmed[:48])
	}
	var digits strings.Builder
	plusSeen := false
	for _, r := range trimmed {
		switch {
		case r >= '0' && r <= '9':
			digits.WriteRune(r)
		case r == '+':
			if plusSeen || digits.Len() > 0 {
				return "", fmt.Errorf("%w: misplaced '+' in %q", ErrInvalidKenyanPhone, raw)
			}
			plusSeen = true
		case r == ' ' || r == '\t' || r == '-' || r == '(' || r == ')' || r == '.':
			continue
		default:
			// Unicode digits (Arabic-Indic, fullwidth, ...) have multi-byte
			// UTF-8 encodings. Accepting them here would make the byte-length
			// checks below pass while producing a non-ASCII MSISDN that no
			// provider will recognize.
			return "", fmt.Errorf("%w: unexpected %q", ErrInvalidKenyanPhone, r)
		}
	}
	d := digits.String()
	var msisdn string
	switch {
	case strings.HasPrefix(d, "254") && len(d) == 12:
		msisdn = d
	case strings.HasPrefix(d, "2540") && len(d) == 13:
		// "+254 (0)712..." trunk-zero form.
		msisdn = "254" + d[4:]
	case strings.HasPrefix(d, "00254") && len(d) == 14:
		msisdn = d[2:]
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
// A non-positive subtotal is returned VAT-free and unchanged (this helper
// has no error return); ValidateMpesaAmount is the gatekeeper that rejects
// such amounts for real payments.
func CalculateKenyaVAT(subtotalCents int64, exempt bool) (vatCents int64, totalCents int64) {
	if exempt || subtotalCents <= 0 {
		return 0, subtotalCents
	}
	// (subtotal*1600+5000)/10000 == 16*subtotal/100 rounded to nearest cent.
	// Splitting the multiplication avoids int64 overflow for large invoices.
	whole, remainder := subtotalCents/100, subtotalCents%100
	vatCents = whole*16 + (remainder*16+50)/100
	if subtotalCents > math.MaxInt64-vatCents {
		return vatCents, math.MaxInt64
	}
	return vatCents, subtotalCents + vatCents
}

// SplitAmount divides totalCents into platformFeeCents (feeBps/10000) and beneficiaryCents so sums always reconcile to the cent.
// Out-of-range inputs are clamped (feeBps <= 0 -> no fee, feeBps >= 10000
// -> all fee, non-positive totals pass through), which keeps the
// fee+beneficiary == total invariant for every input.
func SplitAmount(totalCents int64, feeBps int) (platformFeeCents int64, beneficiaryCents int64) {
	if feeBps <= 0 || totalCents <= 0 {
		return 0, totalCents
	}
	if feeBps >= 10000 {
		return totalCents, 0
	}
	// Compute (total*bps+5000)/10000 without overflowing int64: the quotient
	// part and the remainder part are both bounded.
	bps := int64(feeBps)
	whole, remainder := totalCents/10000, totalCents%10000
	platformFeeCents = whole*bps + (remainder*bps+5000)/10000
	return platformFeeCents, totalCents - platformFeeCents
}
