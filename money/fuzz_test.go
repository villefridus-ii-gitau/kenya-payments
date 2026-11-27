package money

import (
	"math"
	"testing"
)

func FuzzMoneyHelpers(f *testing.F) {
	for _, v := range []float64{0, 1.005, -1.005, 1500.50, 1e30, math.NaN(), math.Inf(1)} {
		f.Add(v)
	}
	f.Fuzz(func(t *testing.T, major float64) {
		cents := FromMajor(major)
		if cents == math.MinInt64 && !math.IsInf(major, -1) {
			// A non-finite/out-of-range input must saturate, never produce the
			// old MinInt64 sentinel for a finite value.
			t.Fatalf("FromMajor(%v) = MinInt64", major)
		}
		_ = Format(cents, "KES")
		_ = ToMajor(cents)
		_ = ValidateMpesaAmount(cents)

		if cents > 0 {
			vat, total := CalculateKenyaVAT(cents, false)
			if vat < 0 || total < 0 {
				t.Fatalf("negative VAT/total for %d: %d/%d", cents, vat, total)
			}
		}
		fee, ben := SplitAmount(cents, 5000)
		if fee+ben != cents {
			t.Fatalf("split invariant broken for %d: %d+%d", cents, fee, ben)
		}
	})
}
