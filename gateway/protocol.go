package gateway

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
)

// ProviderError is a normalized, bounded error returned by M-Pesa, Airtel and
// card providers. Untrusted provider bodies are never echoed verbatim beyond
// maxErrorBodyBytes, and common provider error codes are surfaced separately.
type ProviderError struct {
	Provider   string `json:"provider"`
	Endpoint   string `json:"endpoint"`
	StatusCode int    `json:"status_code"`
	Code       string `json:"code,omitempty"`
	Message    string `json:"message,omitempty"`
}

func (e *ProviderError) Error() string {
	parts := []string{fmt.Sprintf("%s %s HTTP %d", e.Provider, e.Endpoint, e.StatusCode)}
	if e.Code != "" {
		parts = append(parts, "code="+e.Code)
	}
	if e.Message != "" {
		parts = append(parts, "message="+e.Message)
	}
	return strings.Join(parts, ": ")
}

// doJSON performs a bounded, context-aware JSON call shared by every provider.
// It decodes the 2xx response into out (when non-nil) and normalizes failures.
func doJSON(ctx context.Context, client *http.Client, method, endpoint string, payload any, headers map[string]string, out any) error {
	var body io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return fmt.Errorf("encoding provider request: %w", err)
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return err
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := readProviderResponse(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return parseProviderError("provider", endpoint, resp.StatusCode, raw)
	}
	if out == nil || len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("invalid provider JSON response: %w (%s)", err, errorBody(raw))
	}
	return nil
}

func parseProviderError(provider, endpoint string, status int, raw []byte) error {
	var env struct {
		ResponseCode        string      `json:"ResponseCode"`
		ResponseDescription string      `json:"ResponseDescription"`
		ErrorCode           string      `json:"errorCode"`
		ErrorMessage        string      `json:"errorMessage"`
		Message             string      `json:"message"`
		ResultCode          json.Number `json:"resultCode"`
		ResultDesc          string      `json:"resultDesc"`
	}
	pe := &ProviderError{Provider: provider, Endpoint: endpoint, StatusCode: status}
	if err := json.Unmarshal(raw, &env); err == nil {
		switch {
		case env.ErrorCode != "":
			pe.Code, pe.Message = env.ErrorCode, firstNonEmpty(env.ErrorMessage, env.Message)
		case env.ResponseCode != "":
			pe.Code, pe.Message = env.ResponseCode, env.ResponseDescription
		case env.ResultCode.String() != "":
			pe.Code, pe.Message = env.ResultCode.String(), env.ResultDesc
		default:
			pe.Message = firstNonEmpty(env.Message, env.ErrorMessage)
		}
	}
	if pe.Message == "" {
		pe.Message = errorBody(raw)
	}
	return pe
}

func basicAuth(user, password string) string {
	return base64.StdEncoding.EncodeToString([]byte(user + ":" + password))
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// uuid4 generates an RFC 4122 v4 identifier using the OS CSPRNG. Airtel
// requires X-Reference-Id on every money-moving request.
func uuid4() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("secure UUID generation failed: %w", err)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	h := hex.EncodeToString(b)
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32], nil
}

// parseKESAmountToCents converts provider decimal strings ("1500", "1500.50",
// "1,500.50") to exact integer cents without floating point rounding errors.
func parseKESAmountToCents(raw string) (int64, error) {
	s := strings.ReplaceAll(strings.TrimSpace(raw), ",", "")
	if s == "" {
		return 0, fmt.Errorf("empty amount")
	}
	parts := strings.Split(s, ".")
	if len(parts) > 2 {
		return 0, fmt.Errorf("invalid amount %q", raw)
	}
	major, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid amount %q: %w", raw, err)
	}
	if len(parts) == 1 {
		return major * 100, nil
	}
	minor := parts[1]
	if len(minor) > 2 {
		return 0, fmt.Errorf("invalid amount %q: too many decimals", raw)
	}
	for len(minor) < 2 {
		minor += "0"
	}
	cents, err := strconv.ParseInt(minor, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid amount %q: %w", raw, err)
	}
	return major*100 + cents, nil
}

// amountStringFromCents renders integer cents as a provider decimal string.
func amountStringFromCents(cents int64) string {
	sign := ""
	if cents < 0 {
		sign, cents = "-", -cents
	}
	return fmt.Sprintf("%s%d.%02d", sign, cents/100, cents%100)
}

// jsonInt converts a JSON-decoded number/string to int64 without float loss.
func jsonInt(v any) int64 {
	switch x := v.(type) {
	case float64:
		return int64(x)
	case json.Number:
		n, _ := x.Int64()
		return n
	case string:
		n, _ := strconv.ParseInt(strings.TrimSpace(x), 10, 64)
		return n
	case int64:
		return x
	case int:
		return int64(x)
	default:
		return 0
	}
}
