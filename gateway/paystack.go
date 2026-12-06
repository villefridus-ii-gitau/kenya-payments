package gateway

import (
	"crypto/hmac"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strconv"
	"strings"
	"time"
)

const paystackInitializeURL = "https://api.paystack.co/transaction/initialize"

// ErrInvalidWebhookSignature is returned before webhook parsing or writes.
var ErrInvalidWebhookSignature = errors.New("invalid webhook signature")

// PaystackReference derives a provider-safe reference from a generated payment ID.
func PaystackReference(paymentID string) string {
	return "kp-" + strings.ReplaceAll(paymentID, "_", "-")
}

func parsePaystackCheckout(raw []byte, expectedRef string) (*CardCheckoutResponse, error) {
	var response struct {
		Status  bool   `json:"status"`
		Message string `json:"message"`
		Data    struct {
			URL       string `json:"authorization_url"`
			Reference string `json:"reference"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &response); err != nil {
		return nil, fmt.Errorf("invalid Paystack checkout response: %w", err)
	}
	if !response.Status {
		return nil, &ProviderError{Provider: "paystack", Endpoint: "checkout", StatusCode: 200, Message: sanitizeErrorText(response.Message)}
	}
	if strings.TrimSpace(response.Data.Reference) == "" || expectedRef != "" && strings.TrimSpace(response.Data.Reference) != strings.TrimSpace(expectedRef) {
		return nil, fmt.Errorf("Paystack checkout reference does not match the request")
	}
	if err := validEndpoint(response.Data.URL, "Paystack checkout URL"); err != nil {
		return nil, err
	}
	return &CardCheckoutResponse{Provider: "paystack", Reference: strings.TrimSpace(response.Data.Reference), CheckoutURL: strings.TrimSpace(response.Data.URL)}, nil
}

// PaystackWebhookVerifier verifies the current and legacy Paystack signatures.
type PaystackWebhookVerifier struct {
	keys   map[string]string
	legacy string
}

func NewPaystackWebhookVerifier(cfg CardConfig) *PaystackWebhookVerifier {
	return &PaystackWebhookVerifier{keys: maps.Clone(cfg.PaystackWebhookKeys), legacy: firstNonEmpty(cfg.WebhookSecret, cfg.SecretKey)}
}

// Verify authenticates the raw request body before decoding it. Timestamped
// signatures use the configured key ID and a five-minute clock window.
func (v *PaystackWebhookVerifier) Verify(raw []byte, signature, legacy string, now time.Time) bool {
	if v == nil {
		return false
	}
	if signature == "" && len(v.keys) == 0 {
		return v.legacy != "" && verifyPaystackDigest(v.legacy, "", raw, legacy)
	}
	var timestamp string
	parts := strings.Split(signature, ",")
	for _, part := range parts {
		name, value, _ := strings.Cut(strings.TrimSpace(part), "=")
		if name == "t" {
			if timestamp != "" || value == "" {
				return false
			}
			timestamp = value
		}
	}
	seconds, err := strconv.ParseInt(timestamp, 10, 64)
	if err != nil {
		return false
	}
	age := now.Sub(time.Unix(seconds, 0))
	if age > 5*time.Minute || age < -5*time.Minute {
		return false
	}
	for _, part := range parts {
		name, value, _ := strings.Cut(strings.TrimSpace(part), "=")
		if name != "v1" {
			continue
		}
		id, digest, _ := strings.Cut(value, ":")
		if key := v.keys[id]; key != "" && verifyPaystackDigest(key, timestamp+".", raw, digest) {
			return true
		}
	}
	return false
}

func verifyPaystackDigest(secret, prefix string, raw []byte, digest string) bool {
	if len(digest) != sha512.Size*2 {
		return false
	}
	var provided [sha512.Size]byte
	if _, err := hex.Decode(provided[:], []byte(digest)); err != nil {
		return false
	}
	mac := hmac.New(sha512.New, []byte(secret))
	_, _ = mac.Write([]byte(prefix))
	_, _ = mac.Write(raw)
	return hmac.Equal(provided[:], mac.Sum(nil))
}

// PaystackCharge represents a successful signed charge notification.
type PaystackCharge struct {
	Reference   string `json:"reference"`
	AmountCents int64  `json:"amount"`
	Currency    string `json:"currency"`
	Status      string `json:"status"`
}

func ParsePaystackCharge(raw []byte) (*PaystackCharge, error) {
	if err := checkCallbackSize(raw); err != nil {
		return nil, err
	}
	var event struct {
		Name string          `json:"event"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &event); err != nil {
		return nil, err
	}
	if event.Name != "charge.success" {
		return nil, nil
	}
	var charge PaystackCharge
	if err := json.Unmarshal(event.Data, &charge); err != nil {
		return nil, err
	}
	charge.Reference = strings.TrimSpace(charge.Reference)
	charge.Currency = strings.ToUpper(strings.TrimSpace(charge.Currency))
	charge.Status = strings.ToLower(strings.TrimSpace(charge.Status))
	if charge.Reference == "" || charge.AmountCents <= 0 || charge.Currency == "" || charge.Status != "success" {
		return nil, fmt.Errorf("incomplete Paystack charge confirmation")
	}
	return &charge, nil
}
