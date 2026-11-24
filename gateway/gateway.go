// Package gateway defines pluggable Kenyan payment rail adapters
// (Safaricom M-Pesa Daraja 2.0 STK/C2B/B2C, Airtel Money, Card/Paystack, Bank PesaLink, and Mock).
package gateway

import "context"

type STKRequest struct {
	TenantID    string
	PaymentID   string
	MSISDN      string // 254XXXXXXXXX
	AmountKES   int64  // Whole KES requested on STK prompt
	AccountRef  string
	Description string
	CallbackURL string
}

type STKResponse struct {
	Provider          string `json:"provider"`
	CheckoutRequestID string `json:"checkout_request_id"`
	MerchantRequestID string `json:"merchant_request_id"`
	CustomerMessage   string `json:"customer_message"`
}

type B2CRequest struct {
	TenantID    string
	PayoutID    string
	MSISDN      string
	AmountKES   int64
	CommandID   string // SalaryPayment, BusinessPayment, PromotionPayment
	Remarks     string
	CallbackURL string
}

type B2CResponse struct {
	Provider                 string `json:"provider"`
	OriginatorConversationID string `json:"originator_conversation_id"`
	ConversationID           string `json:"conversation_id"`
	Status                   string `json:"status"`
}

type CardCheckoutRequest struct {
	TenantID    string
	PaymentID   string
	Email       string
	AmountCents int64
	Currency    string
	Reference   string
	CallbackURL string
}

type CardCheckoutResponse struct {
	Provider    string `json:"provider"`
	Reference   string `json:"reference"`
	CheckoutURL string `json:"checkout_url"`
}

type STKProvider interface {
	Name() string
	InitiateSTKPush(ctx context.Context, req STKRequest) (*STKResponse, error)
}

type B2CProvider interface {
	Name() string
	SendB2C(ctx context.Context, req B2CRequest) (*B2CResponse, error)
}

type CardProvider interface {
	Name() string
	InitCheckout(ctx context.Context, req CardCheckoutRequest) (*CardCheckoutResponse, error)
}
