package engine

import "github.com/kenya-payments/kenya-payments/gateway"

// Capabilities holds optional provider interfaces. Missing capabilities fall
// back to the deterministic mock so a hub is always fully usable.
type Capabilities struct {
	STKQuery     gateway.STKQueryProvider
	C2B          gateway.C2BProvider
	B2B          gateway.B2BProvider
	Reversal     gateway.MpesaReversalProvider
	Status       gateway.TransactionStatusProvider
	Balance      gateway.BalanceProvider
	Airtel       gateway.STKProvider
	Disbursement gateway.DisbursementProvider
	Refund       gateway.RefundProvider
	AirtelTx     gateway.AirtelTransactionProvider
}
