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

// maxCallbackBytes bounds every provider callback parser. The HTTP layer
// applies the same bound, but direct library callers (the documented
// integration style) can pass arbitrarily large payloads that would be
// fully materialized into items/maps before any validation runs.
const maxCallbackBytes = 1 << 20

func checkCallbackSize(raw []byte) error {
	if len(raw) > maxCallbackBytes {
		return fmt.Errorf("callback payload exceeds %d bytes", maxCallbackBytes)
	}
	return nil
}

// ParseC2BCallback decodes both direct and Body-wrapped Daraja C2B payloads.
func ParseC2BCallback(raw []byte) (*C2BCallback, error) {
	if err := checkCallbackSize(raw); err != nil {
		return nil, err
	}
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
		Currency          string `json:"Currency"`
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
	in.TransID = strings.TrimSpace(in.TransID)
	in.TransactionType = strings.TrimSpace(in.TransactionType)
	in.TransTime = strings.TrimSpace(in.TransTime)
	in.BusinessShortCode = strings.TrimSpace(in.BusinessShortCode)
	in.BillRefNumber = strings.TrimSpace(in.BillRefNumber)
	in.InvoiceNumber = strings.TrimSpace(in.InvoiceNumber)
	in.ThirdPartyTransID = strings.TrimSpace(in.ThirdPartyTransID)
	in.MSISDN = strings.TrimSpace(in.MSISDN)
	in.FirstName = strings.TrimSpace(in.FirstName)
	in.MiddleName = strings.TrimSpace(in.MiddleName)
	in.LastName = strings.TrimSpace(in.LastName)
	amountRaw := jsonAmountString(in.TransAmount)
	amountNumericRaw := jsonAmountString(in.TransAmountNum)
	if amountRaw != "" && amountNumericRaw != "" {
		// Both aliases present: they must agree, not silently prefer one.
		a, errA := parseProviderAmount(amountRaw)
		b, errB := parseProviderAmount(amountNumericRaw)
		if errA != nil || errB != nil || a != b {
			return nil, fmt.Errorf("conflicting TransAmount/TransAmountNumeric in C2B callback")
		}
	}
	if amountRaw == "" {
		amountRaw = amountNumericRaw
	}
	if in.TransID == "" || amountRaw == "" {
		return nil, fmt.Errorf("missing TransID/TransAmount in C2B callback")
	}
	amount, err := parseProviderAmount(amountRaw)
	if err != nil {
		return nil, fmt.Errorf("invalid C2B TransAmount: %w", err)
	}
	if currency := strings.TrimSpace(in.Currency); currency != "" && !strings.EqualFold(currency, "KES") {
		return nil, fmt.Errorf("C2B callback currency %q is not KES", currency)
	}
	var balance int64
	if balanceRaw := jsonAmountString(in.OrgAccountBalance); balanceRaw != "" {
		balance, err = parseKESAmountToCents(balanceRaw)
		if err != nil {
			return nil, fmt.Errorf("invalid C2B OrgAccountBalance: %w", err)
		}
	}
	// Anything other than an explicit Validation is a Confirmation; an
	// unrecognized CallbackType must not silently settle as one.
	kind := "Confirmation"
	switch cbType := strings.TrimSpace(in.CallbackType); {
	case cbType == "" || strings.EqualFold(cbType, "Confirmation"):
	case strings.EqualFold(cbType, "Validation"):
		kind = "Validation"
	default:
		return nil, fmt.Errorf("unknown C2B CallbackType %q", in.CallbackType)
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
// Parameter keys are matched after trimming and case-folding, so a Daraja
// payload spelling "transactionamount" cannot hide the amount from the
// engine's mismatch check.
func (r *ResultCallback) AmountCents(keys ...string) (int64, bool, error) {
	if r == nil {
		return 0, false, nil
	}
	var amount int64
	present := false
	for _, key := range keys {
		raw, ok := r.paramLookup(key)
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

// paramLookup finds a parameter by trimmed, case-folded key.
func (r *ResultCallback) paramLookup(key string) (string, bool) {
	want := strings.ToLower(strings.TrimSpace(key))
	for k, v := range r.ResultParameters {
		if strings.ToLower(strings.TrimSpace(k)) == want {
			return v, true
		}
	}
	return "", false
}

// Succeeded reports whether the asynchronous result has code 0.
func (r *ResultCallback) Succeeded() bool { return r != nil && r.ResultCode == 0 }

// maxResultParameters bounds one result callback's parameter list.
const maxResultParameters = 1000

// ParseResultCallback decodes Body-wrapped and direct Daraja Result payloads.
func ParseResultCallback(raw []byte) (*ResultCallback, error) {
	if err := checkCallbackSize(raw); err != nil {
		return nil, err
	}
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
	in.ConversationID = strings.TrimSpace(in.ConversationID)
	in.TransactionID = strings.TrimSpace(in.TransactionID)
	in.OriginatorConversationID = strings.TrimSpace(in.OriginatorConversationID)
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
	if len(in.ResultParameters.ResultParameter) > maxResultParameters {
		return nil, fmt.Errorf("result callback has too many parameters")
	}
	for _, p := range in.ResultParameters.ResultParameter {
		key := strings.TrimSpace(p.Key)
		value := jsonAmountString(p.Value)
		// Duplicate keys (after trimming/case-folding) with differing
		// values are ambiguous: booking the last one would let a
		// crafted payload choose which amount gets journaled.
		for existingKey, existingValue := range out.ResultParameters {
			if strings.EqualFold(existingKey, key) && existingValue != value {
				return nil, fmt.Errorf("conflicting duplicate result parameter %q", key)
			}
		}
		out.ResultParameters[key] = value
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
	// AmountPresent reports whether the payload carried an amount at all.
	// A missing amount must not be indistinguishable from a reported zero:
	// settlement requires a present, matching amount.
	AmountPresent bool   `json:"-"`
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
	case "TS", "SUCCESS", "SUCCESSFUL", "SUCCESSFULLY", "COMPLETED", "COMPLETE", "PAID", "SETTLED", "0":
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

// Failed reports whether Airtel marked the transaction with a recognized
// failure status. Unknown statuses are neither Succeeded nor Failed:
// callers should leave the payment pending for a corrected redelivery
// instead of terminally failing it on a typo'd status word.
func (a *AirtelCallback) Failed() bool {
	if a == nil {
		return false
	}
	switch strings.ToUpper(strings.TrimSpace(a.Status)) {
	case "TF", "FAILED", "FAILURE", "FAIL", "DECLINED", "CANCELLED", "CANCELED", "EXPIRED", "ERROR", "REJECTED":
		return true
	case "":
		code := strings.TrimSpace(a.ResultCode)
		return code != "" && code != "0" && code != "00"
	}
	return false
}

// ParseAirtelCallback decodes Airtel Money payment/status callbacks.
func ParseAirtelCallback(raw []byte) (*AirtelCallback, error) {
	if err := checkCallbackSize(raw); err != nil {
		return nil, err
	}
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
	id := scalarID(firstNonNil(in.TransactionID, in.ID))
	if id == "" {
		return nil, fmt.Errorf("missing Airtel transaction ID")
	}
	refID := scalarID(in.ReferenceID)
	resultCode := scalarID(in.ResultCode)
	amountRaw := jsonAmountString(in.Amount)
	amount := int64(0)
	amountPresent := amountRaw != ""
	if amountPresent {
		parsed, parseErr := parseProviderAmount(amountRaw)
		if parseErr != nil {
			return nil, fmt.Errorf("invalid Airtel amount: %w", parseErr)
		}
		amount = parsed
	}
	msisdn := strings.TrimSpace(in.MSISDN)
	if msisdn == "" {
		msisdn = strings.TrimSpace(in.Subscriber.MSISDN)
	}
	return &AirtelCallback{
		TransactionID: id, ReferenceID: refID,
		Status: strings.TrimSpace(in.Status), AmountCents: amount, AmountPresent: amountPresent,
		Currency: defaultString(strings.TrimSpace(in.Currency), "KES"),
		MSISDN:   msisdn, ResultCode: resultCode, ResultDesc: strings.TrimSpace(in.ResultDesc),
	}, nil
}

// scalarID extracts an identifier from a provider JSON scalar. Booleans,
// objects and arrays are not identifiers: fmt.Sprint coercion used to turn
// {"transactionId":true} into the literal ID "true" and {"x":1} into
// "map[x:1]", either of which could settle an unrelated payment.
func scalarID(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return strings.TrimSpace(x)
	case float64:
		if x != x || x > 9e15 || x < -9e15 {
			return ""
		}
		return strconv.FormatFloat(x, 'f', -1, 64)
	case json.Number:
		return x.String()
	case int64:
		return strconv.FormatInt(x, 10)
	case int:
		return strconv.Itoa(x)
	default:
		return ""
	}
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
