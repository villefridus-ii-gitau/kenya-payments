// Package kyc models KYC levels and provider adapters for Kenyan payment flows.
// Sensitive identity documents never enter this package: providers exchange
// opaque document references and return claim-scoped verification results.
package kyc

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

var (
	// ErrUnknownProvider is returned instead of silently treating a missing
	// KYC provider as a passed check.
	ErrUnknownProvider = errors.New("unknown KYC provider")
	// ErrInvalidLevel indicates an unrecognized KYC level name.
	ErrInvalidLevel = errors.New("invalid KYC level")
	// ErrInvalidCheck indicates a malformed verification result.
	ErrInvalidCheck = errors.New("invalid KYC check")
)

// Level is an ordered verification strength.
type Level int8

const (
	LevelNone Level = iota
	LevelBasic
	LevelStandard
	LevelEnhanced
)

var levelNames = map[Level]string{
	LevelNone: "none", LevelBasic: "basic", LevelStandard: "standard", LevelEnhanced: "enhanced",
}

func (l Level) String() string {
	if name, ok := levelNames[l]; ok {
		return name
	}
	return "unknown"
}

// Satisfies reports whether l meets or exceeds required.
func (l Level) Satisfies(required Level) bool { return l >= required && l != LevelNone }

// ParseLevel accepts common spellings from provider payloads and config.
func ParseLevel(raw string) (Level, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "basic", "tier1", "tier_1":
		return LevelBasic, nil
	case "standard", "tier2", "tier_2":
		return LevelStandard, nil
	case "enhanced", "tier3", "tier_3":
		return LevelEnhanced, nil
	default:
		return LevelNone, fmt.Errorf("%w: %q", ErrInvalidLevel, raw)
	}
}

// Status is the terminal or in-flight state of a provider check.
type Status string

const (
	StatusPending  Status = "PENDING"
	StatusApproved Status = "APPROVED"
	StatusDeclined Status = "DECLINED"
	StatusExpired  Status = "EXPIRED"
)

// SubmitRequest contains only opaque references, never raw identity data.
type SubmitRequest struct {
	TenantID     string
	SubjectID    string
	DocumentRef  string
	Requested    Level
	CallbackPath string
}

// Check is a claim-scoped verification result.
type Check struct {
	JobID       string
	Provider    string
	TenantID    string
	SubjectID   string
	Level       Level
	Status      Status
	Reference   string
	SubmittedAt time.Time
	ExpiresAt   time.Time
}

// Valid reports whether the check is an unexpired approval at or above min.
func (c Check) Valid(now time.Time, min Level) bool {
	if c.Status != StatusApproved || c.SubjectID == "" || !c.Level.Satisfies(min) {
		return false
	}
	if c.ExpiresAt.IsZero() {
		return true
	}
	return now.Before(c.ExpiresAt)
}

// Provider is implemented by KYC vendor adapters. Submit starts an async job;
// Status retrieves the current result.
type Provider interface {
	Name() string
	Submit(ctx context.Context, req SubmitRequest) (jobID string, err error)
	Status(ctx context.Context, tenantID, jobID string) (*Check, error)
}

// Registry resolves providers by name. Unknown names fail loudly.
type Registry struct {
	mu        sync.RWMutex
	providers map[string]Provider
}

// NewRegistry creates an empty provider registry.
func NewRegistry() *Registry { return &Registry{providers: make(map[string]Provider)} }

// Register adds a provider. A duplicate name is rejected rather than silently
// replacing an adapter that may be relied on by live payments.
func (r *Registry) Register(provider Provider) error {
	if provider == nil || provider.Name() == "" {
		return errors.New("provider and name are required")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.providers[provider.Name()]; exists {
		return fmt.Errorf("KYC provider %q already registered", provider.Name())
	}
	r.providers[provider.Name()] = provider
	return nil
}

// Get returns a registered provider or ErrUnknownProvider.
func (r *Registry) Get(name string) (Provider, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	provider, ok := r.providers[name]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrUnknownProvider, name)
	}
	return provider, nil
}

// Verify chooses the strongest valid check for a subject. If no provider is
// configured for a referenced check, verification fails closed.
func (r *Registry) Verify(now time.Time, tenantID, subjectID string, required Level, checks []Check) (bool, string) {
	if subjectID == "" || tenantID == "" || required == LevelNone {
		return false, "MISSING_IDENTITY"
	}
	best := LevelNone
	for _, check := range checks {
		if check.TenantID != tenantID || check.SubjectID != subjectID {
			continue
		}
		if _, err := r.Get(check.Provider); err != nil {
			return false, "UNKNOWN_PROVIDER"
		}
		if check.Valid(now, required) && check.Level > best {
			best = check.Level
		}
	}
	if !best.Satisfies(required) {
		return false, "KYC_LEVEL_INSUFFICIENT"
	}
	return true, ""
}
