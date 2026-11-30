package gateway

import (
	"encoding/json"
	"fmt"
	"strconv"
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
		CallbackType      string `json:"CallbackType"`
		TransactionType   string `json:"TransactionType"`
		TransID           string `json:"TransID"`
		TransTime         string `json:"TransTime"`
		TransAmount       any    `json:"TransAmount"`
		TransAmountNum    any    `json:"TransAmountNumeric"`
		BusinessShortCode string `json:"BusinessShortCode"`
		BillRefNumber     string `json:"BillRefNumber"`
		InvoiceNumber     string `json:"InvoiceNumber"`
		OrgAccountBalance any    `json:"OrgAccountBalance"`
		ThirdPartyTransID string `json:"ThirdPartyTransID"`
		MSISDN            string `json:"MSISDN"`
		FirstName         string `json:"FirstName"`
		MiddleName        string `json:"MiddleName"`
		LastName          string `json:"LastName"`
	}
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, err
	}
	amountRaw := jsonAmountString(in.TransAmount)
	if amountRaw == "" {
		amountRaw = jsonAmountString(in.TransAmountNum)
	}
	in.TransID = strings.TrimSpace(in.TransID)
	if in.TransID == "" || amountRaw == "" {
		return nil, fmt.Errorf("missing TransID/TransAmount in C2B callback")
	}
	amount, err := parseProviderAmount(amountRaw)
	if err != nil {
		return nil, fmt.Errorf("invalid C2B TransAmount: %w", err)
	}
	balance, _ := parseKESAmountToCents(jsonAmountString(in.OrgAccountBalance))
	kind := "Confirmation"
	if strings.EqualFold(strings.TrimSpace(in.CallbackType), "Validation") {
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

// AmountCents reads any reported amount and rejects conflicting aliases.
func (r *ResultCallback) AmountCents(keys ...string) (int64, bool, error) {
	if r == nil {
		return 0, false, nil
	}
	var amount int64
	present := false
	for _, key := range keys {
		raw, ok := r.ResultParameters[key]
		if !ok {
			continue
		}
		cents, err := parseProviderAmount(raw)
		if err != nil || present && amount != cents {
			return 0, true, fmt.Errorf("invalid or conflicting provider result amount")
		}
		amount, present = cents, true
	}
	return amount, present, nil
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
	if in.ResultCode == nil {
		return nil, fmt.Errorf("missing ResultCode in result callback")
	}
	code, err := jsonIntStrict(in.ResultCode)
	if err != nil {
		return nil, fmt.Errorf("invalid ResultCode in result callback: %w", err)
	}
	out := &ResultCallback{
		OriginatorConversationID: in.OriginatorConversationID,
		ConversationID:           in.ConversationID,
		TransactionID:            in.TransactionID,
		ResultCode:               code,
		ResultDesc:               in.ResultDesc,
		ResultParameters:         make(map[string]string, len(in.ResultParameters.ResultParameter)),
	}
	for _, p := range in.ResultParameters.ResultParameter {
		out.ResultParameters[p.Key] = jsonAmountString(p.Value)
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
	case "TS", "SUCCESS", "SUCCESSFUL", "COMPLETED", "PAID", "0":
		return true
	case "":
		// Some Airtel status callbacks carry only resultCode.
		switch strings.TrimSpace(a.ResultCode) {
		case "0", "00":
			return true
		}
	}
	return false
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
	id := jsonAmountString(firstNonNil(in.TransactionID, in.ID))
	if id == "" {
		return nil, fmt.Errorf("missing Airtel transaction ID")
	}
	refID := jsonAmountString(in.ReferenceID)
	resultCode := jsonAmountString(in.ResultCode)
	amountRaw := jsonAmountString(in.Amount)
	amount := int64(0)
	if amountRaw != "" {
		parsed, parseErr := parseProviderAmount(amountRaw)
		if parseErr != nil {
			return nil, fmt.Errorf("invalid Airtel amount: %w", parseErr)
		}
		amount = parsed
	}
	msisdn := in.MSISDN
	if msisdn == "" {
		msisdn = in.Subscriber.MSISDN
	}
	return &AirtelCallback{
		TransactionID: id, ReferenceID: refID,
		Status: in.Status, AmountCents: amount, Currency: defaultString(strings.TrimSpace(in.Currency), "KES"),
		MSISDN: msisdn, ResultCode: resultCode, ResultDesc: in.ResultDesc,
	}, nil
}

// jsonAmountString renders provider-supplied JSON scalars without switching
// large numbers to exponent notation, which the decimal amount parser rejects.
func jsonAmountString(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return strings.TrimSpace(x)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case json.Number:
		return x.String()
	case int64:
		return strconv.FormatInt(x, 10)
	case int:
		return strconv.Itoa(x)
	default:
		return fmt.Sprint(x)
	}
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
