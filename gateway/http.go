package gateway

import (
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"
)

// maxProviderResponseBytes bounds what a payment provider (or a server posing
// as one) can force us to allocate into memory from a single response.
const maxProviderResponseBytes = 1 << 20 // 1 MiB

// maxErrorBodyBytes bounds provider-supplied text echoed back in error messages.
const maxErrorBodyBytes = 4 << 10 // 4 KiB

// newHTTPClient returns a client with a hard timeout and TLS 1.2 as the minimum
// negotiated version. Provider requests never follow redirects.
func newHTTPClient(timeout time.Duration) *http.Client {
	transport := &http.Transport{
		Proxy:                  http.ProxyFromEnvironment,
		DialContext:            (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		ForceAttemptHTTP2:      true,
		MaxIdleConns:           100,
		MaxIdleConnsPerHost:    10,
		IdleConnTimeout:        90 * time.Second,
		TLSHandshakeTimeout:    5 * time.Second,
		ExpectContinueTimeout:  time.Second,
		MaxResponseHeaderBytes: 64 << 10,
		TLSClientConfig:        &tls.Config{MinVersion: tls.VersionTLS12},
	}
	return &http.Client{
		Timeout:       timeout,
		Transport:     providerTransport{transport},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

type providerTransport struct{ *http.Transport }

func (t providerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req == nil || req.URL == nil || t.Transport == nil {
		return nil, fmt.Errorf("provider transport received no valid request")
	}
	if !validProviderURL(req.URL) {
		if req.Body != nil {
			_ = req.Body.Close()
		}
		return nil, fmt.Errorf("provider requests require HTTPS or a loopback HTTP URL")
	}
	return t.Transport.RoundTrip(req)
}

// closeIdleConnections releases idle keep-alive connections held by a
// provider client so repeated hub create/close cycles do not leak sockets
// until the idle timeout. Nil and foreign transports are left alone.
func closeIdleConnections(client *http.Client) {
	if client == nil {
		return
	}
	switch tr := client.Transport.(type) {
	case providerTransport:
		if tr.Transport != nil {
			tr.Transport.CloseIdleConnections()
		}
	case *http.Transport:
		if tr != nil {
			tr.CloseIdleConnections()
		}
	}
}

// closeBody closes a provider response body that may be nil when a custom
// transport misbehaves; a nil Body must not panic a payment path.
func closeBody(body io.ReadCloser) {
	if body != nil {
		_ = body.Close()
	}
}

// readProviderResponse reads at most maxProviderResponseBytes+1 bytes so an
// oversized provider response is rejected instead of exhausting memory.
func readProviderResponse(body io.Reader) ([]byte, error) {
	if body == nil {
		return nil, fmt.Errorf("provider response has no body")
	}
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
	return sanitizeErrorText(string(raw))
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
