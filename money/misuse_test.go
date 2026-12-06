package money

import (
	"errors"
	"math"
	"strings"
	"testing"
)

func TestMalformedNumbersNeverProduceValidMoney(t *testing.T) {
	for _, v := range []float64{math.NaN(), math.Inf(1), math.Inf(-1), 1e300} {
		if got := FromMajor(v); got == math.MinInt64 {
			t.Fatalf("FromMajor(%v) produced the MinInt64 sentinel", v)
		}
	}
	if got := FromMajor(1.005); got != 101 {
		t.Fatalf("FromMajor(1.005) = %d, want 101", got)
	}
	if got := FromMajor(-1.005); got != -101 {
		t.Fatalf("FromMajor(-1.005) = %d, want -101", got)
	}
	if got := FromMajor(math.NaN()); got != 0 {
		t.Fatalf("FromMajor(NaN) = %d, want 0", got)
	}
	if got := FromMajor(1e300); got != math.MaxInt64 {
		t.Fatalf("FromMajor(1e300) = %d, want saturation", got)
	}
	if got := Format(math.MinInt64, "KES"); !strings.HasPrefix(got, "KES -92233720368547758.08") {
		t.Fatalf("Format(MinInt64) = %q", got)
	}
	if err := ValidateMpesaAmount(FromMajor(math.NaN())); !errors.Is(err, ErrInvalidAmount) {
		t.Fatalf("NaN amount must be rejected, got %v", err)
	}
}

func TestOverflowSafeVATAndSplit(t *testing.T) {
	vat, total := CalculateKenyaVAT(math.MaxInt64, false)
	if vat <= 0 || total != math.MaxInt64 {
		t.Fatalf("VAT overflow: vat=%d total=%d", vat, total)
	}
	vat, total = CalculateKenyaVAT(6_000_000_000_000_000, false)
	if vat != 960_000_000_000_000 || total != 6_960_000_000_000_000 {
		t.Fatalf("large VAT incorrect: vat=%d total=%d", vat, total)
	}
	for _, bps := range []int{1, 2500, 5000, 9999, 10000} {
		fee, ben := SplitAmount(math.MaxInt64, bps)
		if fee < 0 || ben < 0 || fee+ben != math.MaxInt64 {
			t.Fatalf("SplitAmount(MaxInt64, %d) = %d + %d", bps, fee, ben)
		}
	}
	if fee, ben := SplitAmount(100000, -1); fee != 0 || ben != 100000 {
		t.Fatalf("negative bps should be inert, got %d/%d", fee, ben)
	}
}

func TestFormatCurrencyCanonicalization(t *testing.T) {
	if got := Format(100, "  "); got != "KES 1.00" {
		t.Fatalf("whitespace currency = %q, want KES fallback", got)
	}
	if got := Format(100, " kes "); got != "KES 1.00" {
		t.Fatalf("padded lowercase currency = %q", got)
	}
	if got := Format(100, "us\nd"); got != "KES 1.00" {
		t.Fatalf("control-char currency = %q, want KES fallback", got)
	}
	if got := Format(100, "USD"); got != "USD 1.00" {
		t.Fatalf("valid currency = %q", got)
	}
}

func TestMSISDNInternationalFormsAndPlusPlacement(t *testing.T) {
	for raw, want := range map[string]string{
		"+254 (0)712345678": "254712345678",
		"00254712345678":    "254712345678",
		"0712\t345\t678":    "254712345678",
		"2540712345678":     "254712345678",
	} {
		got, err := NormalizeKenyanMSISDN(raw)
		if err != nil || got != want {
			t.Fatalf("NormalizeKenyanMSISDN(%q) = %q, %v want %q", raw, got, err, want)
		}
	}
	for _, raw := range []string{"++254712345678", "254+712345678", "0712345678+", strings.Repeat("7", 5000)} {
		if _, err := NormalizeKenyanMSISDN(raw); !errors.Is(err, ErrInvalidKenyanPhone) {
			t.Fatalf("NormalizeKenyanMSISDN(%q...) must be rejected, got %v", raw[:min(12, len(raw))], err)
		}
	}
}

func TestMSISDNRejectsUnicodeDigitsAndAcceptsCommonSeparators(t *testing.T) {
	if _, err := NormalizeKenyanMSISDN("2547٧١٢٣"); !errors.Is(err, ErrInvalidKenyanPhone) {
		t.Fatalf("unicode digits must be rejected, got %v", err)
	}
	for _, raw := range []string{"0712.345.678", "+254 712-345-678", "(0712) 345 678"} {
		got, err := NormalizeKenyanMSISDN(raw)
		if err != nil || got != "254712345678" {
			t.Fatalf("NormalizeKenyanMSISDN(%q) = %q, %v", raw, got, err)
		}
	}
}
