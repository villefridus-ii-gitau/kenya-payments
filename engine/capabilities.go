package engine

import "github.com/villefridus-ii-gitau/kenya-payments/gateway"

// Capabilities holds optional provider interfaces and production settings.
type Capabilities struct {
	Production   bool
	STKQuery     gateway.STKQueryProvider
	C2B          gateway.C2BProvider
	B2B          gateway.B2BProvider
	Reversal     gateway.MpesaReversalProvider
	Status       gateway.TransactionStatusProvider
	Balance      gateway.BalanceProvider
	Hakikisha    gateway.HakikishaProvider
	Airtel       gateway.STKProvider
	Disbursement gateway.DisbursementProvider
	Refund       gateway.RefundProvider
	AirtelTx     gateway.AirtelTransactionProvider
}
