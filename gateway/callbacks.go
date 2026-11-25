package gateway

import (
	"encoding/json"
	"fmt"
	"strings"
)

// C2BCallback is a normalized Daraja C2B validation or confirmation callback.
type C2BCallback struct {
	CallbackType      string `json:"callback_type"` // Validation or Confirmation
	TransactionType   string `json:"transaction_type"`
	TransactionID     string `json:"transaction_id"`
	TransactionTime   string `json:"transaction_time"`
	AmountCents       int64  `json:"amount_cents"`
	Currency          string `json:"currency"`
	BusinessShortCode string `json:"business_short_code"`
	BillRefNumber     string `json:"bill_ref_number"`
	InvoiceNumber     string `json:"invoice_number"`
	MSISDN            string `json:"msisdn"`
	AccountBalance    int64  `json:"account_balance_cents"`
	ThirdPartyRef     string `json:"third_party_ref"`
	FirstName         string `json:"first_name"`
	MiddleName        string `json:"middle_name"`
	LastName          string `json:"last_name"`
}

// ParseC2BCallback decodes both direct and Body-wrapped Daraja C2B payloads.
func ParseC2BCallback(raw []byte) (*C2BCallback, error) {
	var envelope struct {
		Body json.RawMessage `json:"Body"`
	}
	payload := raw
	if json.Unmarshal(raw, &envelope) == nil && len(envelope.Body) > 0 {
		payload = envelope.Body
	}
	var in struct {
		TransactionType   string `json:"TransactionType"`
		TransID           string `json:"TransID"`
		TransTime         string `json:"TransTime"`
		TransAmount       string `json:"TransAmount"`
		TransAmountNum    any    `json:"TransAmountNumeric"`
		BusinessShortCode string `json:"BusinessShortCode"`
		BillRefNumber     string `json:"BillRefNumber"`
		InvoiceNumber     string `json:"InvoiceNumber"`
		OrgAccountBalance string `json:"OrgAccountBalance"`
		ThirdPartyTransID string `json:"ThirdPartyTransID"`
		MSISDN            string `json:"MSISDN"`
		FirstName         string `json:"FirstName"`
		MiddleName        string `json:"MiddleName"`
		LastName          string `json:"LastName"`
	}
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, err
	}
	amountRaw := in.TransAmount
	if amountRaw == "" && in.TransAmountNum != nil {
		amountRaw = fmt.Sprint(in.TransAmountNum)
	}
	if in.TransID == "" && amountRaw == "" {
		return nil, fmt.Errorf("missing TransID/TransAmount in C2B callback")
	}
	amount, err := parseKESAmountToCents(amountRaw)
	if err != nil {
		return nil, fmt.Errorf("invalid C2B TransAmount: %w", err)
	}
	balance, _ := parseKESAmountToCents(in.OrgAccountBalance)
	kind := "Confirmation"
	if strings.Contains(string(payload), "Validation") {
		kind = "Validation"
	}
	return &C2BCallback{
		CallbackType: kind, TransactionType: in.TransactionType, TransactionID: in.TransID,
		TransactionTime: in.TransTime, AmountCents: amount, Currency: "KES",
		BusinessShortCode: in.BusinessShortCode, BillRefNumber: in.BillRefNumber,
		InvoiceNumber: in.InvoiceNumber, MSISDN: in.MSISDN, AccountBalance: balance,
		ThirdPartyRef: in.ThirdPartyTransID, FirstName: in.FirstName,
		MiddleName: in.MiddleName, LastName: in.LastName,
	}, nil
}

// ResultCallback is the normalized Daraja asynchronous result payload used by
// B2C, B2B, reversal, transaction-status and balance queries.
type ResultCallback struct {
	Kind                     string            `json:"kind"`
	OriginatorConversationID string            `json:"originator_conversation_id"`
	ConversationID           string            `json:"conversation_id"`
	TransactionID            string            `json:"transaction_id"`
	ResultCode               int64             `json:"result_code"`
	ResultDesc               string            `json:"result_desc"`
	ResultParameters         map[string]string `json:"result_parameters,omitempty"`
}

// Param returns one named ResultParameter value.
func (r *ResultCallback) Param(key string) string {
	if r == nil || r.ResultParameters == nil {
		return ""
	}
	return r.ResultParameters[key]
}

// Succeeded reports whether the asynchronous result has code 0.
func (r *ResultCallback) Succeeded() bool { return r != nil && r.ResultCode == 0 }

// ParseResultCallback decodes Body-wrapped and direct Daraja Result payloads.
func ParseResultCallback(raw []byte) (*ResultCallback, error) {
	var envelope struct {
		Body   json.RawMessage `json:"Body"`
		Result json.RawMessage `json:"Result"`
	}
	payload := raw
	if json.Unmarshal(raw, &envelope) == nil {
		if len(envelope.Result) > 0 {
			payload = envelope.Result
		} else if len(envelope.Body) > 0 {
			payload = envelope.Body
			var body struct {
				Result json.RawMessage `json:"Result"`
			}
			if json.Unmarshal(payload, &body) == nil && len(body.Result) > 0 {
				payload = body.Result
			}
		}
	}
	var in struct {
		OriginatorConversationID string `json:"OriginatorConversationID"`
		ConversationID           string `json:"ConversationID"`
		TransactionID            string `json:"TransactionID"`
		ResultCode               any    `json:"ResultCode"`
		ResultDesc               string `json:"ResultDesc"`
		ResultParameters         struct {
			ResultParameter []struct {
				Key   string `json:"Key"`
				Value any    `json:"Value"`
			} `json:"ResultParameter"`
		} `json:"ResultParameters"`
	}
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, err
	}
	if in.ConversationID == "" && in.TransactionID == "" && in.OriginatorConversationID == "" {
		return nil, fmt.Errorf("missing conversation identifiers in result callback")
	}
	out := &ResultCallback{
		OriginatorConversationID: in.OriginatorConversationID,
		ConversationID:           in.ConversationID,
		TransactionID:            in.TransactionID,
		ResultCode:               jsonInt(in.ResultCode),
		ResultDesc:               in.ResultDesc,
		ResultParameters:         make(map[string]string, len(in.ResultParameters.ResultParameter)),
	}
	for _, p := range in.ResultParameters.ResultParameter {
		out.ResultParameters[p.Key] = fmt.Sprint(p.Value)
	}
	return out, nil
}

// ParseB2CResult parses a B2C result callback.
func ParseB2CResult(raw []byte) (*ResultCallback, error) {
	r, err := ParseResultCallback(raw)
	if err == nil {
		r.Kind = "b2c"
	}
	return r, err
}

// ParseReversalResult parses a reversal result callback.
func ParseReversalResult(raw []byte) (*ResultCallback, error) {
	r, err := ParseResultCallback(raw)
	if err == nil {
		r.Kind = "reversal"
	}
	return r, err
}

// ParseB2BResult parses a B2B result callback.
func ParseB2BResult(raw []byte) (*ResultCallback, error) {
	r, err := ParseResultCallback(raw)
	if err == nil {
		r.Kind = "b2b"
	}
	return r, err
}

// AirtelCallback is a normalized Airtel Money transaction callback.
type AirtelCallback struct {
	TransactionID string `json:"transaction_id"`
	ReferenceID   string `json:"reference_id"`
	Status        string `json:"status"`
	AmountCents   int64  `json:"amount_cents"`
	Currency      string `json:"currency"`
	MSISDN        string `json:"msisdn"`
	ResultCode    string `json:"result_code"`
	ResultDesc    string `json:"result_desc"`
}

// Succeeded reports whether Airtel marked the transaction successful.
func (a *AirtelCallback) Succeeded() bool {
	if a == nil {
		return false
	}
	switch strings.ToUpper(strings.TrimSpace(a.Status)) {
	case "SUCCESS", "SUCCESSFUL", "COMPLETED", "PAID", "0":
		return true
	default:
		return false
	}
}

// ParseAirtelCallback decodes Airtel Money payment/status callbacks.
func ParseAirtelCallback(raw []byte) (*AirtelCallback, error) {
	var envelope struct {
		Body        json.RawMessage `json:"Body"`
		Transaction json.RawMessage `json:"transaction"`
		Data        json.RawMessage `json:"data"`
	}
	payload := raw
	if json.Unmarshal(raw, &envelope) == nil {
		switch {
		case len(envelope.Transaction) > 0:
			payload = envelope.Transaction
		case len(envelope.Data) > 0:
			payload = envelope.Data
		case len(envelope.Body) > 0:
			payload = envelope.Body
		}
	}
	var in struct {
		ID            any    `json:"id"`
		TransactionID any    `json:"transactionId"`
		ReferenceID   any    `json:"X-Reference-Id"`
		Status        string `json:"status"`
		ResultCode    any    `json:"resultCode"`
		ResultDesc    string `json:"resultDesc"`
		Amount        any    `json:"amount"`
		Currency      string `json:"currency"`
		MSISDN        string `json:"msisdn"`
		Subscriber    struct {
			MSISDN string `json:"msisdn"`
		} `json:"subscriber"`
	}
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, err
	}
	id := fmt.Sprint(firstNonNil(in.TransactionID, in.ID))
	if id == "" || id == "<nil>" {
		return nil, fmt.Errorf("missing Airtel transaction ID")
	}
	refID := ""
	if in.ReferenceID != nil {
		refID = fmt.Sprint(in.ReferenceID)
	}
	resultCode := ""
	if in.ResultCode != nil {
		resultCode = fmt.Sprint(in.ResultCode)
	}
	amountRaw := ""
	if in.Amount != nil {
		amountRaw = fmt.Sprint(in.Amount)
	}
	amount, _ := parseKESAmountToCents(amountRaw)
	msisdn := in.MSISDN
	if msisdn == "" {
		msisdn = in.Subscriber.MSISDN
	}
	return &AirtelCallback{
		TransactionID: id, ReferenceID: refID,
		Status: in.Status, AmountCents: amount, Currency: defaultString(in.Currency, "KES"),
		MSISDN: msisdn, ResultCode: resultCode, ResultDesc: in.ResultDesc,
	}, nil
}

func firstNonNil(values ...any) any {
	for _, v := range values {
		if v != nil {
			return v
		}
	}
	return nil
}

// VerifyAirtelWebhookSignature verifies an Airtel callback HMAC using the same
// constant-time, fail-closed logic as card webhooks.
func VerifyAirtelWebhookSignature(secret string, body []byte, signature string) bool {
	return VerifyCardWebhookSignature(secret, body, signature)
}
