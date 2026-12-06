package gateway

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/villefridus-ii-gitau/kenya-payments/money"
)

// MpesaConfig configures Safaricom Daraja 2.0 API (sandbox or live).
type MpesaConfig struct {
	BaseURL            string // e.g. https://sandbox.safaricom.co.ke or https://api.safaricom.co.ke
	ConsumerKey        string
	ConsumerSecret     string
	ShortCode          string
	Passkey            string
	CallbackURL        string
	InitiatorName      string
	SecurityCredential string
	B2CTimeoutURL      string
	B2CResultURL       string
	B2BTimeoutURL      string
	B2BResultURL       string
	ReversalTimeoutURL string
	ReversalResultURL  string
	Timeout            time.Duration

	// B2CHakikishaShortCode enables customer name lookup for this approved shortcode.
	B2CHakikishaShortCode string
	// EnableB2BHakikisha enables Query Org Info for the configured Daraja app.
	EnableB2BHakikisha bool
}

// MpesaDaraja implements STKProvider and B2CProvider against Safaricom Daraja 2.0.
type MpesaDaraja struct {
	cfg          MpesaConfig
	client       *http.Client
	mu           sync.Mutex
	cachedTok    string
	tokExpires   time.Time
	tokenRefresh *mpesaTokenRefresh
}

type mpesaTokenRefresh struct {
	done  chan struct{}
	token string
	err   error
}

func NewMpesaDaraja(cfg MpesaConfig) *MpesaDaraja {
	// No implicit sandbox default: a misconfigured live deployment must fail
	// validation instead of quietly sending money-moving requests to sandbox.
	if cfg.Timeout <= 0 {
		cfg.Timeout = 15 * time.Second
	}
	return &MpesaDaraja{cfg: cfg, client: newHTTPClient(cfg.Timeout)}
}

func (m *MpesaDaraja) Name() string { return "mpesa_daraja" }

// Close releases idle HTTP connections. Safe on a nil receiver.
func (m *MpesaDaraja) Close() error {
	if m == nil {
		return nil
	}
	closeIdleConnections(m.client)
	return nil
}

// httpClient returns the configured client, or a default provider client
// for zero-value adapters. A nil *http.Client used to panic inside the
// token-refresh goroutine, which no caller recover() can catch.
func (m *MpesaDaraja) httpClient() *http.Client {
	if m != nil && m.client != nil {
		return m.client
	}
	return newHTTPClient(15 * time.Second)
}

func (m *MpesaDaraja) ready() error {
	if m == nil {
		return ErrGatewayNotConfigured
	}
	return nil
}

// Password generates the Daraja Lipa na M-Pesa Online base64 password.
func (m *MpesaDaraja) Password(ts time.Time) (password string, timestamp string) {
	timestamp = ts.In(time.FixedZone("EAT", 3*3600)).Format("20060102150405")
	if m == nil {
		return "", timestamp
	}
	raw := m.cfg.ShortCode + m.cfg.Passkey + timestamp
	return base64.StdEncoding.EncodeToString([]byte(raw)), timestamp
}

func (m *MpesaDaraja) getOAuthToken(ctx context.Context) (string, error) {
	if err := m.ready(); err != nil {
		return "", err
	}
	ctx = ctxOrBackground(ctx)
	if err := ctx.Err(); err != nil {
		return "", err
	}
	m.mu.Lock()
	if m.cachedTok != "" && time.Now().Before(m.tokExpires) {
		tok := m.cachedTok
		m.mu.Unlock()
		return tok, nil
	}
	refresh := m.tokenRefresh
	if refresh == nil {
		refresh = &mpesaTokenRefresh{done: make(chan struct{})}
		m.tokenRefresh = refresh
		// All waiters share one OAuth request bounded by the HTTP client timeout.
		// A caller can cancel its wait without canceling the other waiters.
		go m.refreshOAuthToken(context.WithoutCancel(ctx), refresh)
	}
	m.mu.Unlock()
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case <-refresh.done:
		return refresh.token, refresh.err
	}
}

func (m *MpesaDaraja) refreshOAuthToken(ctx context.Context, refresh *mpesaTokenRefresh) {
	token, ttl, err := m.fetchOAuthToken(ctx)
	m.mu.Lock()
	if err == nil {
		m.cachedTok, m.tokExpires = token, time.Now().Add(ttl)
	}
	refresh.token, refresh.err = token, err
	m.tokenRefresh = nil
	close(refresh.done)
	m.mu.Unlock()
}

func (m *MpesaDaraja) fetchOAuthToken(ctx context.Context) (string, time.Duration, error) {
	endpoint := strings.TrimRight(m.cfg.BaseURL, "/") + "/oauth/v1/generate?grant_type=client_credentials"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", 0, err
	}
	req.SetBasicAuth(m.cfg.ConsumerKey, m.cfg.ConsumerSecret)

	resp, err := m.httpClient().Do(req)
	if err != nil {
		return "", 0, err
	}
	defer closeBody(resp.Body)
	raw, err := readProviderResponse(resp.Body)
	if err != nil {
		return "", 0, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", 0, parseProviderError("mpesa", "oauth", resp.StatusCode, raw)
	}
	var out struct {
		AccessToken string      `json:"access_token"`
		ExpiresIn   json.Number `json:"expires_in"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || strings.TrimSpace(out.AccessToken) == "" {
		return "", 0, fmt.Errorf("invalid Daraja OAuth response")
	}
	var seconds int64
	if out.ExpiresIn != "" {
		seconds, err = out.ExpiresIn.Int64()
		if err != nil || seconds < 0 || seconds > math.MaxInt64/int64(time.Second) {
			return "", 0, fmt.Errorf("invalid Daraja OAuth expiry")
		}
	}

	// Honor quoted and numeric TTLs and renew early to allow for clock skew.
	if seconds <= 0 {
		return out.AccessToken, 50 * time.Minute, nil
	}
	ttl := time.Duration(seconds) * time.Second
	if ttl <= time.Minute {
		return out.AccessToken, ttl / 2, nil
	}
	return out.AccessToken, ttl - time.Minute, nil
}

func (m *MpesaDaraja) InitiateSTKPush(ctx context.Context, req STKRequest) (*STKResponse, error) {
	if err := m.ready(); err != nil {
		return nil, err
	}
	ctx = ctxOrBackground(ctx)
	if req.AmountKES <= 0 || req.AmountKES > money.MaxMpesaSingleTxCents/100 {
		return nil, fmt.Errorf("invalid STK amount %v KES (allowed 1 to 250000)", req.AmountKES)
	}
	msisdn, err := money.NormalizeKenyanMSISDN(req.MSISDN)
	if err != nil {
		return nil, err
	}
	cbURL := firstNonEmpty(req.CallbackURL, m.cfg.CallbackURL)
	if cbURL != "" {
		if err := validEndpoint(cbURL, "CallBackURL"); err != nil {
			return nil, err
		}
	}
	tok, err := m.getOAuthToken(ctx)
	if err != nil {
		return nil, err
	}
	pwd, ts := m.Password(time.Now())
	payload, _ := json.Marshal(map[string]any{
		"BusinessShortCode": m.cfg.ShortCode,
		"Password":          pwd,
		"Timestamp":         ts,
		"TransactionType":   "CustomerPayBillOnline",
		"Amount":            req.AmountKES,
		"PartyA":            msisdn,
		"PartyB":            m.cfg.ShortCode,
		"PhoneNumber":       msisdn,
		"CallBackURL":       cbURL,
		"AccountReference":  req.AccountRef,
		"TransactionDesc":   req.Description,
	})
	endpoint := strings.TrimRight(m.cfg.BaseURL, "/") + "/mpesa/stkpush/v1/processrequest"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Authorization", "Bearer "+tok)
	httpReq.Header.Set("Content-Type", "application/json")
	resp, err := m.httpClient().Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer closeBody(resp.Body)
	raw, err := readProviderResponse(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, parseProviderError("mpesa", "stk", resp.StatusCode, raw)
	}
	var out struct {
		MerchantRequestID   string `json:"MerchantRequestID"`
		CheckoutRequestID   string `json:"CheckoutRequestID"`
		ResponseCode        string `json:"ResponseCode"`
		ResponseDescription string `json:"ResponseDescription"`
		CustomerMessage     string `json:"CustomerMessage"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	if code := strings.TrimSpace(out.ResponseCode); code == "" {
		return nil, fmt.Errorf("Daraja STK response missing ResponseCode: %s", errorBody(raw))
	} else if code != "0" {
		return nil, fmt.Errorf("Daraja STK error %s: %s", code, out.ResponseDescription)
	}
	if strings.TrimSpace(out.CheckoutRequestID) == "" {
		return nil, fmt.Errorf("Daraja STK response missing CheckoutRequestID: %s", errorBody(raw))
	}
	return &STKResponse{
		Provider:          "mpesa_daraja",
		CheckoutRequestID: strings.TrimSpace(out.CheckoutRequestID),
		MerchantRequestID: strings.TrimSpace(out.MerchantRequestID),
		CustomerMessage:   out.CustomerMessage,
	}, nil
}

func (m *MpesaDaraja) SendB2C(ctx context.Context, req B2CRequest) (*B2CResponse, error) {
	if err := m.ready(); err != nil {
		return nil, err
	}
	ctx = ctxOrBackground(ctx)
	if req.AmountKES <= 0 || req.AmountKES > money.MaxMpesaSingleTxCents/100 {
		return nil, fmt.Errorf("invalid B2C amount %v KES (allowed 1 to 250000)", req.AmountKES)
	}
	msisdn, err := money.NormalizeKenyanMSISDN(req.MSISDN)
	if err != nil {
		return nil, err
	}
	req.PayoutID = strings.TrimSpace(req.PayoutID)
	if req.PayoutID == "" {
		return nil, fmt.Errorf("payout ID is required")
	}
	cmd := strings.TrimSpace(req.CommandID)
	if cmd == "" {
		cmd = "BusinessPayment"
	}
	switch cmd {
	case "SalaryPayment", "BusinessPayment", "PromotionPayment":
	default:
		return nil, fmt.Errorf("invalid B2C command ID %q", req.CommandID)
	}
	resURL := firstNonEmpty(req.CallbackURL, m.cfg.B2CResultURL)
	timeoutURL := firstNonEmpty(m.cfg.B2CTimeoutURL)
	if resURL != "" {
		if err := validEndpoint(resURL, "ResultURL"); err != nil {
			return nil, err
		}
	}
	if timeoutURL != "" {
		if err := validEndpoint(timeoutURL, "QueueTimeOutURL"); err != nil {
			return nil, err
		}
	}
	tok, err := m.getOAuthToken(ctx)
	if err != nil {
		return nil, err
	}
	payload, _ := json.Marshal(map[string]any{
		"OriginatorConversationID": req.PayoutID,
		"InitiatorName":            m.cfg.InitiatorName,
		"SecurityCredential":       m.cfg.SecurityCredential,
		"CommandID":                cmd,
		"Amount":                   req.AmountKES,
		"PartyA":                   m.cfg.ShortCode,
		"PartyB":                   msisdn,
		"Remarks":                  req.Remarks,
		"QueueTimeOutURL":          timeoutURL,
		"ResultURL":                resURL,
		"Occasion":                 req.PayoutID,
	})
	endpoint := strings.TrimRight(m.cfg.BaseURL, "/") + "/mpesa/b2c/v3/paymentrequest"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Authorization", "Bearer "+tok)
	httpReq.Header.Set("Content-Type", "application/json")
	resp, err := m.httpClient().Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer closeBody(resp.Body)
	raw, err := readProviderResponse(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, parseProviderError("mpesa", "b2c", resp.StatusCode, raw)
	}
	var out struct {
		ConversationID           string `json:"ConversationID"`
		OriginatorConversationID string `json:"OriginatorConversationID"`
		ResponseCode             string `json:"ResponseCode"`
		ResponseDescription      string `json:"ResponseDescription"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("invalid Daraja B2C response: %w", err)
	}
	if code := strings.TrimSpace(out.ResponseCode); code == "" {
		return nil, fmt.Errorf("Daraja B2C response missing ResponseCode: %s", errorBody(raw))
	} else if code != "0" {
		return nil, fmt.Errorf("Daraja B2C error %s: %s", code, out.ResponseDescription)
	}
	if strings.TrimSpace(out.ConversationID) == "" && strings.TrimSpace(out.OriginatorConversationID) == "" {
		return nil, fmt.Errorf("Daraja B2C response missing conversation IDs: %s", errorBody(raw))
	}
	return &B2CResponse{
		Provider:                 "mpesa_daraja",
		OriginatorConversationID: strings.TrimSpace(out.OriginatorConversationID),
		ConversationID:           strings.TrimSpace(out.ConversationID),
		Status:                   "pending",
	}, nil
}

// ParsedSTKCallback normalizes Safaricom Daraja Body.stkCallback webhooks.
type ParsedSTKCallback struct {
	MerchantRequestID string
	CheckoutRequestID string
	ResultCode        int
	ResultDesc        string
	AmountKES         float64
	// AmountPresent reports whether CallbackMetadata carried an Amount
	// item. Settlement of a successful callback requires it: an absent
	// amount previously settled with no amount verification at all.
	AmountPresent bool
	MpesaReceipt  string
	PhoneNumber   string
}

// maxSTKCallbackItems bounds CallbackMetadata items in one callback.
const maxSTKCallbackItems = 1000

// ParseSTKCallback decodes a Daraja STK Push callback JSON payload.
func ParseSTKCallback(raw []byte) (*ParsedSTKCallback, error) {
	if err := checkCallbackSize(raw); err != nil {
		return nil, err
	}
	var body struct {
		Body struct {
			STKCallback struct {
				MerchantRequestID string `json:"MerchantRequestID"`
				CheckoutRequestID string `json:"CheckoutRequestID"`
				ResultCode        any    `json:"ResultCode"`
				ResultDesc        string `json:"ResultDesc"`
				CallbackMetadata  struct {
					Item []struct {
						Name  string `json:"Name"`
						Value any    `json:"Value"`
					} `json:"Item"`
				} `json:"CallbackMetadata"`
			} `json:"stkCallback"`
		} `json:"Body"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return nil, err
	}
	cb := body.Body.STKCallback
	cb.CheckoutRequestID = strings.TrimSpace(cb.CheckoutRequestID)
	cb.MerchantRequestID = strings.TrimSpace(cb.MerchantRequestID)
	if cb.CheckoutRequestID == "" {
		return nil, fmt.Errorf("missing CheckoutRequestID in Daraja stkCallback")
	}
	if cb.ResultCode == nil {
		return nil, fmt.Errorf("missing ResultCode in stkCallback")
	}
	code, err := jsonIntStrict(cb.ResultCode)
	if err != nil {
		return nil, fmt.Errorf("invalid ResultCode in stkCallback: %w", err)
	}
	if int64(int(code)) != code {
		return nil, fmt.Errorf("ResultCode in stkCallback is out of range")
	}
	out := &ParsedSTKCallback{
		MerchantRequestID: cb.MerchantRequestID,
		CheckoutRequestID: cb.CheckoutRequestID,
		ResultCode:        int(code),
		ResultDesc:        cb.ResultDesc,
	}
	if len(cb.CallbackMetadata.Item) > maxSTKCallbackItems {
		return nil, fmt.Errorf("stkCallback has too many metadata items")
	}
	seen := map[string]string{}
	for _, it := range cb.CallbackMetadata.Item {
		name := strings.TrimSpace(it.Name)
		value := jsonAmountString(it.Value)
		// Duplicate metadata with differing values is ambiguous: the
		// last item must not silently choose the settled amount/receipt.
		lower := strings.ToLower(name)
		if prev, dup := seen[lower]; dup && prev != value {
			return nil, fmt.Errorf("conflicting duplicate %q in stkCallback", name)
		}
		seen[lower] = value
		switch {
		case strings.EqualFold(name, "Amount"):
			// Exact decimal parsing: strconv.ParseFloat accepted
			// "NaN"/"+Inf" as amounts here.
			cents, parseErr := parseProviderAmount(value)
			if parseErr != nil {
				return nil, fmt.Errorf("%w: invalid Amount in stkCallback", money.ErrAmountMismatch)
			}
			out.AmountKES = float64(cents) / 100
			out.AmountPresent = true
		case strings.EqualFold(name, "MpesaReceiptNumber"):
			out.MpesaReceipt = value
		case strings.EqualFold(name, "PhoneNumber"):
			out.PhoneNumber = value
		}
	}
	return out, nil
}
