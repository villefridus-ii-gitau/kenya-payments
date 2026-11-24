package gateway

import (
	"context"
	"fmt"
	"sync"
)

// MockGateway simulates Safaricom Daraja STK Push, B2C Payout, and Card Checkout deterministically.
type MockGateway struct {
	mu      sync.Mutex
	counter int
}

func NewMockGateway() *MockGateway { return &MockGateway{} }
func (m *MockGateway) Name() string  { return "mock_kenya_gateway" }

func (m *MockGateway) InitiateSTKPush(_ context.Context, req STKRequest) (*STKResponse, error) {
	m.mu.Lock()
	m.counter++
	n := m.counter
	m.mu.Unlock()
	return &STKResponse{
		Provider:          "mpesa",
		CheckoutRequestID: fmt.Sprintf("ws_CO_%06d_%s", n, req.PaymentID),
		MerchantRequestID: fmt.Sprintf("mr_%06d", n),
		CustomerMessage:   "Success. Request accepted for processing",
	}, nil
}

func (m *MockGateway) SendB2C(_ context.Context, req B2CRequest) (*B2CResponse, error) {
	m.mu.Lock()
	m.counter++
	n := m.counter
	m.mu.Unlock()
	return &B2CResponse{
		Provider:                 "mpesa_b2c",
		OriginatorConversationID: req.PayoutID,
		ConversationID:           fmt.Sprintf("AG_B2C_%06d", n),
		Status:                   "succeeded",
	}, nil
}

func (m *MockGateway) InitCheckout(_ context.Context, req CardCheckoutRequest) (*CardCheckoutResponse, error) {
	return &CardCheckoutResponse{
		Provider:    "card",
		Reference:   req.Reference,
		CheckoutURL: "https://sandbox.checkout.ke/pay/" + req.Reference,
	}, nil
}
