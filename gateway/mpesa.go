package gateway

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/kenya-payments/kenya-payments/money"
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
	Timeout            time.Duration
}

// MpesaDaraja implements STKProvider and B2CProvider against Safaricom Daraja 2.0.
type MpesaDaraja struct {
	cfg        MpesaConfig
	client     *http.Client
	mu         sync.Mutex
	cachedTok  string
	tokExpires time.Time
}

func NewMpesaDaraja(cfg MpesaConfig) *MpesaDaraja {
	if cfg.BaseURL == "" {
		cfg.BaseURL = "https://sandbox.safaricom.co.ke"
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 15 * time.Second
	}
	return &MpesaDaraja{cfg: cfg, client: newHTTPClient(cfg.Timeout)}
}

func (m *MpesaDaraja) Name() string { return "mpesa_daraja" }

// Password generates the Daraja Lipa na M-Pesa Online base64 password.
func (m *MpesaDaraja) Password(ts time.Time) (password string, timestamp string) {
	timestamp = ts.In(time.FixedZone("EAT", 3*3600)).Format("20060102150405")
	raw := m.cfg.ShortCode + m.cfg.Passkey + timestamp
	return base64.StdEncoding.EncodeToString([]byte(raw)), timestamp
}

func (m *MpesaDaraja) getOAuthToken(ctx context.Context) (string, error) {
	m.mu.Lock()
	if m.cachedTok != "" && time.Now().Before(m.tokExpires) {
		tok := m.cachedTok
		m.mu.Unlock()
		return tok, nil
	}
	m.mu.Unlock()

	endpoint := strings.TrimRight(m.cfg.BaseURL, "/") + "/oauth/v1/generate?grant_type=client_credentials"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", err
	}
	creds := base64.StdEncoding.EncodeToString([]byte(m.cfg.ConsumerKey + ":" + m.cfg.ConsumerSecret))
	req.Header.Set("Authorization", "Basic "+creds)

	resp, err := m.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, err := readProviderResponse(resp.Body)
	if err != nil {
		return "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("Daraja OAuth HTTP %d: %s", resp.StatusCode, errorBody(raw))
	}
	var out struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || out.AccessToken == "" {
		return "", fmt.Errorf("invalid Daraja OAuth response: %s", errorBody(raw))
	}

	m.mu.Lock()
	m.cachedTok = out.AccessToken
	m.tokExpires = time.Now().Add(50 * time.Minute)
	m.mu.Unlock()
	return out.AccessToken, nil
}

func (m *MpesaDaraja) InitiateSTKPush(ctx context.Context, req STKRequest) (*STKResponse, error) {
	tok, err := m.getOAuthToken(ctx)
	if err != nil {
		return nil, err
	}
	msisdn, err := money.NormalizeKenyanMSISDN(req.MSISDN)
	if err != nil {
		return nil, err
	}
	pwd, ts := m.Password(time.Now())
	cbURL := req.CallbackURL
	if cbURL == "" {
		cbURL = m.cfg.CallbackURL
	}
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
	resp, err := m.client.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := readProviderResponse(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("Daraja STK HTTP %d: %s", resp.StatusCode, errorBody(raw))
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
	if out.ResponseCode != "" && out.ResponseCode != "0" {
		return nil, fmt.Errorf("Daraja STK error %s: %s", out.ResponseCode, out.ResponseDescription)
	}
	return &STKResponse{
		Provider:          "mpesa_daraja",
		CheckoutRequestID: out.CheckoutRequestID,
		MerchantRequestID: out.MerchantRequestID,
		CustomerMessage:   out.CustomerMessage,
	}, nil
}

func (m *MpesaDaraja) SendB2C(ctx context.Context, req B2CRequest) (*B2CResponse, error) {
	tok, err := m.getOAuthToken(ctx)
	if err != nil {
		return nil, err
	}
	msisdn, err := money.NormalizeKenyanMSISDN(req.MSISDN)
	if err != nil {
		return nil, err
	}
	cmd := req.CommandID
	if cmd == "" {
		cmd = "BusinessPayment"
	}
	resURL := req.CallbackURL
	if resURL == "" {
		resURL = m.cfg.B2CResultURL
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
		"QueueTimeOutURL":          m.cfg.B2CTimeoutURL,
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
	resp, err := m.client.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := readProviderResponse(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("Daraja B2C HTTP %d: %s", resp.StatusCode, errorBody(raw))
	}
	var out struct {
		ConversationID           string `json:"ConversationID"`
		OriginatorConversationID string `json:"OriginatorConversationID"`
		ResponseCode             string `json:"ResponseCode"`
	}
	_ = json.Unmarshal(raw, &out)
	return &B2CResponse{
		Provider:                 "mpesa_daraja",
		OriginatorConversationID: out.OriginatorConversationID,
		ConversationID:           out.ConversationID,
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
	MpesaReceipt      string
	PhoneNumber       string
}

// ParseSTKCallback decodes a Daraja STK Push callback JSON payload.
func ParseSTKCallback(raw []byte) (*ParsedSTKCallback, error) {
	var body struct {
		Body struct {
			STKCallback struct {
				MerchantRequestID string `json:"MerchantRequestID"`
				CheckoutRequestID string `json:"CheckoutRequestID"`
				ResultCode        int    `json:"ResultCode"`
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
	if cb.CheckoutRequestID == "" {
		return nil, fmt.Errorf("missing CheckoutRequestID in Daraja stkCallback")
	}
	out := &ParsedSTKCallback{
		MerchantRequestID: cb.MerchantRequestID,
		CheckoutRequestID: cb.CheckoutRequestID,
		ResultCode:        cb.ResultCode,
		ResultDesc:        cb.ResultDesc,
	}
	for _, it := range cb.CallbackMetadata.Item {
		switch it.Name {
		case "Amount":
			if v, ok := it.Value.(float64); ok {
				out.AmountKES = v
			}
		case "MpesaReceiptNumber":
			out.MpesaReceipt = fmt.Sprint(it.Value)
		case "PhoneNumber":
			out.PhoneNumber = fmt.Sprint(it.Value)
		}
	}
	return out, nil
}
