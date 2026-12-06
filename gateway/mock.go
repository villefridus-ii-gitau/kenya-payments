package gateway

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/villefridus-ii-gitau/kenya-payments/money"
)

// MockGateway simulates Safaricom Daraja STK Push, B2C, C2B, B2B, reversal,
// status queries and Airtel Money collection/disbursement deterministically.
type MockGateway struct {
	mu      sync.Mutex
	counter int
}

func NewMockGateway() *MockGateway  { return &MockGateway{} }
func (m *MockGateway) Name() string { return "mock_kenya_gateway" }

func (m *MockGateway) next() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.counter++
	return m.counter
}

func (m *MockGateway) InitiateSTKPush(_ context.Context, req STKRequest) (*STKResponse, error) {
	if m == nil {
		return nil, ErrGatewayNotConfigured
	}
	n := m.next()
	return &STKResponse{
		Provider:          "mpesa",
		CheckoutRequestID: fmt.Sprintf("ws_CO_%06d_%s", n, req.PaymentID),
		MerchantRequestID: fmt.Sprintf("mr_%06d", n),
		CustomerMessage:   "Success. Request accepted for processing",
	}, nil
}

func (m *MockGateway) SendB2C(_ context.Context, req B2CRequest) (*B2CResponse, error) {
	if m == nil {
		return nil, ErrGatewayNotConfigured
	}
	n := m.next()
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

func (m *MockGateway) QuerySTKPush(_ context.Context, checkoutRequestID string) (*STKQueryResponse, error) {
	if strings.TrimSpace(checkoutRequestID) == "" {
		return nil, fmt.Errorf("checkout request ID is required")
	}
	return &STKQueryResponse{
		ResponseCode: "0", ResponseDescription: "Success", CheckoutRequestID: checkoutRequestID,
		ResultCode: 0, ResultDesc: "The service request has been processed successfully", Settled: true,
	}, nil
}

func (m *MockGateway) RegisterC2BURLs(_ context.Context, _ C2BRegisterRequest) (*C2BRegisterResponse, error) {
	if m == nil {
		return nil, ErrGatewayNotConfigured
	}
	n := m.next()
	return &C2BRegisterResponse{
		ConversationID: fmt.Sprintf("AG_C2B_%06d", n), OriginatorConversationID: fmt.Sprintf("OR_C2B_%06d", n),
		ResponseCode: "0", ResponseDescription: "Registered",
	}, nil
}

func (m *MockGateway) SimulateC2B(_ context.Context, req C2BSimulateRequest) (*C2BSimulateResponse, error) {
	if m == nil {
		return nil, ErrGatewayNotConfigured
	}
	n := m.next()
	return &C2BSimulateResponse{
		ConversationID: fmt.Sprintf("AG_C2BSIM_%06d", n), OriginatorConversationID: fmt.Sprintf("OR_C2BSIM_%06d", n),
		ResponseCode: "0", ResponseDescription: "Accepted",
	}, nil
}

func (m *MockGateway) SendB2B(_ context.Context, req B2BRequest) (*B2BResponse, error) {
	if m == nil {
		return nil, ErrGatewayNotConfigured
	}
	n := m.next()
	return &B2BResponse{
		ConversationID: fmt.Sprintf("AG_B2B_%06d", n), OriginatorConversationID: req.OriginatorConversationID,
		ResponseCode: "0", ResponseDescription: "Accepted", Status: "succeeded",
	}, nil
}

func (m *MockGateway) Reverse(_ context.Context, req ReversalRequest) (*ReversalResponse, error) {
	if strings.TrimSpace(req.TransactionID) == "" {
		return nil, fmt.Errorf("transaction ID is required")
	}
	if m == nil {
		return nil, ErrGatewayNotConfigured
	}
	n := m.next()
	return &ReversalResponse{
		ConversationID: fmt.Sprintf("AG_REV_%06d", n), OriginatorConversationID: fmt.Sprintf("OR_REV_%06d", n),
		ResponseCode: "0", ResponseDescription: "Reversal accepted", Confirmed: true,
	}, nil
}

func (m *MockGateway) TransactionStatus(_ context.Context, req TransactionStatusRequest) (*TransactionStatusResponse, error) {
	if m == nil {
		return nil, ErrGatewayNotConfigured
	}
	n := m.next()
	return &TransactionStatusResponse{
		ConversationID: fmt.Sprintf("AG_STS_%06d", n), OriginatorConversationID: fmt.Sprintf("OR_STS_%06d", n),
		ResponseCode: "0", ResponseDescription: "Status query accepted",
	}, nil
}

func (m *MockGateway) AccountBalance(_ context.Context, _ AccountBalanceRequest) (*AccountBalanceResponse, error) {
	if m == nil {
		return nil, ErrGatewayNotConfigured
	}
	n := m.next()
	return &AccountBalanceResponse{
		ConversationID: fmt.Sprintf("AG_BAL_%06d", n), OriginatorConversationID: fmt.Sprintf("OR_BAL_%06d", n),
		ResponseCode: "0", ResponseDescription: "Balance query accepted",
	}, nil
}

func (m *MockGateway) Disburse(_ context.Context, req AirtelPayoutRequest) (*AirtelPayoutResponse, error) {
	if m == nil {
		return nil, ErrGatewayNotConfigured
	}
	reference := req.PayoutID
	if reference == "" {
		reference = fmt.Sprintf("AIR-PAY-%06d", m.next())
	}
	return &AirtelPayoutResponse{TransactionID: reference, ReferenceID: reference, Status: "succeeded", AmountCents: req.AmountCents}, nil
}

func (m *MockGateway) Refund(_ context.Context, req AirtelRefundRequest) (*AirtelRefundResponse, error) {
	if m == nil {
		return nil, ErrGatewayNotConfigured
	}
	n := m.next()
	return &AirtelRefundResponse{
		TransactionID: req.OriginalTransactionID, ReferenceID: fmt.Sprintf("AIR-REF-%06d", n),
		Status: "succeeded", AmountCents: req.AmountCents,
	}, nil
}

func (m *MockGateway) QueryTransaction(_ context.Context, _, transactionID string) (*AirtelTransactionStatus, error) {
	return &AirtelTransactionStatus{TransactionID: transactionID, Status: "SUCCESSFUL", Currency: "KES"}, nil
}

func (m *MockGateway) QueryBalance(_ context.Context, msisdn string) (*AirtelBalanceResponse, error) {
	phone, err := money.NormalizeKenyanMSISDN(msisdn)
	if err != nil {
		return nil, err
	}
	return &AirtelBalanceResponse{MSISDN: phone, Currency: "KES", BalanceCents: 10000000}, nil
}

// Compile-time capability assertions.
var (
	_ STKProvider               = (*MockGateway)(nil)
	_ B2CProvider               = (*MockGateway)(nil)
	_ CardProvider              = (*MockGateway)(nil)
	_ STKQueryProvider          = (*MockGateway)(nil)
	_ C2BProvider               = (*MockGateway)(nil)
	_ B2BProvider               = (*MockGateway)(nil)
	_ MpesaReversalProvider     = (*MockGateway)(nil)
	_ TransactionStatusProvider = (*MockGateway)(nil)
	_ BalanceProvider           = (*MockGateway)(nil)
	_ DisbursementProvider      = (*MockGateway)(nil)
	_ RefundProvider            = (*MockGateway)(nil)
	_ AirtelTransactionProvider = (*MockGateway)(nil)
)

var (
	_ STKProvider               = (*MpesaDaraja)(nil)
	_ B2CProvider               = (*MpesaDaraja)(nil)
	_ STKQueryProvider          = (*MpesaDaraja)(nil)
	_ C2BProvider               = (*MpesaDaraja)(nil)
	_ B2BProvider               = (*MpesaDaraja)(nil)
	_ MpesaReversalProvider     = (*MpesaDaraja)(nil)
	_ TransactionStatusProvider = (*MpesaDaraja)(nil)
	_ BalanceProvider           = (*MpesaDaraja)(nil)
)

var (
	_ STKProvider               = (*AirtelMoney)(nil)
	_ DisbursementProvider      = (*AirtelMoney)(nil)
	_ RefundProvider            = (*AirtelMoney)(nil)
	_ AirtelTransactionProvider = (*AirtelMoney)(nil)
)
