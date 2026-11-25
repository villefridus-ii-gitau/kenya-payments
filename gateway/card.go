package gateway

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

type CardConfig struct {
	Endpoint      string
	SecretKey     string
	WebhookSecret string
	Timeout       time.Duration
}

type CardGateway struct {
	cfg    CardConfig
	client *http.Client
}

func NewCardGateway(cfg CardConfig) *CardGateway {
	if cfg.Timeout <= 0 {
		cfg.Timeout = 15 * time.Second
	}
	return &CardGateway{cfg: cfg, client: newHTTPClient(cfg.Timeout)}
}

func (c *CardGateway) Name() string { return "card_gateway" }

func (c *CardGateway) InitCheckout(ctx context.Context, req CardCheckoutRequest) (*CardCheckoutResponse, error) {
	payload, _ := json.Marshal(map[string]any{
		"email":        req.Email,
		"amount":       req.AmountCents,
		"currency":     req.Currency,
		"reference":    req.Reference,
		"callback_url": req.CallbackURL,
	})
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.cfg.Endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if c.cfg.SecretKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+c.cfg.SecretKey)
	}
	resp, err := c.client.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := readProviderResponse(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("Card gateway HTTP %d: %s", resp.StatusCode, errorBody(raw))
	}
	var out struct {
		AuthorizationURL string `json:"authorization_url"`
		CheckoutURL      string `json:"checkout_url"`
	}
	_ = json.Unmarshal(raw, &out)
	u := out.AuthorizationURL
	if u == "" {
		u = out.CheckoutURL
	}
	if u == "" {
		u = "https://checkout.example.ke/" + req.Reference
	}
	return &CardCheckoutResponse{Provider: "card_gateway", Reference: req.Reference, CheckoutURL: u}, nil
}

// VerifyCardWebhookSignature validates HMAC-SHA512 (Paystack style) or HMAC-SHA256
// in constant time. It fails closed: an empty secret or an unparseable signature
// is always rejected, so a misconfiguration can never disable verification.
func VerifyCardWebhookSignature(secret string, body []byte, sigHeader string) bool {
	if secret == "" {
		return false
	}
	clean := strings.TrimSpace(sigHeader)
	algorithm := ""
	if strings.HasPrefix(clean, "sha512=") {
		algorithm, clean = "sha512", strings.TrimSpace(strings.TrimPrefix(clean, "sha512="))
	} else if strings.HasPrefix(clean, "sha256=") {
		algorithm, clean = "sha256", strings.TrimSpace(strings.TrimPrefix(clean, "sha256="))
	}
	got, err := hex.DecodeString(clean)
	if err != nil {
		return false
	}
	if algorithm == "sha512" && len(got) != sha512.Size {
		return false
	}
	if algorithm == "sha256" && len(got) != sha256.Size {
		return false
	}
	if algorithm == "sha512" || (algorithm == "" && len(got) == sha512.Size) {
		mac := hmac.New(sha512.New, []byte(secret))
		_, _ = mac.Write(body)
		return hmac.Equal(got, mac.Sum(nil))
	}
	if algorithm == "sha256" || (algorithm == "" && len(got) == sha256.Size) {
		mac := hmac.New(sha256.New, []byte(secret))
		_, _ = mac.Write(body)
		return hmac.Equal(got, mac.Sum(nil))
	}
	return false
}

func SignCardWebhookHMAC256(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}
