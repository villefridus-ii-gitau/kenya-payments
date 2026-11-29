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
	"math"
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
	if client == nil {
		client = http.DefaultClient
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
	trimmed := bytes.TrimSpace(raw)
	if out == nil || len(trimmed) == 0 {
		return nil
	}
	if bytes.Equal(trimmed, []byte("null")) {
		return fmt.Errorf("invalid provider JSON response: null")
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("invalid provider JSON response: %w (%s)", err, errorBody(raw))
	}
	return nil
}

func parseProviderError(provider, endpoint string, status int, raw []byte) error {
	// Provider fields arrive with inconsistent JSON types: Daraja uses strings,
	// Airtel often uses numbers. Decoding into strings used to drop the error
	// code entirely whenever a provider sent a numeric code.
	var env struct {
		ResponseCode        any `json:"ResponseCode"`
		ResponseDescription any `json:"ResponseDescription"`
		ErrorCode           any `json:"errorCode"`
		ErrorMessage        any `json:"errorMessage"`
		Message             any `json:"message"`
		ResultCode          any `json:"resultCode"`
		ResultDesc          any `json:"resultDesc"`
	}
	pe := &ProviderError{Provider: provider, Endpoint: endpoint, StatusCode: status}
	if err := json.Unmarshal(raw, &env); err == nil {
		responseCode, responseDesc := scalarString(env.ResponseCode), scalarString(env.ResponseDescription)
		errorCode, errorMessage := scalarString(env.ErrorCode), scalarString(env.ErrorMessage)
		message, resultCode, resultDesc := scalarString(env.Message), scalarString(env.ResultCode), scalarString(env.ResultDesc)
		switch {
		case errorCode != "":
			pe.Code, pe.Message = errorCode, firstNonEmpty(errorMessage, message)
		case responseCode != "":
			pe.Code, pe.Message = responseCode, responseDesc
		case resultCode != "":
			pe.Code, pe.Message = resultCode, resultDesc
		default:
			pe.Message = firstNonEmpty(message, errorMessage)
		}
		pe.Code, pe.Message = sanitizeErrorText(pe.Code), sanitizeErrorText(pe.Message)
	}
	if pe.Message == "" {
		pe.Message = errorBody(raw)
	}
	return pe
}

func basicAuth(user, password string) string {
	return base64.StdEncoding.EncodeToString([]byte(user + ":" + password))
}

// scalarString coerces provider JSON scalars to text without losing numeric
// codes (1, 1.0, json.Number("1") all become "1").
func scalarString(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return strings.TrimSpace(x)
	case json.Number:
		return x.String()
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(x)
	default:
		b, err := json.Marshal(x)
		if err != nil {
			return ""
		}
		return string(b)
	}
}

// sanitizeErrorText keeps untrusted provider text on one line so error logs
// cannot be forged with embedded control characters.
func sanitizeErrorText(s string) string {
	if len(s) > maxErrorBodyBytes {
		s = s[:maxErrorBodyBytes] + "...[truncated]"
	}
	return strings.Map(func(r rune) rune {
		switch r {
		case '\n', '\r', '\t', '\x00':
			return ' '
		default:
			return r
		}
	}, s)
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
// "1,500.50", "-0.50") to exact integer cents without floating point rounding.
// It rejects malformed and overflowing values instead of wrapping to nonsense.
func parseKESAmountToCents(raw string) (int64, error) {
	s := strings.ReplaceAll(strings.TrimSpace(raw), ",", "")
	if s == "" {
		return 0, fmt.Errorf("empty amount")
	}
	negative := false
	switch s[0] {
	case '-':
		negative, s = true, s[1:]
	case '+':
		s = s[1:]
	}
	if s == "" {
		return 0, fmt.Errorf("invalid amount %q", raw)
	}
	parts := strings.Split(s, ".")
	if len(parts) > 2 {
		return 0, fmt.Errorf("invalid amount %q", raw)
	}
	major, err := strconv.ParseUint(parts[0], 10, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid amount %q: %w", raw, err)
	}
	limit := uint64(math.MaxInt64)
	if negative {
		limit++
	}
	if major > limit/100 {
		return 0, fmt.Errorf("invalid amount %q: out of range", raw)
	}
	minor := ""
	if len(parts) == 2 {
		minor = parts[1]
	}
	if len(minor) > 2 {
		return 0, fmt.Errorf("invalid amount %q: too many decimals", raw)
	}
	for _, r := range minor {
		if r < '0' || r > '9' {
			return 0, fmt.Errorf("invalid amount %q", raw)
		}
	}
	for len(minor) < 2 {
		minor += "0"
	}
	cents, err := strconv.ParseUint(minor, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid amount %q: %w", raw, err)
	}
	total := major*100 + cents
	if total > limit {
		return 0, fmt.Errorf("invalid amount %q: out of range", raw)
	}
	if negative {
		if total == uint64(math.MaxInt64)+1 {
			return math.MinInt64, nil
		}
		return -int64(total), nil
	}
	return int64(total), nil
}

// parseProviderAmount is the strict variant used for money-moving callbacks:
// zero or negative amounts are never a successful settlement.
func parseProviderAmount(raw string) (int64, error) {
	cents, err := parseKESAmountToCents(raw)
	if err != nil {
		return 0, err
	}
	if cents <= 0 {
		return 0, fmt.Errorf("amount must be positive (got %s)", raw)
	}
	return cents, nil
}

// amountStringFromCents renders integer cents as a provider decimal string.
func amountStringFromCents(cents int64) string {
	sign := ""
	abs := uint64(cents)
	if cents < 0 {
		sign = "-"
		abs = uint64(-(cents + 1)) + 1
	}
	return fmt.Sprintf("%s%d.%02d", sign, abs/100, abs%100)
}

// jsonIntStrict converts a JSON-decoded number/string to int64. Unlike the old
// best-effort helper, a malformed or non-integral value is an error: treating
// it as 0 would make ResultCallback.Succeeded() report a failed provider call
// as a success.
func jsonIntStrict(v any) (int64, error) {
	switch x := v.(type) {
	case nil:
		return 0, nil
	case float64:
		if math.IsNaN(x) || x != math.Trunc(x) || x < -0x1p63 || x >= 0x1p63 {
			return 0, fmt.Errorf("invalid integer %v", x)
		}
		return int64(x), nil
	case json.Number:
		n, err := x.Int64()
		if err != nil {
			return 0, fmt.Errorf("invalid integer %q: %w", x.String(), err)
		}
		return n, nil
	case string:
		n, err := strconv.ParseInt(strings.TrimSpace(x), 10, 64)
		if err != nil {
			return 0, fmt.Errorf("invalid integer %q: %w", x, err)
		}
		return n, nil
	case int64:
		return x, nil
	case int:
		return int64(x), nil
	default:
		return 0, fmt.Errorf("unsupported integer type %T", v)
	}
}

// jsonInt is the tolerant form for non-critical metadata; financial result
// codes must use jsonIntStrict so malformed values never mean success.
func jsonInt(v any) int64 {
	n, _ := jsonIntStrict(v)
	return n
}
