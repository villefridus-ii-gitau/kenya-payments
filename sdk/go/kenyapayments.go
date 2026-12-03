// Package sdk provides the public Go SDK facade for Kenya Payments.
package sdk

import (
	"net/http"

	"github.com/villefridus-ii-gitau/kenya-payments/api"
	"github.com/villefridus-ii-gitau/kenya-payments/engine"
	"github.com/villefridus-ii-gitau/kenya-payments/gateway"
	"github.com/villefridus-ii-gitau/kenya-payments/ledger"
	"github.com/villefridus-ii-gitau/kenya-payments/money"
	"github.com/villefridus-ii-gitau/kenya-payments/payments"
	"github.com/villefridus-ii-gitau/kenya-payments/reconcile"
	"github.com/villefridus-ii-gitau/kenya-payments/routes"
	"github.com/villefridus-ii-gitau/kenya-payments/store"
	sqlstore "github.com/villefridus-ii-gitau/kenya-payments/store/sql"
	"github.com/villefridus-ii-gitau/kenya-payments/verify"
)

type Hub = payments.PaymentHub
type Config = payments.Config
type STKPushRequest = engine.STKPushRequest
type CardInitRequest = engine.CardInitRequest
type CreateInvoiceRequest = engine.CreateInvoiceRequest
type PayoutRequest = engine.PayoutRequest
type InvoiceLine = store.InvoiceLine
type StatementLine = reconcile.StatementLine
type RouteSpec = routes.RouteSpec
type TrialBalance = ledger.TrialBalance
type MountOptions = api.MountOptions
type VerifyReport = verify.VerificationReport
type VerificationReport = verify.VerificationReport
type PaymentIntent = store.PaymentIntent
type PaymentRail = store.PaymentRail
type PaymentStatus = store.PaymentStatus
type Filter = store.Filter
type ServerOptions = api.ServerOptions

// Extended M-Pesa and Airtel types are available from the same facade.
type (
	C2BRegisterRequest      = gateway.C2BRegisterRequest
	C2BSimulateRequest      = gateway.C2BSimulateRequest
	C2BCallback             = gateway.C2BCallback
	B2BRequest              = gateway.B2BRequest
	B2CHakikishaRequest     = gateway.B2CHakikishaRequest
	B2CHakikishaResponse    = gateway.B2CHakikishaResponse
	B2BHakikishaRequest     = gateway.B2BHakikishaRequest
	B2BHakikishaResponse    = gateway.B2BHakikishaResponse
	C2BHakikishaConfig      = api.C2BHakikishaConfig
	ReversalRequest         = gateway.ReversalRequest
	ResultCallback          = gateway.ResultCallback
	STKQueryResponse        = gateway.STKQueryResponse
	AirtelConfig            = gateway.AirtelConfig
	AirtelPayoutRequest     = gateway.AirtelPayoutRequest
	AirtelRefundRequest     = gateway.AirtelRefundRequest
	AirtelCallback          = gateway.AirtelCallback
	AirtelTransactionStatus = gateway.AirtelTransactionStatus
)

const (
	DialectPostgres  = sqlstore.DialectPostgres
	DialectMySQL     = sqlstore.DialectMySQL
	DialectSQLite    = sqlstore.DialectSQLite
	DialectSQLServer = sqlstore.DialectSQLServer
	DialectOracle    = sqlstore.DialectOracle
)

var (
	ErrInvalidAmount      = money.ErrInvalidAmount
	ErrInvalidKenyanPhone = money.ErrInvalidKenyanPhone
	ErrUnbalancedJournal  = ledger.ErrUnbalancedJournal
	ErrNotFound           = store.ErrNotFound
)

func NewHub(cfg Config) (*Hub, error) { return payments.New(cfg) }

func Mount(mux *http.ServeMux, h *Hub, opts MountOptions) (*api.Server, error) {
	return api.Mount(mux, h, opts)
}

func NewC2BHakikishaHandler(cfg C2BHakikishaConfig) (http.Handler, error) {
	return api.NewC2BHakikishaHandler(cfg)
}

func NewVerifier(opts verify.Options) *verify.Runner { return verify.NewRunner(opts) }
