package normalize

import "testing"

func TestMisuseRailTyposAndWhitespace(t *testing.T) {
	for raw, want := range map[string]string{
		"mpsea": "mpesa_stk", "STKPush": "mpesa_stk", "stk_push": "mpesa_stk",
		" mpesa_stk ": "mpesa_stk", "airte": "airtel_money", "mpesac2b": "mpesa_c2b",
		"m-pesa": "mpesa_stk", "safaricom stk": "mpesa_stk",
	} {
		if got := CanonicalRail(raw); got != want {
			t.Errorf("CanonicalRail(%q) = %q, want %q", raw, got, want)
		}
	}
	// Payout flows are not collection rails: they must be rejected rather
	// than silently treated as M-Pesa STK.
	for _, raw := range []string{"mpesa_b2c", "b2c", "mpesa_b2b", "b2b"} {
		if got := CanonicalRail(raw); got != "" {
			t.Errorf("CanonicalRail(%q) = %q, want rejected", raw, got)
		}
	}
	if got := CanonicalRail(" "); got != "" {
		t.Errorf("whitespace rail = %q, want empty token result", got)
	}
}

func TestMisuseStatusAliases(t *testing.T) {
	for raw, want := range map[string]string{
		"settled": "succeeded", "SETTLED": "succeeded", "error": "failed",
		"errored": "failed", " paid ": "succeeded",
	} {
		if got := CanonicalStatus(raw); got != want {
			t.Errorf("CanonicalStatus(%q) = %q, want %q", raw, got, want)
		}
	}
}
