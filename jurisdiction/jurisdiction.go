// Package jurisdiction keeps country-specific payment rules out of the core
// engine. Core code depends on the Adapter interface; each country supplies
// its own limits and allowed rails. Unknown countries fail closed.
package jurisdiction

import (
	"errors"
	"fmt"
	"strings"
	"sync"
)

// Code is an ISO-3166 alpha-2 country code.
type Code string

const (
	KE Code = "KE"
	NG Code = "NG"
	GH Code = "GH"
)

var (
	// ErrUnknownJurisdiction is returned rather than silently using another country's rules.
	ErrUnknownJurisdiction = errors.New("unknown payment jurisdiction")
	// ErrLimitExceeded indicates a transfer is above the configured country limit.
	ErrLimitExceeded = errors.New("payment exceeds jurisdiction limit")
	// ErrRailNotAllowed indicates the selected rail is not permitted in the country.
	ErrRailNotAllowed = errors.New("payment rail not allowed in jurisdiction")
)

// Limits are expressed in integer minor units (cents). They are defaults for
// local validation only; deployments must override them from their contracts.
type Limits struct {
	MaxSingleMinor int64
	DailyMinor     int64
	AllowedRails   []string
}

// Adapter resolves rules for one country.
type Adapter interface {
	Code() Code
	Limits() Limits
	Validate(amountMinor int64, rail string, dailyUsedMinor int64) error
}

type adapter struct {
	code   Code
	limits Limits
}

func (a adapter) Code() Code     { return a.code }
func (a adapter) Limits() Limits { return a.limits }
func (a adapter) Validate(amountMinor int64, rail string, dailyUsedMinor int64) error {
	if amountMinor <= 0 {
		return fmt.Errorf("%w: amount must be positive", ErrLimitExceeded)
	}
	if amountMinor > a.limits.MaxSingleMinor || dailyUsedMinor+amountMinor > a.limits.DailyMinor {
		return fmt.Errorf("%w: country=%s amount=%d", ErrLimitExceeded, a.code, amountMinor)
	}
	if len(a.limits.AllowedRails) == 0 {
		return nil
	}
	rail = strings.ToUpper(strings.TrimSpace(rail))
	for _, allowed := range a.limits.AllowedRails {
		if strings.EqualFold(allowed, rail) {
			return nil
		}
	}
	return fmt.Errorf("%w: country=%s rail=%s", ErrRailNotAllowed, a.code, rail)
}

// NewAdapter creates an adapter with explicit limits.
func NewAdapter(code Code, limits Limits) (Adapter, error) {
	if code == "" || limits.MaxSingleMinor <= 0 || limits.DailyMinor <= 0 {
		return nil, errors.New("jurisdiction code and positive limits are required")
	}
	if limits.MaxSingleMinor > limits.DailyMinor {
		return nil, errors.New("single-transfer limit cannot exceed daily limit")
	}
	return adapter{code: code, limits: limits}, nil
}

// Registry resolves adapters by country code.
type Registry struct {
	mu       sync.RWMutex
	adapters map[Code]Adapter
}

func NewRegistry() *Registry { return &Registry{adapters: make(map[Code]Adapter)} }

func (r *Registry) Register(a Adapter) error {
	if a == nil || a.Code() == "" {
		return errors.New("adapter and code are required")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.adapters[a.Code()]; exists {
		return fmt.Errorf("jurisdiction %s already registered", a.Code())
	}
	r.adapters[a.Code()] = a
	return nil
}

func (r *Registry) Get(code Code) (Adapter, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	a, ok := r.adapters[Code(strings.ToUpper(string(code)))]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrUnknownJurisdiction, code)
	}
	return a, nil
}

// NewDefaultRegistry registers the three countries this platform serves.
// Limits are conservative examples and should be replaced by contract values.
func NewDefaultRegistry() (*Registry, error) {
	r := NewRegistry()
	entries := map[Code]Limits{
		KE: {MaxSingleMinor: 30_000_000, DailyMinor: 50_000_000, AllowedRails: []string{"MPESA", "AIRTEL", "CARD", "BANK"}},
		NG: {MaxSingleMinor: 50_000_000, DailyMinor: 100_000_000, AllowedRails: []string{"CARD", "BANK"}},
		GH: {MaxSingleMinor: 20_000_000, DailyMinor: 40_000_000, AllowedRails: []string{"CARD", "BANK", "MOMO"}},
	}
	for code, limits := range entries {
		a, err := NewAdapter(code, limits)
		if err != nil {
			return nil, err
		}
		if err := r.Register(a); err != nil {
			return nil, err
		}
	}
	return r, nil
}
