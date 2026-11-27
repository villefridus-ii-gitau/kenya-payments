package gateway

import (
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"fmt"
	"io"
	"net/http"
	"time"
)

// maxProviderResponseBytes bounds what a payment provider (or a server posing
// as one) can force us to allocate into memory from a single response.
const maxProviderResponseBytes = 1 << 20 // 1 MiB

// maxErrorBodyBytes bounds provider-supplied text echoed back in error messages.
const maxErrorBodyBytes = 4 << 10 // 4 KiB

// newHTTPClient returns a client with a hard timeout and TLS 1.2 as the minimum
// negotiated version. It does not depend on CGO or on any platform-specific
// certificate store configuration.
func newHTTPClient(timeout time.Duration) *http.Client {
	transport := &http.Transport{Proxy: http.ProxyFromEnvironment}
	if base, ok := http.DefaultTransport.(*http.Transport); ok {
		transport = base.Clone()
	}
	// Applications commonly replace http.DefaultTransport with an instrumented
	// RoundTripper; never panic just because it is no longer *http.Transport.
	if transport.TLSClientConfig == nil {
		transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	} else if transport.TLSClientConfig.MinVersion < tls.VersionTLS12 {
		transport.TLSClientConfig = transport.TLSClientConfig.Clone()
		transport.TLSClientConfig.MinVersion = tls.VersionTLS12
	}
	return &http.Client{Timeout: timeout, Transport: transport}
}

// readProviderResponse reads at most maxProviderResponseBytes+1 bytes so an
// oversized provider response is rejected instead of exhausting memory.
func readProviderResponse(body io.Reader) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(body, maxProviderResponseBytes+1))
	if err != nil {
		return nil, fmt.Errorf("reading provider response: %w", err)
	}
	if len(raw) > maxProviderResponseBytes {
		return nil, fmt.Errorf("provider response exceeds %d bytes", maxProviderResponseBytes)
	}
	return raw, nil
}

// errorBody truncates untrusted provider text before it is placed in an error.
func errorBody(raw []byte) string {
	if len(raw) > maxErrorBodyBytes {
		return string(raw[:maxErrorBodyBytes]) + "...[truncated]"
	}
	return string(raw)
}

// VerifySharedSecret compares a webhook shared token in constant time. An
// empty configured secret always rejects, and hashing both inputs avoids
// leaking the secret length through an early length check.
func VerifySharedSecret(secret, provided string) bool {
	if secret == "" {
		return false
	}
	want := sha256.Sum256([]byte(secret))
	got := sha256.Sum256([]byte(provided))
	return subtle.ConstantTimeCompare(want[:], got[:]) == 1
}
