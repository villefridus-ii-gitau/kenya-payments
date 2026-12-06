package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/villefridus-ii-gitau/kenya-payments/money"
)

const (
	b2cHakikishaPath = "/mpesa/b2c/hakikisha/v1/hakikisha"
	b2bHakikishaPath = "/sfcverify/v1/query/info"
)

var (
	// ErrHakikishaUnavailable indicates that the lookup has not been enabled.
	ErrHakikishaUnavailable = errors.New("Hakikisha lookup is not configured")
	// ErrInvalidHakikishaIdentifier indicates an invalid organization lookup input.
	ErrInvalidHakikishaIdentifier = errors.New("a numeric identifier and identifier_type 2 or 4 are required")
)

// HakikishaProvider resolves M-Pesa recipient names before a payment is made.
type HakikishaProvider interface {
	B2CHakikisha(context.Context, B2CHakikishaRequest) (*B2CHakikishaResponse, error)
	B2BHakikisha(context.Context, B2BHakikishaRequest) (*B2BHakikishaResponse, error)
}

// B2CHakikishaRequest identifies the recipient of a potential B2C payout.
type B2CHakikishaRequest struct {
	TenantID string `json:"tenant_id"`
	Phone    string `json:"phone"`
}

// B2CHakikishaResponse preserves Safaricom's masking of the registered name.
type B2CHakikishaResponse struct {
	RequestID   string `json:"request_id"`
	FirstName   string `json:"first_name"`
	MiddleName  string `json:"middle_name,omitempty"`
	LastName    string `json:"last_name,omitempty"`
	DisplayName string `json:"display_name"`
}

// B2BHakikishaRequest identifies an organization by till or shortcode.
type B2BHakikishaRequest struct {
	TenantID       string `json:"tenant_id"`
	IdentifierType string `json:"identifier_type"`
	Identifier     string `json:"identifier"`
}

// B2BHakikishaResponse is the organization information returned by Query Org Info.
type B2BHakikishaResponse struct {
	ConversationID        string `json:"conversation_id,omitempty"`
	ResponseCode          string `json:"response_code"`
	OrganizationShortCode string `json:"organization_short_code"`
	OrganizationName      string `json:"organization_name"`
	ChargeProfileID       string `json:"charge_profile_id,omitempty"`
}

// B2CHakikisha looks up a customer's registered name for the provisioned shortcode.
func (m *MpesaDaraja) B2CHakikisha(ctx context.Context, req B2CHakikishaRequest) (*B2CHakikishaResponse, error) {
	if err := m.ready(); err != nil {
		return nil, err
	}
	ctx = ctxOrBackground(ctx)
	if !validHakikishaIdentifier(m.cfg.B2CHakikishaShortCode) {
		return nil, ErrHakikishaUnavailable
	}
	msisdn, err := money.NormalizeKenyanMSISDN(req.Phone)
	if err != nil {
		return nil, money.ErrInvalidKenyanPhone
	}
	requestID, err := uuid4()
	if err != nil {
		return nil, err
	}
	var out struct {
		Header struct {
			RequestID string      `json:"requestID"`
			Status    json.Number `json:"status"`
		} `json:"header"`
		Body struct {
			FirstName  string `json:"firstName"`
			MiddleName string `json:"middleName"`
			LastName   string `json:"lastName"`
		} `json:"body"`
	}
	if err := m.doHakikisha(ctx, b2cHakikishaPath, map[string]any{
		"header": map[string]string{"requestID": requestID, "timestamp": strconv.FormatInt(time.Now().Unix(), 10)},
		"body":   map[string]string{"msisdn": msisdn, "shortcode": m.cfg.B2CHakikishaShortCode},
	}, &out); err != nil {
		return nil, err
	}
	if out.Header.Status != "200" || out.Header.RequestID != requestID || strings.TrimSpace(out.Body.FirstName) == "" {
		return nil, hakikishaResponseError(b2cHakikishaPath, out.Header.Status.String())
	}
	return &B2CHakikishaResponse{
		RequestID: requestID, FirstName: out.Body.FirstName, MiddleName: out.Body.MiddleName, LastName: out.Body.LastName,
		DisplayName: strings.Join(strings.Fields(out.Body.FirstName+" "+out.Body.MiddleName+" "+out.Body.LastName), " "),
	}, nil
}

// B2BHakikisha looks up the organization and tariff profile for a till or shortcode.
func (m *MpesaDaraja) B2BHakikisha(ctx context.Context, req B2BHakikishaRequest) (*B2BHakikishaResponse, error) {
	if err := m.ready(); err != nil {
		return nil, err
	}
	ctx = ctxOrBackground(ctx)
	if !m.cfg.EnableB2BHakikisha {
		return nil, ErrHakikishaUnavailable
	}
	if !validHakikishaIdentifier(req.Identifier) || (req.IdentifierType != MpesaIdentifierTill && req.IdentifierType != MpesaIdentifierShortCode) {
		return nil, ErrInvalidHakikishaIdentifier
	}
	var out struct {
		ConversationID        string      `json:"ConversationID"`
		ResponseCode          json.Number `json:"ResponseCode"`
		OrganizationShortCode string      `json:"OrganizationShortCode"`
		OrganizationName      string      `json:"OrganizationName"`
		ChargeProfileID       string      `json:"ChargeProfileID"`
	}
	if err := m.doHakikisha(ctx, b2bHakikishaPath, map[string]string{
		"IdentifierType": req.IdentifierType, "Identifier": req.Identifier,
	}, &out); err != nil {
		return nil, err
	}
	// The portal's success sample uses 4000 and its result-code table lists 0.
	// Type 2 can resolve a till to a different registered organization shortcode.
	if (out.ResponseCode != "4000" && out.ResponseCode != "0") ||
		strings.TrimSpace(out.OrganizationName) == "" || !validHakikishaIdentifier(out.OrganizationShortCode) ||
		(req.IdentifierType == MpesaIdentifierShortCode && out.OrganizationShortCode != req.Identifier) {
		return nil, hakikishaResponseError(b2bHakikishaPath, out.ResponseCode.String())
	}
	return &B2BHakikishaResponse{
		ConversationID: out.ConversationID, ResponseCode: out.ResponseCode.String(),
		OrganizationShortCode: out.OrganizationShortCode, OrganizationName: out.OrganizationName, ChargeProfileID: out.ChargeProfileID,
	}, nil
}

func validHakikishaIdentifier(s string) bool {
	return len(s) > 0 && len(s) <= 12 && strings.Trim(s, "0123456789") == ""
}

func (m *MpesaDaraja) doHakikisha(ctx context.Context, path string, payload, out any) error {
	if err := m.ready(); err != nil {
		return err
	}
	ctx = ctxOrBackground(ctx)
	token, err := m.getOAuthToken(ctx)
	if err == nil {
		err = m.do(ctx, path, payload, token, out)
	}
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	// Provider error descriptions and malformed bodies can contain names,
	// phone numbers or credentials. Retain only a transport status and known codes.
	status := http.StatusBadGateway
	var code string
	var providerErr *ProviderError
	var transportErr net.Error
	switch {
	case errors.As(err, &providerErr):
		status, code = providerErr.StatusCode, providerErr.Code
	case errors.As(err, &transportErr) && transportErr.Timeout():
		status = http.StatusGatewayTimeout
	}
	return &ProviderError{Provider: "mpesa", Endpoint: path, StatusCode: status, Code: safeHakikishaErrorCode(code)}
}

func hakikishaResponseError(path, code string) error {
	return &ProviderError{
		Provider: "mpesa", Endpoint: path, StatusCode: http.StatusBadGateway,
		Code: safeHakikishaErrorCode(code), Message: "lookup did not return a verified recipient",
	}
}

func safeHakikishaErrorCode(code string) string {
	switch code {
	case "1", "400", "4001", "401", "401.001", "403", "403.001":
		return code
	default:
		return ""
	}
}
