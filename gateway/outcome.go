// Package gateway — provider failure classification.
//
// A circuit breaker must not open because customers decline an STK prompt or
// submit an invalid amount: those are business outcomes, not provider outages.
// ClassifyProviderError separates deterministic declines from transient
// infrastructure failures so callers can retry/degrade only on the latter.
package gateway

import (
	"context"
	"errors"
	"net"
	"net/url"
	"strconv"
)

// FailureKind describes the cause of a provider error.
type FailureKind uint8

const (
	// KindNone means no error was supplied.
	KindNone FailureKind = iota
	// KindBusiness is a deterministic, final decision (declined, invalid input,
	// insufficient funds). Retrying the same request cannot change the outcome.
	KindBusiness
	// KindTransient is an infrastructure failure (timeout, 5xx, throttling) for
	// for which retry eligibility depends on whether the provider deduplicates.
	KindTransient
	// KindUnknown is deliberately fail-closed: callers should not retry.
	KindUnknown
)

func (k FailureKind) String() string {
	switch k {
	case KindNone:
		return "none"
	case KindBusiness:
		return "business"
	case KindTransient:
		return "transient"
	default:
		return "unknown"
	}
}

// FailureClass pairs a kind with whether retrying is safe. Business and
// unknown failures are never retried; transient failures are retryable when
// the provider guarantees deduplication for the supplied key. A local
// reservation alone does not make an ambiguous external dispatch repeatable.
type FailureClass struct {
	Kind       FailureKind
	Retryable  bool
	ReasonCode string
}

// ClassifyProviderError classifies an error returned by a payment adapter.
func ClassifyProviderError(err error) FailureClass {
	if err == nil {
		return FailureClass{Kind: KindNone}
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return FailureClass{Kind: KindTransient, Retryable: true, ReasonCode: "context"}
	}

	var netErr net.Error
	if errors.As(err, &netErr) && (netErr.Timeout() || netErr.Temporary()) {
		return FailureClass{Kind: KindTransient, Retryable: true, ReasonCode: "network"}
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) && urlErr.Timeout() {
		return FailureClass{Kind: KindTransient, Retryable: true, ReasonCode: "url-timeout"}
	}

	var pe *ProviderError
	if errors.As(err, &pe) {
		return classifyProviderStatus(pe)
	}
	return FailureClass{Kind: KindUnknown, ReasonCode: "unclassified"}
}

func classifyProviderStatus(pe *ProviderError) FailureClass {
	code := pe.Code
	switch code {
	// Daraja: customer declined/cancelled or invalid request are final.
	case "1032", "1038", "2001", "400":
		return FailureClass{Kind: KindBusiness, ReasonCode: code}
	// Daraja/Airtel request timeout and rate limiting are retryable.
	case "1037", "429":
		return FailureClass{Kind: KindTransient, Retryable: true, ReasonCode: code}
	}

	switch {
	case pe.StatusCode == 408 || pe.StatusCode == 429 || pe.StatusCode >= 500:
		return FailureClass{Kind: KindTransient, Retryable: true, ReasonCode: strconv.Itoa(pe.StatusCode)}
	case pe.StatusCode >= 400 && pe.StatusCode < 500:
		return FailureClass{Kind: KindBusiness, ReasonCode: strconv.Itoa(pe.StatusCode)}
	case numericCode(code):
		// A non-zero provider result code on a 2xx response is a final decline.
		return FailureClass{Kind: KindBusiness, ReasonCode: code}
	default:
		return FailureClass{Kind: KindUnknown, ReasonCode: "provider-error"}
	}
}

func numericCode(code string) bool {
	if code == "" || code == "0" || code == "00" {
		return false
	}
	for _, r := range code {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
