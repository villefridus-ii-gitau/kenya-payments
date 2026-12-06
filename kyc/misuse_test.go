package kyc

import (
	"testing"
	"time"
)

func TestMisuseUnknownLevelsNeverSatisfy(t *testing.T) {
	if Level(99).Satisfies(LevelEnhanced) || Level(99).Satisfies(LevelBasic) {
		t.Fatal("unknown level 99 must not satisfy any requirement")
	}
	if Level(-5).Satisfies(LevelNone) {
		t.Fatal("unknown negative level must not satisfy")
	}
	if LevelEnhanced.Satisfies(Level(99)) {
		t.Fatal("known level must not satisfy an unknown requirement")
	}
	now := time.Now()
	c := Check{SubjectID: "s", Level: Level(99), Status: StatusApproved}
	if c.Valid(now, LevelBasic) {
		t.Fatal("a check claiming level 99 must not be valid")
	}
	if !LevelBasic.Satisfies(LevelNone) || !LevelBasic.Satisfies(LevelBasic) {
		t.Fatal("known level ordering regressed")
	}
}

func TestMisuseValidZeroNowAndStatusCasing(t *testing.T) {
	expired := Check{
		SubjectID: "s", Level: LevelEnhanced, Status: StatusApproved,
		ExpiresAt: time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC),
	}
	if expired.Valid(time.Time{}, LevelBasic) {
		t.Fatal("zero now must not approve an expired check")
	}
	lower := Check{SubjectID: " s ", Level: LevelBasic, Status: " approved "}
	if !lower.Valid(time.Now(), LevelBasic) {
		t.Fatal("provider-cased approved status with padded subject should be valid")
	}
	blank := Check{SubjectID: " ", Level: LevelEnhanced, Status: StatusApproved}
	if blank.Valid(time.Now(), LevelBasic) {
		t.Fatal("whitespace subject must not be valid")
	}
}

func TestMisuseUnknownProviderDoesNotPoisonValidCheck(t *testing.T) {
	r := NewRegistry()
	_ = r.Register(fakeProvider{name: "smile-id"})
	now := time.Now()
	checks := []Check{
		{TenantID: "gck", SubjectID: "s", Provider: "defunct-vendor", Level: LevelBasic, Status: StatusDeclined},
		{TenantID: "gck", SubjectID: "s", Provider: "smile-id", Level: LevelEnhanced, Status: StatusApproved},
	}
	if ok, reason := r.Verify(now, "gck", "s", LevelStandard, checks); !ok {
		t.Fatalf("stale unknown-provider check poisoned a valid verification: %s", reason)
	}
	// But when the only otherwise-valid check is from an unknown provider,
	// the reason stays UNKNOWN_PROVIDER (fail closed, accurate reason).
	onlyUnknown := []Check{
		{TenantID: "gck", SubjectID: "s", Provider: "defunct-vendor", Level: LevelEnhanced, Status: StatusApproved},
	}
	if ok, reason := r.Verify(now, "gck", "s", LevelBasic, onlyUnknown); ok || reason != "UNKNOWN_PROVIDER" {
		t.Fatalf("only-unknown-provider check = %t %s, want UNKNOWN_PROVIDER", ok, reason)
	}
}

func TestMisuseParseLevelSpellings(t *testing.T) {
	for raw, want := range map[string]Level{
		"none": LevelNone, " Tier-1 ": LevelBasic, "tier 1": LevelBasic,
		"TIER2": LevelStandard, "level_3": LevelEnhanced, "ENHANCED": LevelEnhanced,
	} {
		got, err := ParseLevel(raw)
		if err != nil || got != want {
			t.Fatalf("ParseLevel(%q) = %v, %v want %v", raw, got, err, want)
		}
	}
	if _, err := ParseLevel(""); err == nil {
		t.Fatal("empty level must be rejected")
	}
	if _, err := ParseLevel("  "); err == nil {
		t.Fatal("whitespace level must be rejected")
	}
}

func TestMisuseRegistryNormalizationAndZeroValue(t *testing.T) {
	r := NewRegistry()
	if err := r.Register(fakeProvider{name: " Acme-ID "}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Get("acme-id"); err != nil {
		t.Fatalf("case/space-insensitive lookup failed: %v", err)
	}
	if err := r.Register(fakeProvider{name: "ACME-ID"}); err == nil {
		t.Fatal("duplicate provider under different casing must be rejected")
	}
	var zero Registry
	if err := zero.Register(fakeProvider{name: "smile-id"}); err != nil {
		t.Fatalf("zero-value registry should initialize: %v", err)
	}
	if _, err := zero.Get(" SMILE-ID "); err != nil {
		t.Fatalf("zero-value registry lookup failed: %v", err)
	}
	var nilReg *Registry
	if err := nilReg.Register(fakeProvider{name: "x"}); err == nil {
		t.Fatal("nil registry must reject registration")
	}
	if _, err := nilReg.Get("x"); err == nil {
		t.Fatal("nil registry Get must error, not panic")
	}
	if ok, _ := nilReg.Verify(time.Now(), "t", "s", LevelBasic, nil); ok {
		t.Fatal("nil registry Verify must fail closed")
	}
}
