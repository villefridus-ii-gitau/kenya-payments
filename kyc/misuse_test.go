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
