package gateway

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"github.com/villefridus-ii-gitau/kenya-payments/money"
)

// AirtelTransactionStatus is the normalized result of an Airtel transaction query.
type AirtelTransactionStatus struct {
	TransactionID string `json:"transaction_id"`
	Status        string `json:"status"`
	AmountCents   int64  `json:"amount_cents"`
	Currency      string `json:"currency"`
	MSISDN        string `json:"msisdn"`
	ResultCode    string `json:"result_code"`
}

// QueryTransaction retrieves the state of a collection or disbursement.
func (a *AirtelMoney) QueryTransaction(ctx context.Context, msisdn, transactionID string) (*AirtelTransactionStatus, error) {
	if err := a.ready(); err != nil {
		return nil, err
	}
	ctx = ctxOrBackground(ctx)
	transactionID = strings.TrimSpace(transactionID)
	if transactionID == "" {
		return nil, fmt.Errorf("transaction ID is required")
	}
	phone, err := money.NormalizeKenyanMSISDN(msisdn)
	if err != nil {
		return nil, err
	}
	path := fmt.Sprintf("/query/v1/wallets/%s/transactions/%s", url.PathEscape(phone), url.PathEscape(transactionID))
	var out struct {
		Transaction struct {
			ID         any    `json:"id"`
			Status     string `json:"status"`
			Amount     any    `json:"amount"`
			Currency   string `json:"currency"`
			ResultCode any    `json:"resultCode"`
			MSISDN     string `json:"msisdn"`
		} `json:"transaction"`
		Status     string `json:"status"`
		Amount     any    `json:"amount"`
		Currency   string `json:"currency"`
		ResultCode any    `json:"resultCode"`
	}
	if err := a.do(ctx, "GET", path, nil, &out); err != nil {
		return nil, err
	}
	tx := out.Transaction
	id := scalarID(firstNonNil(tx.ID, transactionID))
	status := firstNonEmpty(tx.Status, out.Status)
	amountRaw := jsonAmountString(tx.Amount)
	if amountRaw == "" {
		amountRaw = jsonAmountString(out.Amount)
	}
	amount := int64(0)
	if amountRaw != "" {
		amount, err = parseKESAmountToCents(amountRaw)
		if err != nil || amount < 0 {
			return nil, fmt.Errorf("invalid Airtel transaction amount: %q", amountRaw)
		}
	}
	return &AirtelTransactionStatus{
		TransactionID: id, Status: status, AmountCents: amount,
		Currency: firstNonEmpty(tx.Currency, out.Currency, "KES"),
		MSISDN:   firstNonEmpty(tx.MSISDN, phone), ResultCode: scalarID(firstNonNil(tx.ResultCode, out.ResultCode)),
	}, nil
}

// AirtelBalanceResponse reports a subscriber wallet balance.
type AirtelBalanceResponse struct {
	MSISDN       string `json:"msisdn"`
	Currency     string `json:"currency"`
	BalanceCents int64  `json:"balance_cents"`
}

// QueryBalance reads a wallet balance from Airtel Money.
func (a *AirtelMoney) QueryBalance(ctx context.Context, msisdn string) (*AirtelBalanceResponse, error) {
	if err := a.ready(); err != nil {
		return nil, err
	}
	ctx = ctxOrBackground(ctx)
	phone, err := money.NormalizeKenyanMSISDN(msisdn)
	if err != nil {
		return nil, err
	}
	path := fmt.Sprintf("/query/v1/wallets/%s/balance", url.PathEscape(phone))
	var out struct {
		Balance     any    `json:"balance"`
		Currency    string `json:"currency"`
		BalanceInfo struct {
			Balance  any    `json:"balance"`
			Currency string `json:"currency"`
		} `json:"balanceInfo"`
	}
	if err := a.do(ctx, "GET", path, nil, &out); err != nil {
		return nil, err
	}
	raw := out.Balance
	if raw == nil {
		raw = out.BalanceInfo.Balance
	}
	if raw == nil {
		// A missing balance field is not a zero balance.
		return nil, fmt.Errorf("Airtel balance response is missing the balance field")
	}
	amount := int64(0)
	if raw != nil {
		amount, err = parseKESAmountToCents(jsonAmountString(raw))
		if err != nil {
			return nil, fmt.Errorf("invalid Airtel balance: %w", err)
		}
	}
	return &AirtelBalanceResponse{
		MSISDN: phone, Currency: firstNonEmpty(out.Currency, out.BalanceInfo.Currency, "KES"),
		BalanceCents: amount,
	}, nil
}

type AirtelRefundRequest struct {
	IdempotencyKey        string `json:"idempotency_key,omitempty"`
	ReferenceID           string `json:"-"`
	TenantID              string `json:"tenant_id"`
	OriginalTransactionID string `json:"original_transaction_id"`
	AmountCents           int64  `json:"amount_cents"`
	MSISDN                string `json:"msisdn"`
	Remarks               string `json:"remarks"`
}

type AirtelRefundResponse struct {
	TransactionID string `json:"transaction_id"`
	ReferenceID   string `json:"reference_id"`
	Status        string `json:"status"`
	AmountCents   int64  `json:"amount_cents"`
}

// Refund reverses an Airtel collection (the Airtel equivalent of a reversal).
func (a *AirtelMoney) Refund(ctx context.Context, req AirtelRefundRequest) (*AirtelRefundResponse, error) {
	if err := a.ready(); err != nil {
		return nil, err
	}
	ctx = ctxOrBackground(ctx)
	req.OriginalTransactionID = strings.TrimSpace(req.OriginalTransactionID)
	if req.OriginalTransactionID == "" {
		return nil, fmt.Errorf("original transaction ID is required")
	}
	if err := money.ValidateMpesaAmount(req.AmountCents); err != nil {
		return nil, err
	}
	ref := strings.TrimSpace(req.ReferenceID)
	if ref == "" {
		var err error
		ref, err = NewAirtelReference()
		if err != nil {
			return nil, err
		}
	}
	payload := map[string]any{
		"transaction": map[string]any{
			"originalTransactionId": req.OriginalTransactionID,
			"amount":                amountStringFromCents(req.AmountCents),
			"currency":              "KES",
			"id":                    ref,
		},
	}
	if strings.TrimSpace(req.MSISDN) != "" {
		phone, err := money.NormalizeKenyanMSISDN(req.MSISDN)
		if err != nil {
			return nil, err
		}
		payload["subscriber"] = map[string]any{"msisdn": strings.TrimPrefix(phone, "254"), "country": "KE", "currency": "KES"}
	}
	var env airtelEnvelope
	if err := a.do(ctx, "POST", "/merchant/v1/refund/", payload, &env); err != nil {
		return nil, err
	}
	if err := env.check(); err != nil {
		return nil, err
	}
	return &AirtelRefundResponse{
		TransactionID: req.OriginalTransactionID, ReferenceID: ref,
		Status: "pending", AmountCents: req.AmountCents,
	}, nil
}

// NewAirtelReference generates a stable request ID for a caller to persist
// before dispatching an Airtel operation.
func NewAirtelReference() (string, error) { return uuid4() }

// Reverse is an alias for Refund so Airtel satisfies reversal-oriented callers.
func (a *AirtelMoney) Reverse(ctx context.Context, req AirtelRefundRequest) (*AirtelRefundResponse, error) {
	if err := a.ready(); err != nil {
		return nil, err
	}
	ctx = ctxOrBackground(ctx)
	return a.Refund(ctx, req)
}

type AirtelPayoutRequest struct {
	TenantID       string `json:"tenant_id"`
	PayoutID       string `json:"payout_id"`
	RecipientID    string `json:"recipient_id"`
	IdempotencyKey string `json:"idempotency_key"`
	SourceAccount  string `json:"source_account"`
	MSISDN         string `json:"msisdn"`
	AmountCents    int64  `json:"amount_cents"`
	Remarks        string `json:"remarks"`
}

type AirtelPayoutResponse struct {
	TransactionID string `json:"transaction_id"`
	ReferenceID   string `json:"reference_id"`
	Status        string `json:"status"`
	AmountCents   int64  `json:"amount_cents"`
}

// Disburse performs an Airtel Money B2C payout.
func (a *AirtelMoney) Disburse(ctx context.Context, req AirtelPayoutRequest) (*AirtelPayoutResponse, error) {
	if err := a.ready(); err != nil {
		return nil, err
	}
	ctx = ctxOrBackground(ctx)
	phone, err := money.NormalizeKenyanMSISDN(req.MSISDN)
	if err != nil {
		return nil, err
	}
	if err := money.ValidateMpesaAmount(req.AmountCents); err != nil {
		return nil, err
	}
	reference := strings.TrimSpace(req.PayoutID)
	if reference == "" {
		reference, err = uuid4()
		if err != nil {
			return nil, err
		}
	}
	payload := map[string]any{
		"payee": map[string]any{
			"msisdn": strings.TrimPrefix(phone, "254"), "currency": "KES",
		},
		"transaction": map[string]any{
			"amount": amountStringFromCents(req.AmountCents), "id": reference,
			"currency": "KES", "description": defaultString(req.Remarks, "Payout"),
		},
	}
	var env airtelEnvelope
	if err := a.do(ctx, "POST", "/payments/v1/disbursements/", payload, &env); err != nil {
		return nil, err
	}
	if err := env.check(); err != nil {
		return nil, err
	}
	return &AirtelPayoutResponse{
		TransactionID: reference, ReferenceID: reference,
		Status: "pending", AmountCents: req.AmountCents,
	}, nil
}

// ParseCallback normalizes an Airtel callback payload.
func (a *AirtelMoney) ParseCallback(raw []byte) (*AirtelCallback, error) {
	return ParseAirtelCallback(raw)
}

// VerifyCallback validates the Airtel callback HMAC in constant time.
func (a *AirtelMoney) VerifyCallback(raw []byte, signature string) bool {
	if a == nil {
		return false
	}
	return VerifyAirtelWebhookSignature(a.cfg.WebhookSecret, raw, signature)
}
