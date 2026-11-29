package gateway

import (
	"context"
	"errors"
	"fmt"
	"net"
	"testing"
)

type timeoutError struct{}

func (timeoutError) Error() string   { return "timeout" }
func (timeoutError) Timeout() bool   { return true }
func (timeoutError) Temporary() bool { return false }

func TestClassifyProviderError(t *testing.T) {
	cases := []struct {
		name      string
		err       error
		kind      FailureKind
		retryable bool
	}{
		{"nil", nil, KindNone, false},
		{"customer cancelled STK", &ProviderError{Provider: "mpesa", StatusCode: 200, Code: "1032"}, KindBusiness, false},
		{"invalid amount", &ProviderError{Provider: "airtel", StatusCode: 400, Code: "400"}, KindBusiness, false},
		{"bad request", &ProviderError{Provider: "paystack", StatusCode: 422}, KindBusiness, false},
		{"provider timeout code", &ProviderError{Provider: "mpesa", StatusCode: 200, Code: "1037"}, KindTransient, true},
		{"throttled", &ProviderError{Provider: "airtel", StatusCode: 429}, KindTransient, true},
		{"gateway timeout", &ProviderError{Provider: "paystack", StatusCode: 408}, KindTransient, true},
		{"internal error", &ProviderError{Provider: "mpesa", StatusCode: 503}, KindTransient, true},
		{"nonzero result code", &ProviderError{Provider: "mpesa", StatusCode: 200, Code: "1"}, KindBusiness, false},
		{"success code", &ProviderError{Provider: "mpesa", StatusCode: 200, Code: "0"}, KindUnknown, false},
		{"unclassified", errors.New("boom"), KindUnknown, false},
		{"context canceled", fmt.Errorf("send: %w", context.Canceled), KindTransient, true},
		{"context deadline", context.DeadlineExceeded, KindTransient, true},
		{"network error", timeoutError{}, KindTransient, true},
		{"dns error", &net.DNSError{IsTimeout: true}, KindTransient, true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ClassifyProviderError(tc.err)
			if got.Kind != tc.kind || got.Retryable != tc.retryable {
				t.Fatalf("ClassifyProviderError(%v) = %+v, want kind=%s retryable=%t",
					tc.err, got, tc.kind, tc.retryable)
			}
		})
	}
}

func TestFailureKindString(t *testing.T) {
	want := map[FailureKind]string{
		KindNone: "none", KindBusiness: "business", KindTransient: "transient", KindUnknown: "unknown",
	}
	for kind, text := range want {
		if kind.String() != text {
			t.Fatalf("kind %d: got %q, want %q", kind, kind.String(), text)
		}
	}
}

func TestClassifyWrappedProviderError(t *testing.T) {
	err := fmt.Errorf("initiating STK: %w", &ProviderError{Provider: "mpesa", StatusCode: 502})
	class := ClassifyProviderError(err)
	if class.Kind != KindTransient || !class.Retryable {
		t.Fatalf("wrapped 5xx must be transient and retryable, got %+v", class)
	}
}

func TestClassifyDoesNotRetryOnSlowButFinalDecline(t *testing.T) {
	// A slow request that still returns a deterministic decline is a business
	// outcome: retrying it would duplicate a final decision.
	err := &ProviderError{Provider: "mpesa", StatusCode: 200, Code: "1032", Message: "cancelled"}
	class := ClassifyProviderError(err)
	if class.Kind != KindBusiness || class.Retryable {
		t.Fatalf("final decline must not be retryable, got %+v", class)
	}
}
