package jurisdiction

import (
	"errors"
	"math"
	"testing"
)

func TestMisuseDailyLimitCannotOverflow(t *testing.T) {
	r, _ := NewDefaultRegistry()
	ke, _ := r.Get(KE)
	// dailyUsed near MaxInt64 used to wrap dailyUsed+amount negative and
	// silently bypass the daily limit.
	if err := ke.Validate(100, "MPESA", math.MaxInt64); !errors.Is(err, ErrLimitExceeded) {
		t.Fatalf("overflowing daily usage must fail closed, got %v", err)
	}
	if err := ke.Validate(100, "MPESA", -1); !errors.Is(err, ErrLimitExceeded) {
		t.Fatalf("negative daily usage must be rejected, got %v", err)
	}
	if err := ke.Validate(100, "MPESA", 49_999_901); !errors.Is(err, ErrLimitExceeded) {
		t.Fatalf("amount over remaining daily allowance must be rejected, got %v", err)
	}
	if err := ke.Validate(100, "MPESA", 49_999_900); err != nil {
		t.Fatalf("amount within remaining allowance rejected: %v", err)
	}
}

func TestMisuseCountrySpellingsResolve(t *testing.T) {
	r, _ := NewDefaultRegistry()
	for _, code := range []Code{"KE", "ke", " ke ", "KEN", "Kenya", "kenya"} {
		if _, err := r.Get(code); err != nil {
			t.Fatalf("Get(%q) should resolve to KE: %v", code, err)
		}
	}
	for _, code := range []Code{"NGA", "Nigeria", "GHA", "Ghana"} {
		if _, err := r.Get(code); err != nil {
			t.Fatalf("Get(%q) should resolve: %v", code, err)
		}
	}
	if _, err := NewAdapter("  ", Limits{MaxSingleMinor: 1, DailyMinor: 1, AllowedRails: []string{"MPESA"}}); err == nil {
		t.Fatal("whitespace-only country code must be rejected")
	}
	a, err := NewAdapter(" kenya ", Limits{MaxSingleMinor: 1, DailyMinor: 1, AllowedRails: []string{"MPESA"}})
	if err != nil || a.Code() != KE {
		t.Fatalf("NewAdapter should canonicalize code, got %v %v", a.Code(), err)
	}
}

func TestMisuseRailSpellingsMatchAllowedRails(t *testing.T) {
	r, _ := NewDefaultRegistry()
	ke, _ := r.Get(KE)
	for _, rail := range []string{"mpesa", "M-Pesa", "m-pesa", "MPESA_STK", "mpesa_stk", "mpsea", "safaricom", "airtel_money", "Airtel Money", "card_gateway", "bank_pesalink", "pesalink"} {
		if err := ke.Validate(100, rail, 0); err != nil {
			t.Fatalf("Validate rail %q should be allowed in KE: %v", rail, err)
		}
	}
	ng, _ := r.Get(NG)
	if err := ng.Validate(100, "mpesa", 0); !errors.Is(err, ErrRailNotAllowed) {
		t.Fatalf("MPESA must not be allowed in NG, got %v", err)
	}
}

func TestMisuseAdapterRequiresExplicitRailsAndAlpha2Code(t *testing.T) {
	if _, err := NewAdapter("KE", Limits{MaxSingleMinor: 1, DailyMinor: 1}); err == nil {
		t.Fatal("adapter with no allowed rails must be rejected (previously allowed every rail)")
	}
	if _, err := NewAdapter("KE", Limits{MaxSingleMinor: 1, DailyMinor: 1, AllowedRails: []string{" "}}); err == nil {
		t.Fatal("blank allowed rail must be rejected")
	}
	for _, code := range []Code{"K1", "TOOLONG", "K"} {
		if _, err := NewAdapter(code, Limits{MaxSingleMinor: 1, DailyMinor: 1, AllowedRails: []string{"MPESA"}}); err == nil {
			t.Fatalf("code %q must be rejected as non-alpha-2", code)
		}
	}
	a, _ := NewAdapter("KE", Limits{MaxSingleMinor: 10, DailyMinor: 10, AllowedRails: []string{"MPESA"}})
	if err := a.Validate(1, "", 0); !errors.Is(err, ErrRailNotAllowed) {
		t.Fatalf("empty rail must not validate, got %v", err)
	}
	if err := a.Validate(1, "  ", 0); !errors.Is(err, ErrRailNotAllowed) {
		t.Fatalf("whitespace rail must not validate, got %v", err)
	}
}

func TestMisuseZeroValueAndNilRegistriesDoNotPanic(t *testing.T) {
	a, _ := NewAdapter(KE, Limits{MaxSingleMinor: 1, DailyMinor: 1, AllowedRails: []string{"MPESA"}})
	var zero Registry
	if err := zero.Register(a); err != nil {
		t.Fatalf("zero-value registry should accept registration: %v", err)
	}
	if _, err := zero.Get("ke"); err != nil {
		t.Fatalf("zero-value registry lookup failed: %v", err)
	}
	var nilReg *Registry
	if err := nilReg.Register(a); err == nil {
		t.Fatal("nil registry must reject registration")
	}
	if _, err := nilReg.Get(KE); !errors.Is(err, ErrUnknownJurisdiction) {
		t.Fatalf("nil registry Get = %v", err)
	}
	// Mutating the caller's AllowedRails after construction must not
	// change the adapter's rules.
	rails := []string{"MPESA"}
	custom, _ := NewAdapter("KE", Limits{MaxSingleMinor: 10, DailyMinor: 10, AllowedRails: rails})
	rails[0] = "CARD"
	if err := custom.Validate(1, "MPESA", 0); err != nil {
		t.Fatalf("adapter rules changed when caller mutated its slice: %v", err)
	}
	lim := custom.Limits()
	lim.AllowedRails[0] = "CARD"
	if err := custom.Validate(1, "MPESA", 0); err != nil {
		t.Fatalf("adapter rules changed via Limits() copy: %v", err)
	}
}
