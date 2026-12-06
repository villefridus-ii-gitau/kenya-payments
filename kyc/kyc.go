// Package kyc models KYC levels and provider adapters for Kenyan payment flows.
// Sensitive identity documents never enter this package: providers exchange
// opaque document references and return claim-scoped verification results.
package kyc

import (
	"context"
	"errors"
	"fmt"
	"reflect"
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

// Satisfies reports whether l meets or exceeds required. Unknown level
// values (for example a garbage 99 from a provider payload) never satisfy
// anything: treating them as "stronger than enhanced" would fail open.
func (l Level) Satisfies(required Level) bool {
	_, knownL := levelNames[l]
	_, knownRequired := levelNames[required]
	return knownL && knownRequired && l >= required && l != LevelNone
}

// ParseLevel accepts common spellings from provider payloads and config,
// ignoring case and "-", "_" and space separators ("Tier-1", "tier 1").
func ParseLevel(raw string) (Level, error) {
	token := strings.NewReplacer("-", "", "_", "", " ", "").Replace(strings.ToLower(strings.TrimSpace(raw)))
	switch token {
	case "none", "":
		if token == "none" {
			return LevelNone, nil
		}
		return LevelNone, fmt.Errorf("%w: %q", ErrInvalidLevel, raw)
	case "basic", "tier1", "level1":
		return LevelBasic, nil
	case "standard", "tier2", "level2":
		return LevelStandard, nil
	case "enhanced", "tier3", "level3":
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
// Status comparison is case/whitespace tolerant ("approved" from a provider
// payload counts); a zero `now` with a set expiry fails closed rather than
// approving every expired check.
func (c Check) Valid(now time.Time, min Level) bool {
	if !strings.EqualFold(strings.TrimSpace(string(c.Status)), string(StatusApproved)) ||
		strings.TrimSpace(c.SubjectID) == "" || !c.Level.Satisfies(min) {
		return false
	}
	if c.ExpiresAt.IsZero() {
		return true
	}
	if now.IsZero() {
		return false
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

// providerKey reduces a provider name for lookup: registration and lookup
// both trim and lower-case, so "Acme-ID" and " acme-id " name one provider.
func providerKey(name string) string { return strings.ToLower(strings.TrimSpace(name)) }

func isNilProvider(p Provider) bool {
	if p == nil {
		return true
	}
	rv := reflect.ValueOf(p)
	switch rv.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan:
		return rv.IsNil()
	default:
		return false
	}
}

// Register adds a provider. A duplicate name is rejected rather than silently
// replacing an adapter that may be relied on by live payments.
func (r *Registry) Register(provider Provider) error {
	if r == nil {
		return errors.New("KYC registry is not initialized")
	}
	name := ""
	if !isNilProvider(provider) {
		name = provider.Name() // consulted once: checked name == stored key
	}
	key := providerKey(name)
	if key == "" {
		return errors.New("provider and name are required")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.providers == nil { // zero-value Registry{} instead of NewRegistry()
		r.providers = make(map[string]Provider)
	}
	if _, exists := r.providers[key]; exists {
		return fmt.Errorf("KYC provider %q already registered", name)
	}
	r.providers[key] = provider
	return nil
}

// Get returns a registered provider or ErrUnknownProvider.
func (r *Registry) Get(name string) (Provider, error) {
	if r == nil {
		return nil, fmt.Errorf("%w: registry is not initialized", ErrUnknownProvider)
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	provider, ok := r.providers[providerKey(name)]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrUnknownProvider, name)
	}
	return provider, nil
}

// Verify chooses the strongest valid check for a subject. If no provider is
// configured for a referenced check, verification fails closed.
func (r *Registry) Verify(now time.Time, tenantID, subjectID string, required Level, checks []Check) (bool, string) {
	if r == nil {
		return false, "UNKNOWN_PROVIDER"
	}
	if strings.TrimSpace(subjectID) == "" || strings.TrimSpace(tenantID) == "" || required == LevelNone {
		return false, "MISSING_IDENTITY"
	}
	best := LevelNone
	sawUnknownEligible := false
	for _, check := range checks {
		if check.TenantID != tenantID || check.SubjectID != subjectID {
			continue
		}
		if _, err := r.Get(check.Provider); err != nil {
			// An unknown provider only poisons verification when its
			// check would otherwise have counted. Previously any stale
			// or expired check naming an unregistered provider failed
			// the whole verification beside a valid known-provider one.
			if check.Valid(now, required) {
				sawUnknownEligible = true
			}
			continue
		}
		if check.Valid(now, required) && check.Level > best {
			best = check.Level
		}
	}
	if !best.Satisfies(required) {
		if sawUnknownEligible {
			return false, "UNKNOWN_PROVIDER"
		}
		return false, "KYC_LEVEL_INSUFFICIENT"
	}
	return true, ""
}
