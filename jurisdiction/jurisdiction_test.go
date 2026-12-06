package jurisdiction

import (
	"errors"
	"testing"
)

func TestRegistryFailsClosedForUnknownCountry(t *testing.T) {
	r, err := NewDefaultRegistry()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Get("US"); !errors.Is(err, ErrUnknownJurisdiction) {
		t.Fatalf("expected ErrUnknownJurisdiction, got %v", err)
	}
	if _, err := r.Get("ke"); err != nil {
		t.Fatalf("lowercase codes should normalize: %v", err)
	}
}

func TestValidateEnforcesLimitsAndRails(t *testing.T) {
	r, _ := NewDefaultRegistry()
	ke, err := r.Get(KE)
	if err != nil {
		t.Fatal(err)
	}
	if err := ke.Validate(1_000_000, "mpesa", 0); err != nil {
		t.Fatalf("valid M-Pesa payment rejected: %v", err)
	}
	if err := ke.Validate(31_000_000, "mpesa", 0); !errors.Is(err, ErrLimitExceeded) {
		t.Fatalf("single limit not enforced: %v", err)
	}
	if err := ke.Validate(30_000_000, "mpesa", 30_000_000); !errors.Is(err, ErrLimitExceeded) {
		t.Fatalf("daily limit not enforced: %v", err)
	}
	if err := ke.Validate(100, "carrier_pigeon", 0); !errors.Is(err, ErrRailNotAllowed) {
		t.Fatalf("rail not enforced: %v", err)
	}
	if err := ke.Validate(0, "mpesa", 0); !errors.Is(err, ErrLimitExceeded) {
		t.Fatalf("non-positive amount accepted: %v", err)
	}
}

func TestRegistryRejectsInvalidAdapters(t *testing.T) {
	r := NewRegistry()
	if err := r.Register(nil); err == nil {
		t.Fatal("nil adapter accepted")
	}
	a, err := NewAdapter("KE", Limits{MaxSingleMinor: 1, DailyMinor: 1, AllowedRails: []string{"MPESA"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Register(a); err != nil {
		t.Fatal(err)
	}
	if err := r.Register(a); err == nil {
		t.Fatal("duplicate adapter accepted")
	}
	if _, err := NewAdapter("KE", Limits{MaxSingleMinor: 10, DailyMinor: 5}); err == nil {
		t.Fatal("inverted limits accepted")
	}
	if _, err := NewAdapter("", Limits{MaxSingleMinor: 1, DailyMinor: 1, AllowedRails: []string{"MPESA"}}); err == nil {
		t.Fatal("empty code accepted")
	}
}
