package gateway

import (
	"context"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/villefridus-ii-gitau/kenya-payments/money"
)

const (
	CommandPayBill        = "CustomerPayBillOnline"
	CommandBuyGoods       = "CustomerBuyGoodsOnline"
	ReversalFull          = "FullReversal"
	ReversalPartial       = "PartialReversal"
	ResponseTypeCompleted = "Completed"
	ResponseTypeCancelled = "Cancelled"

	// MpesaIdentifierTill identifies a Lipa na M-Pesa or agent till number.
	MpesaIdentifierTill = "2"
	// MpesaIdentifierShortCode identifies an organization shortcode such as a Paybill.
	MpesaIdentifierShortCode = "4"
)

// STKQueryResponse is the result of the Daraja STK Push query endpoint.
type STKQueryResponse struct {
	ResponseCode        string `json:"response_code"`
	ResponseDescription string `json:"response_description"`
	MerchantRequestID   string `json:"merchant_request_id"`
	CheckoutRequestID   string `json:"checkout_request_id"`
	ResultCode          int    `json:"result_code"`
	ResultDesc          string `json:"result_desc"`
	Settled             bool   `json:"settled"`
}

// QuerySTKPush checks the state of an STK Push prompt using a freshly generated
// Lipa na M-Pesa password for the current EAT timestamp.
func (m *MpesaDaraja) QuerySTKPush(ctx context.Context, checkoutRequestID string) (*STKQueryResponse, error) {
	if err := m.ready(); err != nil {
		return nil, err
	}
	ctx = ctxOrBackground(ctx)
	checkoutRequestID = strings.TrimSpace(checkoutRequestID)
	if checkoutRequestID == "" {
		return nil, fmt.Errorf("checkout request ID is required")
	}
	token, err := m.getOAuthToken(ctx)
	if err != nil {
		return nil, err
	}
	password, timestamp := m.Password(time.Now())
	var out struct {
		ResponseCode        string `json:"ResponseCode"`
		ResponseDescription string `json:"ResponseDescription"`
		MerchantRequestID   string `json:"MerchantRequestID"`
		CheckoutRequestID   string `json:"CheckoutRequestID"`
		ResultCode          string `json:"ResultCode"`
		ResultDesc          string `json:"ResultDesc"`
	}
	if err := m.do(ctx, "/mpesa/stkpushquery/v1/query", map[string]any{
		"BusinessShortCode": m.cfg.ShortCode,
		"Password":          password,
		"Timestamp":         timestamp,
		"CheckoutRequestID": checkoutRequestID,
	}, token, &out); err != nil {
		return nil, err
	}
	if err := requireProviderAccepted(&out); err != nil {
		return nil, err
	}
	// A malformed ResultCode must error, never be read as 0 (settled):
	// the old ignored ParseInt error mapped "abc" to a settled payment.
	code64, err := jsonIntStrict(strings.TrimSpace(out.ResultCode))
	if err != nil {
		return nil, fmt.Errorf("invalid ResultCode in Daraja STK query response: %w", err)
	}
	return &STKQueryResponse{
		ResponseCode: out.ResponseCode, ResponseDescription: out.ResponseDescription,
		MerchantRequestID: out.MerchantRequestID, CheckoutRequestID: out.CheckoutRequestID,
		ResultCode: int(code64), ResultDesc: out.ResultDesc,
		Settled: code64 == 0,
	}, nil
}

type C2BRegisterRequest struct {
	TenantID        string `json:"tenant_id"`
	ShortCode       string `json:"short_code"`
	ResponseType    string `json:"response_type"` // ResponseTypeCompleted or ResponseTypeCancelled
	ConfirmationURL string `json:"confirmation_url"`
	ValidationURL   string `json:"validation_url"`
}

type C2BRegisterResponse struct {
	ConversationID           string `json:"conversation_id"`
	OriginatorConversationID string `json:"originator_conversation_id"`
	ResponseCode             string `json:"response_code"`
	ResponseDescription      string `json:"response_description"`
}

// RegisterC2BURLs registers customer-pay-bill confirmation and validation URLs.
func (m *MpesaDaraja) RegisterC2BURLs(ctx context.Context, req C2BRegisterRequest) (*C2BRegisterResponse, error) {
	if err := m.ready(); err != nil {
		return nil, err
	}
	ctx = ctxOrBackground(ctx)
	req.ShortCode = strings.TrimSpace(req.ShortCode)
	req.ConfirmationURL = strings.TrimSpace(req.ConfirmationURL)
	req.ValidationURL = strings.TrimSpace(req.ValidationURL)
	if req.ShortCode == "" || req.ConfirmationURL == "" {
		return nil, fmt.Errorf("short code and confirmation URL are required")
	}
	if err := validEndpoint(req.ConfirmationURL, "ConfirmationURL"); err != nil {
		return nil, err
	}
	if req.ValidationURL != "" {
		if err := validEndpoint(req.ValidationURL, "ValidationURL"); err != nil {
			return nil, err
		}
	}
	respType := strings.TrimSpace(req.ResponseType)
	switch {
	case respType == "" || strings.EqualFold(respType, ResponseTypeCompleted):
		respType = ResponseTypeCompleted
	case strings.EqualFold(respType, ResponseTypeCancelled):
		respType = ResponseTypeCancelled
	default:
		return nil, fmt.Errorf("invalid C2B response type %q", respType)
	}
	token, err := m.getOAuthToken(ctx)
	if err != nil {
		return nil, err
	}
	var out struct {
		ConversationID            string `json:"ConversationID"`
		OriginatorConversationID  string `json:"OriginatorConverstionID"` // Daraja spelling
		OriginatorConversationID2 string `json:"OriginatorConversationID"`
		ResponseCode              string `json:"ResponseCode"`
		ResponseDescription       string `json:"ResponseDescription"`
	}
	if err := m.do(ctx, "/mpesa/c2b/v1/registerurl", map[string]any{
		"ShortCode": req.ShortCode, "ResponseType": respType,
		"ConfirmationURL": req.ConfirmationURL, "ValidationURL": req.ValidationURL,
	}, token, &out); err != nil {
		return nil, err
	}
	if err := requireProviderAccepted(&out); err != nil {
		return nil, err
	}
	originator := out.OriginatorConversationID
	if originator == "" {
		originator = out.OriginatorConversationID2
	}
	return &C2BRegisterResponse{
		ConversationID: out.ConversationID, OriginatorConversationID: originator,
		ResponseCode: out.ResponseCode, ResponseDescription: out.ResponseDescription,
	}, nil
}

type C2BSimulateRequest struct {
	TenantID      string `json:"tenant_id"`
	ShortCode     string `json:"short_code"`
	MSISDN        string `json:"msisdn"`
	AmountCents   int64  `json:"amount_cents"`
	CommandID     string `json:"command_id"` // CommandPayBill or CommandBuyGoods
	BillRefNumber string `json:"bill_ref_number"`
}

type C2BSimulateResponse struct {
	ConversationID           string `json:"conversation_id"`
	OriginatorConversationID string `json:"originator_conversation_id"`
	ResponseCode             string `json:"response_code"`
	ResponseDescription      string `json:"response_description"`
}

// SimulateC2B injects a test C2B transaction (sandbox only).
func (m *MpesaDaraja) SimulateC2B(ctx context.Context, req C2BSimulateRequest) (*C2BSimulateResponse, error) {
	if err := m.ready(); err != nil {
		return nil, err
	}
	ctx = ctxOrBackground(ctx)
	if err := money.ValidateMpesaAmount(req.AmountCents); err != nil {
		return nil, err
	}
	if req.AmountCents%100 != 0 {
		return nil, fmt.Errorf("amount must be a whole number of shillings")
	}
	msisdn, err := money.NormalizeKenyanMSISDN(req.MSISDN)
	if err != nil {
		return nil, err
	}
	cmd := strings.TrimSpace(req.CommandID)
	if cmd == "" {
		cmd = CommandPayBill
	}
	if cmd != CommandPayBill && cmd != CommandBuyGoods {
		return nil, fmt.Errorf("invalid C2B command ID %q", cmd)
	}
	shortCode := firstNonEmpty(req.ShortCode, m.cfg.ShortCode)
	if shortCode == "" {
		return nil, fmt.Errorf("short code is required")
	}
	req.BillRefNumber = strings.TrimSpace(req.BillRefNumber)
	token, err := m.getOAuthToken(ctx)
	if err != nil {
		return nil, err
	}
	var out struct {
		ConversationID            string `json:"ConversationID"`
		OriginatorConversationID  string `json:"OriginatorConverstionID"`
		OriginatorConversationID2 string `json:"OriginatorConversationID"`
		ResponseCode              string `json:"ResponseCode"`
		ResponseDescription       string `json:"ResponseDescription"`
	}
	if err := m.do(ctx, "/mpesa/c2b/v1/simulate", map[string]any{
		"ShortCode": shortCode, "CommandID": cmd,
		"Amount": amountStringFromCents(req.AmountCents), "Msisdn": msisdn,
		"BillRefNumber": req.BillRefNumber,
	}, token, &out); err != nil {
		return nil, err
	}
	if err := requireProviderAccepted(&out); err != nil {
		return nil, err
	}
	originator := out.OriginatorConversationID
	if originator == "" {
		originator = out.OriginatorConversationID2
	}
	return &C2BSimulateResponse{
		ConversationID: out.ConversationID, OriginatorConversationID: originator,
		ResponseCode: out.ResponseCode, ResponseDescription: out.ResponseDescription,
	}, nil
}

type B2BRequest struct {
	IdempotencyKey           string `json:"idempotency_key,omitempty"`
	TenantID                 string `json:"tenant_id"`
	OriginatorConversationID string `json:"originator_conversation_id"`
	RecipientShortCode       string `json:"recipient_short_code"`
	CommandID                string `json:"command_id"`
	AmountCents              int64  `json:"amount_cents"`
	Remarks                  string `json:"remarks"`
	QueueTimeOutURL          string `json:"queue_timeout_url"`
	ResultURL                string `json:"result_url"`
	AccountReference         string `json:"account_reference,omitempty"`
	// RecipientIdentifierType defaults to "4" (organization shortcode).
	// Use "2" when RecipientShortCode is the recipient's till number.
	RecipientIdentifierType string `json:"recipient_identifier_type,omitempty"`
}

// ValidateRecipientIdentifierType checks the type before a B2B operation is reserved.
func (req B2BRequest) ValidateRecipientIdentifierType() error {
	switch req.RecipientIdentifierType {
	case "", MpesaIdentifierTill, MpesaIdentifierShortCode:
		return nil
	default:
		return fmt.Errorf("recipient_identifier_type must be 2 or 4")
	}
}

type B2BResponse struct {
	OperationID string `json:"operation_id,omitempty"`
	// Status is pending until the provider confirms success or failure.
	Status                   string `json:"status,omitempty"`
	ConversationID           string `json:"conversation_id"`
	OriginatorConversationID string `json:"originator_conversation_id"`
	ResponseCode             string `json:"response_code"`
	ResponseDescription      string `json:"response_description"`
}

// SendB2B posts a business-to-business Daraja payment.
func (m *MpesaDaraja) SendB2B(ctx context.Context, req B2BRequest) (*B2BResponse, error) {
	if err := m.ready(); err != nil {
		return nil, err
	}
	ctx = ctxOrBackground(ctx)
	req.RecipientShortCode = strings.TrimSpace(req.RecipientShortCode)
	req.OriginatorConversationID = strings.TrimSpace(req.OriginatorConversationID)
	req.AccountReference = strings.TrimSpace(req.AccountReference)
	if req.RecipientShortCode == "" || req.AmountCents <= 0 {
		return nil, fmt.Errorf("recipient short code and positive amount are required")
	}
	if err := money.ValidateMpesaAmount(req.AmountCents); err != nil {
		return nil, err
	}
	if req.AmountCents%100 != 0 {
		return nil, fmt.Errorf("amount must be a whole number of shillings")
	}
	if err := req.ValidateRecipientIdentifierType(); err != nil {
		return nil, err
	}
	commandID := strings.TrimSpace(req.CommandID)
	if commandID == "" {
		commandID = "BusinessPayment"
	}
	switch commandID {
	case "BusinessPayment", "BusinessPayBill", "BusinessBuyGoods", "DisburseFundsToBusiness":
	default:
		return nil, fmt.Errorf("invalid B2B command ID %q", req.CommandID)
	}
	timeoutURL := firstNonEmpty(req.QueueTimeOutURL, m.cfg.B2BTimeoutURL, m.cfg.B2CTimeoutURL)
	resultURL := firstNonEmpty(req.ResultURL, m.cfg.B2BResultURL, m.cfg.B2CResultURL)
	if timeoutURL != "" {
		if err := validEndpoint(timeoutURL, "QueueTimeOutURL"); err != nil {
			return nil, err
		}
	}
	if resultURL != "" {
		if err := validEndpoint(resultURL, "ResultURL"); err != nil {
			return nil, err
		}
	}
	token, err := m.getOAuthToken(ctx)
	if err != nil {
		return nil, err
	}
	var out struct {
		ConversationID           string `json:"ConversationID"`
		OriginatorConversationID string `json:"OriginatorConversationID"`
		OriginatorConverstionID  string `json:"OriginatorConverstionID"` // Daraja spelling
		ResponseCode             string `json:"ResponseCode"`
		ResponseDescription      string `json:"ResponseDescription"`
	}
	if err := m.do(ctx, "/mpesa/b2b/v1/paymentrequest", map[string]any{
		"OriginatorConversationID": req.OriginatorConversationID,
		"Initiator":                m.cfg.InitiatorName,
		"SecurityCredential":       m.cfg.SecurityCredential,
		"CommandID":                commandID,
		"SenderIdentifierType":     MpesaIdentifierShortCode,
		"RecieverIdentifierType":   defaultString(req.RecipientIdentifierType, MpesaIdentifierShortCode),
		"Amount":                   amountStringFromCents(req.AmountCents),
		"PartyA":                   m.cfg.ShortCode,
		"PartyB":                   req.RecipientShortCode,
		"AccountReference":         req.AccountReference,
		"Remarks":                  defaultString(req.Remarks, "B2B transfer"),
		"QueueTimeOutURL":          timeoutURL,
		"ResultURL":                resultURL,
		"Occasion":                 req.OriginatorConversationID,
	}, token, &out); err != nil {
		return nil, err
	}
	if err := requireProviderAccepted(&out); err != nil {
		return nil, err
	}
	return &B2BResponse{
		ConversationID: out.ConversationID, OriginatorConversationID: firstNonEmpty(out.OriginatorConversationID, out.OriginatorConverstionID),
		ResponseCode: out.ResponseCode, ResponseDescription: out.ResponseDescription, Status: "pending",
	}, nil
}

type ReversalRequest struct {
	IdempotencyKey           string `json:"idempotency_key,omitempty"`
	OriginatorConversationID string `json:"-"`
	TenantID                 string `json:"tenant_id"`
	TransactionID            string `json:"transaction_id"`
	ReversalType             string `json:"reversal_type"` // ReversalFull or ReversalPartial
	AmountCents              int64  `json:"amount_cents"`
	Remarks                  string `json:"remarks"`
	ResultURL                string `json:"result_url"`
	TimeoutURL               string `json:"timeout_url"`
}

type ReversalResponse struct {
	// Confirmed is true only for providers that complete reversals synchronously.
	Confirmed                bool   `json:"confirmed,omitempty"`
	ConversationID           string `json:"conversation_id"`
	OriginatorConversationID string `json:"originator_conversation_id"`
	ResponseCode             string `json:"response_code"`
	ResponseDescription      string `json:"response_description"`
}

// Reverse initiates a full or partial M-Pesa reversal.
func (m *MpesaDaraja) Reverse(ctx context.Context, req ReversalRequest) (*ReversalResponse, error) {
	if err := m.ready(); err != nil {
		return nil, err
	}
	ctx = ctxOrBackground(ctx)
	req.TransactionID = strings.TrimSpace(req.TransactionID)
	if req.TransactionID == "" {
		return nil, fmt.Errorf("transaction ID is required")
	}
	timeoutURL := firstNonEmpty(req.TimeoutURL, m.cfg.ReversalTimeoutURL, m.cfg.B2CTimeoutURL)
	resultURL := firstNonEmpty(req.ResultURL, m.cfg.ReversalResultURL, m.cfg.B2CResultURL)
	if timeoutURL != "" {
		if err := validEndpoint(timeoutURL, "QueueTimeOutURL"); err != nil {
			return nil, err
		}
	}
	if resultURL != "" {
		if err := validEndpoint(resultURL, "ResultURL"); err != nil {
			return nil, err
		}
	}
	revType := req.ReversalType
	if revType == "" {
		revType = ReversalFull
	}
	if revType != ReversalFull && revType != ReversalPartial {
		return nil, fmt.Errorf("invalid reversal type %q", revType)
	}
	if revType == ReversalPartial && req.AmountCents <= 0 {
		return nil, fmt.Errorf("partial reversal requires a positive amount")
	}
	token, err := m.getOAuthToken(ctx)
	if err != nil {
		return nil, err
	}
	payload := map[string]any{
		"OriginatorConversationID": defaultString(req.OriginatorConversationID, req.TransactionID+"-rev"),
		"InitiatorName":            m.cfg.InitiatorName,
		"SecurityCredential":       m.cfg.SecurityCredential,
		"CommandID":                revType,
		"TransactionID":            req.TransactionID,
		"PartyA":                   m.cfg.ShortCode,
		"Remarks":                  defaultString(req.Remarks, "Reversal"),
		"QueueTimeOutURL":          timeoutURL,
		"ResultURL":                resultURL,
		"Occasion":                 req.TransactionID,
	}
	if revType == ReversalPartial {
		payload["Amount"] = amountStringFromCents(req.AmountCents)
	}
	var out struct {
		ConversationID           string `json:"ConversationID"`
		OriginatorConversationID string `json:"OriginatorConversationID"`
		ResponseCode             string `json:"ResponseCode"`
		ResponseDescription      string `json:"ResponseDescription"`
	}
	if err := m.do(ctx, "/mpesa/reversal/v1/request", payload, token, &out); err != nil {
		return nil, err
	}
	if err := requireProviderAccepted(&out); err != nil {
		return nil, err
	}
	return &ReversalResponse{
		ConversationID: out.ConversationID, OriginatorConversationID: out.OriginatorConversationID,
		ResponseCode: out.ResponseCode, ResponseDescription: out.ResponseDescription,
	}, nil
}

type TransactionStatusRequest struct {
	TenantID               string `json:"tenant_id"`
	TransactionID          string `json:"transaction_id"`
	Remarks                string `json:"remarks"`
	ResultURL              string `json:"result_url"`
	TimeoutURL             string `json:"timeout_url"`
	OriginalConversationID string `json:"original_conversation_id,omitempty"`
}

type TransactionStatusResponse struct {
	ConversationID           string `json:"conversation_id"`
	OriginatorConversationID string `json:"originator_conversation_id"`
	ResponseCode             string `json:"response_code"`
	ResponseDescription      string `json:"response_description"`
}

// TransactionStatus queries the state of an M-Pesa transaction.
func (m *MpesaDaraja) TransactionStatus(ctx context.Context, req TransactionStatusRequest) (*TransactionStatusResponse, error) {
	if err := m.ready(); err != nil {
		return nil, err
	}
	ctx = ctxOrBackground(ctx)
	req.TransactionID = strings.TrimSpace(req.TransactionID)
	req.OriginalConversationID = strings.TrimSpace(req.OriginalConversationID)
	if req.TransactionID == "" && req.OriginalConversationID == "" {
		return nil, fmt.Errorf("transaction_id or original_conversation_id is required")
	}
	token, err := m.getOAuthToken(ctx)
	if err != nil {
		return nil, err
	}
	resultURL := firstNonEmpty(req.ResultURL, m.cfg.B2CResultURL)
	timeoutURL := firstNonEmpty(req.TimeoutURL, m.cfg.B2CTimeoutURL)
	if resultURL != "" {
		if err := validEndpoint(resultURL, "ResultURL"); err != nil {
			return nil, err
		}
	}
	if timeoutURL != "" {
		if err := validEndpoint(timeoutURL, "QueueTimeOutURL"); err != nil {
			return nil, err
		}
	}
	var out struct {
		ConversationID           string `json:"ConversationID"`
		OriginatorConversationID string `json:"OriginatorConversationID"`
		ResponseCode             string `json:"ResponseCode"`
		ResponseDescription      string `json:"ResponseDescription"`
	}
	if err := m.do(ctx, "/mpesa/transactionstatus/v1/query", map[string]any{
		"Initiator":              m.cfg.InitiatorName,
		"SecurityCredential":     m.cfg.SecurityCredential,
		"CommandID":              "TransactionStatusQuery",
		"TransactionID":          req.TransactionID,
		"OriginalConversationID": req.OriginalConversationID,
		"PartyA":                 m.cfg.ShortCode,
		"IdentifierType":         MpesaIdentifierShortCode,
		"ResultURL":              resultURL,
		"QueueTimeOutURL":        timeoutURL,
		"Remarks":                defaultString(req.Remarks, "Status query"),
		"Occasion":               firstNonEmpty(req.TransactionID, req.OriginalConversationID),
	}, token, &out); err != nil {
		return nil, err
	}
	if err := requireProviderAccepted(&out); err != nil {
		return nil, err
	}
	return &TransactionStatusResponse{
		ConversationID: out.ConversationID, OriginatorConversationID: out.OriginatorConversationID,
		ResponseCode: out.ResponseCode, ResponseDescription: out.ResponseDescription,
	}, nil
}

type AccountBalanceRequest struct {
	TenantID   string `json:"tenant_id"`
	Remarks    string `json:"remarks"`
	ResultURL  string `json:"result_url"`
	TimeoutURL string `json:"timeout_url"`
}

type AccountBalanceResponse struct {
	ConversationID           string `json:"conversation_id"`
	OriginatorConversationID string `json:"originator_conversation_id"`
	ResponseCode             string `json:"response_code"`
	ResponseDescription      string `json:"response_description"`
}

// AccountBalance queries the working account balance.
func (m *MpesaDaraja) AccountBalance(ctx context.Context, req AccountBalanceRequest) (*AccountBalanceResponse, error) {
	if err := m.ready(); err != nil {
		return nil, err
	}
	ctx = ctxOrBackground(ctx)
	resultURL := firstNonEmpty(req.ResultURL, m.cfg.B2CResultURL)
	timeoutURL := firstNonEmpty(req.TimeoutURL, m.cfg.B2CTimeoutURL)
	if resultURL != "" {
		if err := validEndpoint(resultURL, "ResultURL"); err != nil {
			return nil, err
		}
	}
	if timeoutURL != "" {
		if err := validEndpoint(timeoutURL, "QueueTimeOutURL"); err != nil {
			return nil, err
		}
	}
	token, err := m.getOAuthToken(ctx)
	if err != nil {
		return nil, err
	}
	var out struct {
		ConversationID           string `json:"ConversationID"`
		OriginatorConversationID string `json:"OriginatorConversationID"`
		ResponseCode             string `json:"ResponseCode"`
		ResponseDescription      string `json:"ResponseDescription"`
	}
	if err := m.do(ctx, "/mpesa/accountbalance/v1/query", map[string]any{
		"OriginatorConversationID": "balance-" + strconv.FormatInt(time.Now().UnixNano(), 10),
		"Initiator":                m.cfg.InitiatorName,
		"SecurityCredential":       m.cfg.SecurityCredential,
		"CommandID":                "AccountBalance",
		"PartyA":                   m.cfg.ShortCode,
		"IdentifierType":           MpesaIdentifierShortCode,
		"ResultURL":                resultURL,
		"QueueTimeOutURL":          timeoutURL,
		"Remarks":                  defaultString(req.Remarks, "Balance query"),
	}, token, &out); err != nil {
		return nil, err
	}
	if err := requireProviderAccepted(&out); err != nil {
		return nil, err
	}
	return &AccountBalanceResponse{
		ConversationID: out.ConversationID, OriginatorConversationID: out.OriginatorConversationID,
		ResponseCode: out.ResponseCode, ResponseDescription: out.ResponseDescription,
	}, nil
}

// do is the shared Daraja authenticated JSON call helper.
func (m *MpesaDaraja) do(ctx context.Context, path string, payload any, token string, out any) error {
	if err := m.ready(); err != nil {
		return err
	}
	ctx = ctxOrBackground(ctx)
	ref, err := uuid4()
	if err != nil {
		return err
	}
	return doJSON(ctx, m.client, "POST", strings.TrimRight(m.cfg.BaseURL, "/")+path, payload, map[string]string{
		"Authorization":    "Bearer " + token,
		"X-Reference-Id":   ref,
		"X-Correlation-Id": ref,
	}, out)
}

func defaultString(v, fallback string) string {
	if trimmed := strings.TrimSpace(v); trimmed != "" {
		return trimmed
	}
	return fallback
}

// requireProviderAccepted fails closed when Daraja accepts the HTTP request
// but rejects the operation in its ResponseCode field. Returning the response
// as success would book journals for operations the provider never performed.
func requireProviderAccepted(out any) error {
	v := reflect.ValueOf(out)
	if v.Kind() == reflect.Pointer {
		v = v.Elem()
	}
	if !v.IsValid() || v.Kind() != reflect.Struct {
		return fmt.Errorf("Daraja response is missing ResponseCode")
	}
	codeField := v.FieldByName("ResponseCode")
	descField := v.FieldByName("ResponseDescription")
	if !codeField.IsValid() || codeField.Kind() != reflect.String {
		return nil
	}
	code := strings.TrimSpace(codeField.String())
	if code == "" {
		// An accepted-looking HTTP 200 with no ResponseCode ({} or an
		// empty body decoded to zero values) is not acceptance.
		return fmt.Errorf("Daraja response is missing ResponseCode")
	}
	if code == "0" {
		return nil
	}
	desc := ""
	if descField.IsValid() && descField.Kind() == reflect.String {
		desc = descField.String()
	}
	return fmt.Errorf("Daraja rejected request: code=%s description=%s", code, desc)
}
