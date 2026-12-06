package gateway

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/villefridus-ii-gitau/kenya-payments/money"
)

// AirtelConfig configures the Airtel Money Kenya Open API adapter.
type AirtelConfig struct {
	BaseURL       string
	Token         string // static access token (useful for tests/sandbox)
	ClientID      string // used to fetch an OAuth token when Token is empty
	ClientSecret  string
	TokenURL      string // defaults to <BaseURL>/auth/v1/token?grant_type=client_credentials
	WebhookSecret string // verifies Airtel callback HMACs; empty disables the endpoint
	Timeout       time.Duration
}

type AirtelMoney struct {
	cfg          AirtelConfig
	client       *http.Client
	mu           sync.Mutex
	cachedTok    string
	tokExpires   time.Time
	tokenRefresh *airtelTokenRefresh
}

type airtelTokenRefresh struct {
	done  chan struct{}
	token string
	err   error
}

func NewAirtelMoney(cfg AirtelConfig) *AirtelMoney {
	if cfg.Timeout <= 0 {
		cfg.Timeout = 15 * time.Second
	}
	return &AirtelMoney{cfg: cfg, client: newHTTPClient(cfg.Timeout)}
}

func (a *AirtelMoney) Name() string { return "airtel_money_ke" }

// Close releases idle HTTP connections. Safe on a nil receiver.
func (a *AirtelMoney) Close() error {
	if a == nil {
		return nil
	}
	closeIdleConnections(a.client)
	return nil
}

func (a *AirtelMoney) ready() error {
	if a == nil {
		return ErrGatewayNotConfigured
	}
	return nil
}

// getOAuthToken returns the configured static token or a cached OAuth token.
// Airtel requires client credentials on the token exchange; both Basic auth and
// X-Client-ID/X-Client-Secret headers are sent for provider compatibility.
func (a *AirtelMoney) getOAuthToken(ctx context.Context) (string, error) {
	if err := a.ready(); err != nil {
		return "", err
	}
	ctx = ctxOrBackground(ctx)
	if token := strings.TrimSpace(a.cfg.Token); token != "" {
		return token, nil
	}
	a.mu.Lock()
	if a.cachedTok != "" && time.Now().Before(a.tokExpires) {
		tok := a.cachedTok
		a.mu.Unlock()
		return tok, nil
	}
	refresh := a.tokenRefresh
	if refresh == nil {
		refresh = &airtelTokenRefresh{done: make(chan struct{})}
		a.tokenRefresh = refresh
		// Coalesce concurrent cold calls into one token exchange (the
		// Daraja adapter already does this); a caller can cancel its wait
		// without canceling the shared fetch.
		go a.refreshOAuthToken(context.WithoutCancel(ctx), refresh)
	}
	a.mu.Unlock()
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case <-refresh.done:
		return refresh.token, refresh.err
	}
}

func (a *AirtelMoney) refreshOAuthToken(ctx context.Context, refresh *airtelTokenRefresh) {
	token, ttl, err := a.fetchOAuthToken(ctx)
	a.mu.Lock()
	if err == nil {
		a.cachedTok, a.tokExpires = token, time.Now().Add(ttl)
	}
	refresh.token, refresh.err = token, err
	a.tokenRefresh = nil
	close(refresh.done)
	a.mu.Unlock()
}

func (a *AirtelMoney) fetchOAuthToken(ctx context.Context) (string, time.Duration, error) {
	if a.cfg.ClientID == "" || a.cfg.ClientSecret == "" {
		return "", 0, fmt.Errorf("Airtel Money requires Token or ClientID/ClientSecret")
	}
	endpoint := a.cfg.TokenURL
	if endpoint == "" {
		endpoint = strings.TrimRight(a.cfg.BaseURL, "/") + "/auth/v1/token?grant_type=client_credentials"
	}
	var out struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int64  `json:"expires_in"`
	}
	ref, err := uuid4()
	if err != nil {
		return "", 0, err
	}
	if err := doJSON(ctx, a.client, "POST", endpoint, nil, map[string]string{
		"X-Client-ID":     a.cfg.ClientID,
		"X-Client-Secret": a.cfg.ClientSecret,
		"Authorization":   "Basic " + basicAuth(a.cfg.ClientID, a.cfg.ClientSecret),
		"X-Reference-Id":  ref,
	}, &out); err != nil {
		return "", 0, err
	}
	if strings.TrimSpace(out.AccessToken) == "" {
		return "", 0, fmt.Errorf("invalid Airtel OAuth response: missing access_token")
	}
	if out.ExpiresIn < 0 || out.ExpiresIn > math.MaxInt64/int64(time.Second) {
		return "", 0, fmt.Errorf("invalid Airtel OAuth response: invalid expires_in")
	}
	ttl := time.Duration(out.ExpiresIn) * time.Second
	if ttl <= 60*time.Second {
		ttl = 50 * time.Minute
	} else {
		ttl -= 60 * time.Second // renew early
	}
	return strings.TrimSpace(out.AccessToken), ttl, nil
}

// airtelEnvelope captures the success flag Airtel returns on money-moving
// calls. A HTTP 200 with {"success":false} must not be treated as an
// initiated payment (the old nil-out calls discarded the body entirely).
type airtelEnvelope struct {
	Success *bool  `json:"success"`
	Message string `json:"message"`
	Status  string `json:"status"`
}

func (e *airtelEnvelope) check() error {
	if e != nil && e.Success != nil && !*e.Success {
		return fmt.Errorf("Airtel rejected request: %s", sanitizeErrorText(firstNonEmpty(e.Message, e.Status)))
	}
	return nil
}

func (a *AirtelMoney) do(ctx context.Context, method, path string, payload any, out any) error {
	token, err := a.getOAuthToken(ctx)
	if err != nil {
		return err
	}
	ref, err := uuid4()
	if err != nil {
		return err
	}
	return doJSON(ctx, a.client, method, strings.TrimRight(a.cfg.BaseURL, "/")+path, payload, map[string]string{
		"Authorization":  "Bearer " + token,
		"X-Reference-Id": ref,
	}, out)
}

// InitiateSTKPush (Airtel Money collection) sends an USSD prompt to the
// subscriber. AmountKES is expressed in whole KES as in the Daraja adapter.
func (a *AirtelMoney) InitiateSTKPush(ctx context.Context, req STKRequest) (*STKResponse, error) {
	if err := a.ready(); err != nil {
		return nil, err
	}
	ctx = ctxOrBackground(ctx)
	msisdn, err := money.NormalizeKenyanMSISDN(req.MSISDN)
	if err != nil {
		return nil, err
	}
	if req.AmountKES <= 0 || req.AmountKES > money.MaxMpesaSingleTxCents/100 {
		return nil, fmt.Errorf("invalid Airtel STK amount %v KES (allowed 1 to 250000)", req.AmountKES)
	}
	if strings.TrimSpace(req.PaymentID) == "" {
		return nil, fmt.Errorf("payment ID is required")
	}
	req.PaymentID = strings.TrimSpace(req.PaymentID)
	local9 := strings.TrimPrefix(msisdn, "254")
	payload := map[string]any{
		"reference": req.AccountRef,
		"subscriber": map[string]any{
			"country": "KE", "currency": "KES", "msisdn": local9,
		},
		"transaction": map[string]any{
			"amount": req.AmountKES, "country": "KE", "currency": "KES", "id": req.PaymentID,
		},
	}
	var env airtelEnvelope
	if err := a.do(ctx, "POST", "/merchant/v1/payments/", payload, &env); err != nil {
		return nil, err
	}
	if err := env.check(); err != nil {
		return nil, err
	}
	return &STKResponse{
		Provider: "airtel_money_ke", CheckoutRequestID: "airtel_" + req.PaymentID,
		MerchantRequestID: req.AccountRef, CustomerMessage: "Approve Airtel Money PIN",
	}, nil
}
