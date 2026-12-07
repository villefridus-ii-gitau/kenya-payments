package gateway

import "context"

// STKQueryProvider is an optional provider capability. Constructors accept
// nil for any capability they do not support; the engine falls back to the
// mock provider in that case.
type STKQueryProvider interface {
	Name() string
	QuerySTKPush(ctx context.Context, checkoutRequestID string) (*STKQueryResponse, error)
}

type C2BProvider interface {
	Name() string
	RegisterC2BURLs(ctx context.Context, req C2BRegisterRequest) (*C2BRegisterResponse, error)
	SimulateC2B(ctx context.Context, req C2BSimulateRequest) (*C2BSimulateResponse, error)
}

type B2BProvider interface {
	Name() string
	SendB2B(ctx context.Context, req B2BRequest) (*B2BResponse, error)
}

type MpesaReversalProvider interface {
	Name() string
	Reverse(ctx context.Context, req ReversalRequest) (*ReversalResponse, error)
}

type TransactionStatusProvider interface {
	Name() string
	TransactionStatus(ctx context.Context, req TransactionStatusRequest) (*TransactionStatusResponse, error)
}

type BalanceProvider interface {
	Name() string
	AccountBalance(ctx context.Context, req AccountBalanceRequest) (*AccountBalanceResponse, error)
}

type DisbursementProvider interface {
	Name() string
	Disburse(ctx context.Context, req AirtelPayoutRequest) (*AirtelPayoutResponse, error)
}

type RefundProvider interface {
	Name() string
	Refund(ctx context.Context, req AirtelRefundRequest) (*AirtelRefundResponse, error)
}

type AirtelTransactionProvider interface {
	Name() string
	QueryTransaction(ctx context.Context, msisdn, transactionID string) (*AirtelTransactionStatus, error)
	QueryBalance(ctx context.Context, msisdn string) (*AirtelBalanceResponse, error)
}
