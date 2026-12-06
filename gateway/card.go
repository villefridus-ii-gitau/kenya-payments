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
	"maps"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type CardConfig struct {
	Endpoint      string
	SecretKey     string
	WebhookSecret string
	Timeout       time.Duration
	// Paystack enables Paystack checkout and signed charge settlement.
	Paystack bool
	// PaystackWebhookKeys maps signing key IDs to secrets. With keys configured,
	// Paystack webhooks must carry a timestamped signature.
	PaystackWebhookKeys map[string]string
}

type CardGateway struct {
	cfg    CardConfig
	client *http.Client
}

func NewCardGateway(cfg CardConfig) *CardGateway {
	if cfg.Timeout <= 0 {
		cfg.Timeout = 15 * time.Second
	}
	if cfg.Paystack && cfg.Endpoint == "" {
		cfg.Endpoint = paystackInitializeURL
	}
	// Clone so later caller mutation of the config map cannot change this
	// gateway's webhook keys (the Paystack verifier already clones).
	cfg.PaystackWebhookKeys = maps.Clone(cfg.PaystackWebhookKeys)
	return &CardGateway{cfg: cfg, client: newHTTPClient(cfg.Timeout)}
}

// Close releases idle HTTP connections. Safe on a nil receiver.
func (c *CardGateway) Close() error {
	if c == nil {
		return nil
	}
	closeIdleConnections(c.client)
	return nil
}

func (c *CardGateway) Name() string {
	if c != nil && c.cfg.Paystack {
		return "paystack"
	}
	return "card_gateway"
}

func (c *CardGateway) ready() error {
	if c == nil || c.client == nil {
		return ErrGatewayNotConfigured
	}
	return nil
}

func (c *CardGateway) InitCheckout(ctx context.Context, req CardCheckoutRequest) (*CardCheckoutResponse, error) {
	if err := c.ready(); err != nil {
		return nil, err
	}
	ctx = ctxOrBackground(ctx)
	if req.AmountCents <= 0 || req.AmountCents > 25000000 {
		return nil, fmt.Errorf("invalid card amount %d cents (allowed 1 to 25000000)", req.AmountCents)
	}
	if email := strings.TrimSpace(req.Email); email == "" || strings.Count(email, "@") != 1 || strings.ContainsAny(email, " \t\r\n") {
		return nil, fmt.Errorf("a valid email is required")
	} else {
		req.Email = email
	}
	req.Currency = strings.ToUpper(strings.TrimSpace(req.Currency))
	if req.Currency == "" {
		req.Currency = "KES"
	}
	if len(req.Currency) != 3 {
		return nil, fmt.Errorf("invalid card currency %q", req.Currency)
	}
	req.CallbackURL = strings.TrimSpace(req.CallbackURL)
	if req.CallbackURL != "" {
		if err := validEndpoint(req.CallbackURL, "callback_url"); err != nil {
			return nil, err
		}
	}
	data := map[string]any{
		"email":        req.Email,
		"amount":       req.AmountCents,
		"currency":     req.Currency,
		"reference":    req.Reference,
		"callback_url": req.CallbackURL,
	}
	if c.cfg.Paystack {
		data["amount"] = strconv.FormatInt(req.AmountCents, 10)
		if req.PaymentID != "" {
			req.Reference = PaystackReference(req.PaymentID)
			data["reference"] = req.Reference
		}
		if req.CallbackURL == "" {
			delete(data, "callback_url")
		} else if err := validEndpoint(req.CallbackURL, "callback_url"); err != nil {
			return nil, err
		}
	}
	payload, _ := json.Marshal(data)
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
	defer closeBody(resp.Body)
	raw, err := readProviderResponse(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, parseProviderError("card", "checkout", resp.StatusCode, raw)
	}
	if c.cfg.Paystack {
		return parsePaystackCheckout(raw, req.Reference)
	}
	var out struct {
		AuthorizationURL string `json:"authorization_url"`
		CheckoutURL      string `json:"checkout_url"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("invalid card gateway response: %w", err)
	}
	u := strings.TrimSpace(out.AuthorizationURL)
	if u == "" {
		u = strings.TrimSpace(out.CheckoutURL)
	}
	if u == "" {
		return nil, fmt.Errorf("card gateway response missing authorization_url/checkout_url")
	}
	return &CardCheckoutResponse{Provider: "card_gateway", Reference: strings.TrimSpace(req.Reference), CheckoutURL: u}, nil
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
	if i := strings.IndexByte(clean, '='); i > 0 {
		prefix, value := strings.ToLower(strings.TrimSpace(clean[:i])), strings.TrimSpace(clean[i+1:])
		switch prefix {
		case "sha512":
			algorithm, clean = "sha512", value
		case "sha256":
			algorithm, clean = "sha256", value
		}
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
	if secret == "" {
		return ""
	}
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}
