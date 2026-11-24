package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/kenya-payments/kenya-payments/money"
)

type AirtelConfig struct {
	BaseURL string
	Token   string
	Timeout time.Duration
}

type AirtelMoney struct {
	cfg    AirtelConfig
	client *http.Client
}

func NewAirtelMoney(cfg AirtelConfig) *AirtelMoney {
	if cfg.Timeout <= 0 {
		cfg.Timeout = 15 * time.Second
	}
	return &AirtelMoney{cfg: cfg, client: &http.Client{Timeout: cfg.Timeout}}
}

func (a *AirtelMoney) Name() string { return "airtel_money_ke" }

func (a *AirtelMoney) InitiateSTKPush(ctx context.Context, req STKRequest) (*STKResponse, error) {
	msisdn, err := money.NormalizeKenyanMSISDN(req.MSISDN)
	if err != nil {
		return nil, err
	}
	local9 := strings.TrimPrefix(msisdn, "254")
	payload, _ := json.Marshal(map[string]any{
		"reference": req.AccountRef,
		"subscriber": map[string]any{
			"country": "KE", "currency": "KES", "msisdn": local9,
		},
		"transaction": map[string]any{
			"amount": req.AmountKES, "country": "KE", "currency": "KES", "id": req.PaymentID,
		},
	})
	endpoint := strings.TrimRight(a.cfg.BaseURL, "/") + "/merchant/v1/payments/"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if a.cfg.Token != "" {
		httpReq.Header.Set("Authorization", "Bearer "+a.cfg.Token)
	}
	resp, err := a.client.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("Airtel Money HTTP %d: %s", resp.StatusCode, string(raw))
	}
	return &STKResponse{
		Provider: "airtel_money_ke", CheckoutRequestID: "airtel_" + req.PaymentID, CustomerMessage: "Approve Airtel Money PIN",
	}, nil
}
