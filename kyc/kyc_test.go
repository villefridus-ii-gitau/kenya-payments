package kyc

import (
	"context"
	"errors"
	"testing"
	"time"
)

type fakeProvider struct {
	name string
}

func (f fakeProvider) Name() string { return f.name }
func (f fakeProvider) Submit(context.Context, SubmitRequest) (string, error) {
	return "job-1", nil
}
func (f fakeProvider) Status(context.Context, string, string) (*Check, error) {
	return &Check{}, nil
}

func TestLevelSatisfiesAndParses(t *testing.T) {
	if LevelBasic.Satisfies(LevelStandard) || !LevelEnhanced.Satisfies(LevelStandard) || LevelNone.Satisfies(LevelBasic) {
		t.Fatal("level ordering is wrong")
	}
	for raw, want := range map[string]Level{
		"basic": LevelBasic, " TIER_2 ": LevelStandard, "Enhanced": LevelEnhanced,
	} {
		got, err := ParseLevel(raw)
		if err != nil || got != want {
			t.Fatalf("%q: got %s err=%v want %s", raw, got, err, want)
		}
	}
	if _, err := ParseLevel("gold"); !errors.Is(err, ErrInvalidLevel) {
		t.Fatalf("expected ErrInvalidLevel, got %v", err)
	}
}

func TestCheckValid(t *testing.T) {
	now := time.Now()
	base := Check{SubjectID: "sub-1", Level: LevelStandard, Status: StatusApproved}
	if !base.Valid(now, LevelStandard) {
		t.Fatal("approved standard check should be valid")
	}
	if base.Valid(now, LevelEnhanced) {
		t.Fatal("standard check must not satisfy enhanced")
	}
	pending := base
	pending.Status = StatusPending
	if pending.Valid(now, LevelBasic) {
		t.Fatal("pending check must not pass")
	}
	expired := base
	expired.ExpiresAt = now.Add(-time.Minute)
	if expired.Valid(now, LevelBasic) {
		t.Fatal("expired check must not pass")
	}
	future := base
	future.ExpiresAt = now.Add(time.Minute)
	if !future.Valid(now, LevelBasic) {
		t.Fatal("unexpired check must pass")
	}
}

func TestRegistryFailsLoud(t *testing.T) {
	registry := NewRegistry()
	if _, err := registry.Get("smile-id"); !errors.Is(err, ErrUnknownProvider) {
		t.Fatalf("expected ErrUnknownProvider, got %v", err)
	}
	if err := registry.Register(fakeProvider{name: "smile-id"}); err != nil {
		t.Fatal(err)
	}
	if err := registry.Register(fakeProvider{name: "smile-id"}); err == nil {
		t.Fatal("duplicate provider accepted")
	}
	if err := registry.Register(nil); err == nil {
		t.Fatal("nil provider accepted")
	}
	provider, err := registry.Get("smile-id")
	if err != nil || provider.Name() != "smile-id" {
		t.Fatalf("provider lookup failed: %v", err)
	}
}

func TestVerifyUsesStrongestValidCheck(t *testing.T) {
	registry := NewRegistry()
	_ = registry.Register(fakeProvider{name: "smile-id"})
	now := time.Now()
	checks := []Check{
		{TenantID: "gck", SubjectID: "sub-1", Provider: "smile-id", Level: LevelBasic, Status: StatusApproved},
		{TenantID: "gck", SubjectID: "sub-1", Provider: "smile-id", Level: LevelEnhanced, Status: StatusApproved},
	}
	if ok, reason := registry.Verify(now, "gck", "sub-1", LevelStandard, checks); !ok || reason != "" {
		t.Fatalf("expected approval, got ok=%t reason=%s", ok, reason)
	}
	if ok, reason := registry.Verify(now, "gck", "sub-1", LevelBasic, []Check{checks[0]}); !ok {
		t.Fatalf("basic check should satisfy basic: %s", reason)
	}
}

func TestVerifyFailsForUnknownProviderAndWrongTenant(t *testing.T) {
	registry := NewRegistry()
	_ = registry.Register(fakeProvider{name: "smile-id"})
	now := time.Now()
	unknown := Check{TenantID: "gck", SubjectID: "sub-1", Provider: "other", Level: LevelEnhanced, Status: StatusApproved}
	if ok, reason := registry.Verify(now, "gck", "sub-1", LevelBasic, []Check{unknown}); ok || reason != "UNKNOWN_PROVIDER" {
		t.Fatalf("unknown provider must fail closed: %t %s", ok, reason)
	}
	wrongTenant := unknown
	wrongTenant.Provider = "smile-id"
	wrongTenant.TenantID = "other"
	if ok, reason := registry.Verify(now, "gck", "sub-1", LevelBasic, []Check{wrongTenant}); ok || reason != "KYC_LEVEL_INSUFFICIENT" {
		t.Fatalf("cross-tenant check must be ignored: %t %s", ok, reason)
	}
}

func TestVerifyRejectsMissingIdentity(t *testing.T) {
	registry := NewRegistry()
	if ok, reason := registry.Verify(time.Now(), "", "sub-1", LevelBasic, nil); ok || reason != "MISSING_IDENTITY" {
		t.Fatalf("expected MISSING_IDENTITY, got %t %s", ok, reason)
	}
}
