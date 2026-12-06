// Package jurisdiction keeps country-specific payment rules out of the core
// engine. Core code depends on the Adapter interface; each country supplies
// its own limits and allowed rails. Unknown countries fail closed.
package jurisdiction

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"

	"github.com/villefridus-ii-gitau/kenya-payments/normalize"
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

func (a adapter) Code() Code { return a.code }
func (a adapter) Limits() Limits {
	cp := a.limits
	cp.AllowedRails = append([]string(nil), a.limits.AllowedRails...)
	return cp
}

// canonicalRailToken reduces a rail label ("mpesa", "M-Pesa STK", "mpsea",
// "airtel_money", ...) and an AllowedRails entry ("MPESA", "AIRTEL", ...)
// to the same upper-case family token so spelling variants compare equal.
func canonicalRailToken(rail string) string {
	if f := normalize.ProviderFamily(rail); f != "" {
		return strings.ToUpper(f)
	}
	switch normalize.CanonicalRail(rail) {
	case "mpesa_stk", "mpesa_c2b":
		return "MPESA"
	case "airtel_money":
		return "AIRTEL"
	case "card":
		return "CARD"
	case "bank_pesalink":
		return "BANK"
	}
	return strings.ToUpper(strings.TrimSpace(rail))
}

func (a adapter) Validate(amountMinor int64, rail string, dailyUsedMinor int64) error {
	if amountMinor <= 0 {
		return fmt.Errorf("%w: amount must be positive", ErrLimitExceeded)
	}
	if dailyUsedMinor < 0 {
		return fmt.Errorf("%w: daily used amount cannot be negative", ErrLimitExceeded)
	}
	// Compare against the remaining daily allowance instead of summing:
	// dailyUsedMinor+amountMinor overflows int64 when dailyUsedMinor is
	// near math.MaxInt64, wrapping negative and silently bypassing the
	// daily limit.
	remaining := a.limits.DailyMinor - dailyUsedMinor
	if amountMinor > a.limits.MaxSingleMinor || remaining < 0 || amountMinor > remaining {
		return fmt.Errorf("%w: country=%s amount=%d", ErrLimitExceeded, a.code, amountMinor)
	}
	if len(a.limits.AllowedRails) == 0 {
		return nil
	}
	want := canonicalRailToken(rail)
	if want == "" {
		return fmt.Errorf("%w: country=%s rail=%s", ErrRailNotAllowed, a.code, rail)
	}
	for _, allowed := range a.limits.AllowedRails {
		if canonicalRailToken(allowed) == want {
			return nil
		}
	}
	return fmt.Errorf("%w: country=%s rail=%s", ErrRailNotAllowed, a.code, rail)
}

// canonicalCode trims, upper-cases and folds common country spellings
// (alpha-2, alpha-3 and full names for the served countries) to one code.
func canonicalCode(code Code) Code {
	c := strings.ToUpper(strings.TrimSpace(string(code)))
	switch c {
	case "KENYA", "KEN":
		return KE
	case "NIGERIA", "NGA":
		return NG
	case "GHANA", "GHA":
		return GH
	default:
		return Code(c)
	}
}

func isNilAdapter(a Adapter) bool {
	if a == nil {
		return true
	}
	rv := reflect.ValueOf(a)
	switch rv.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan:
		return rv.IsNil()
	default:
		return false
	}
}

// NewAdapter creates an adapter with explicit limits.
func NewAdapter(code Code, limits Limits) (Adapter, error) {
	code = canonicalCode(code)
	if !validAlpha2(code) || limits.MaxSingleMinor <= 0 || limits.DailyMinor <= 0 {
		return nil, errors.New("jurisdiction code (ISO alpha-2) and positive limits are required")
	}
	if limits.MaxSingleMinor > limits.DailyMinor {
		return nil, errors.New("single-transfer limit cannot exceed daily limit")
	}
	// An empty AllowedRails list used to silently allow every rail,
	// including an empty one. Failing closed here forces the caller to
	// state the policy explicitly.
	if len(limits.AllowedRails) == 0 {
		return nil, errors.New("at least one allowed rail is required")
	}
	rails := make([]string, 0, len(limits.AllowedRails))
	for _, rail := range limits.AllowedRails {
		if canonicalRailToken(rail) == "" {
			return nil, fmt.Errorf("allowed rail %q is empty or invalid", rail)
		}
		rails = append(rails, rail)
	}
	limits.AllowedRails = rails
	return adapter{code: code, limits: limits}, nil
}

func validAlpha2(code Code) bool {
	if len(code) != 2 {
		return false
	}
	for _, r := range string(code) {
		if r < 'A' || r > 'Z' {
			return false
		}
	}
	return true
}

// Registry resolves adapters by country code.
type Registry struct {
	mu       sync.RWMutex
	adapters map[Code]Adapter
}

func NewRegistry() *Registry { return &Registry{adapters: make(map[Code]Adapter)} }

func (r *Registry) Register(a Adapter) error {
	if r == nil {
		return errors.New("jurisdiction registry is not initialized")
	}
	if isNilAdapter(a) {
		return errors.New("adapter and code are required")
	}
	code := canonicalCode(a.Code()) // consulted once: checked == stored
	if code == "" {
		return errors.New("adapter and code are required")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.adapters == nil { // zero-value Registry{} instead of NewRegistry()
		r.adapters = make(map[Code]Adapter)
	}
	if _, exists := r.adapters[code]; exists {
		return fmt.Errorf("jurisdiction %s already registered", code)
	}
	r.adapters[code] = a
	return nil
}

func (r *Registry) Get(code Code) (Adapter, error) {
	if r == nil {
		return nil, fmt.Errorf("%w: registry is not initialized", ErrUnknownJurisdiction)
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	a, ok := r.adapters[canonicalCode(code)]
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
