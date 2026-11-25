// Package payments provides the unified PaymentHub orchestrator wiring stores,
// double-entry ledger, reconciler, Kenyan gateways (Daraja M-Pesa/Airtel/Card/Mock),
// and immutable financial audit logging.
package payments

import (
	"context"
	stdsql "database/sql"

	"github.com/kenya-payments/kenya-payments/audit"
	"github.com/kenya-payments/kenya-payments/engine"
	"github.com/kenya-payments/kenya-payments/gateway"
	"github.com/kenya-payments/kenya-payments/ledger"
	"github.com/kenya-payments/kenya-payments/reconcile"
	"github.com/kenya-payments/kenya-payments/store"
	"github.com/kenya-payments/kenya-payments/store/nosql"
	sqlstore "github.com/kenya-payments/kenya-payments/store/sql"
)

type Config struct {
	Store          store.Store
	SharedSQLDB    *stdsql.DB
	Dialect        sqlstore.Dialect
	DSN            string
	TablePrefix    string
	SchemaName     string
	AuditDBDialect sqlstore.Dialect
	AuditDBDSN     string
	AutoMigrate    bool

	STKProvider  gateway.STKProvider
	B2CProvider  gateway.B2CProvider
	CardProvider gateway.CardProvider
	Mpesa        *gateway.MpesaConfig
	Card         *gateway.CardConfig

	// Extended M-Pesa capabilities. Nil capabilities fall back to the mock.
	STKQueryProvider gateway.STKQueryProvider
	C2BProvider      gateway.C2BProvider
	B2BProvider      gateway.B2BProvider
	ReversalProvider gateway.MpesaReversalProvider
	StatusProvider   gateway.TransactionStatusProvider
	BalanceProvider  gateway.BalanceProvider

	// Airtel Money collection/disbursement configuration.
	Airtel               *gateway.AirtelConfig
	AirtelProvider       gateway.STKProvider
	DisbursementProvider gateway.DisbursementProvider
	RefundProvider       gateway.RefundProvider
	AirtelTxProvider     gateway.AirtelTransactionProvider

	// MpesaWebhookSecret, when set, requires every M-Pesa STK webhook to carry
	// either X-KP-Webhook-Token (shared secret) or X-KP-Webhook-Signature
	// (HMAC-SHA256/SHA512 hex, optionally sha256=/sha512= prefixed).
	MpesaWebhookSecret string
	// AirtelWebhookSecret verifies Airtel callback HMACs. When empty the
	// Airtel callback endpoint is disabled (fail closed).
	AirtelWebhookSecret string
}

type PaymentHub struct {
	Store     store.Store
	Audit     *audit.Logger
	Ledger    *ledger.Service
	Reconcile *reconcile.Service
	Engine    *engine.Engine
	// CardSecret verifies card gateway webhook HMACs. Empty disables the
	// endpoint (fail closed) rather than accepting unsigned deliveries.
	CardSecret string
	// MpesaWebhookSecret optionally authenticates M-Pesa STK webhooks.
	MpesaWebhookSecret string
	// AirtelWebhookSecret authenticates Airtel callbacks.
	AirtelWebhookSecret string
	// Airtel exposes the configured Airtel adapter for direct advanced use.
	Airtel *gateway.AirtelMoney
}

func New(cfg Config) (*PaymentHub, error) {
	st := cfg.Store
	if st == nil {
		switch {
		case cfg.SharedSQLDB != nil:
			s, err := sqlstore.NewFromStdDB(cfg.SharedSQLDB, sqlstore.Options{
				Dialect: cfg.Dialect, TablePrefix: cfg.TablePrefix, SchemaName: cfg.SchemaName,
			})
			if err != nil {
				return nil, err
			}
			st = s
		case cfg.DSN != "":
			s, err := sqlstore.Open(cfg.Dialect, cfg.DSN, sqlstore.Options{
				TablePrefix: cfg.TablePrefix, SchemaName: cfg.SchemaName,
			})
			if err != nil {
				return nil, err
			}
			st = s
		default:
			st = nosql.NewMemoryStore()
		}
	}

	if cfg.AuditDBDSN != "" {
		audD := cfg.AuditDBDialect
		if audD == "" {
			audD = cfg.Dialect
		}
		audSt, err := sqlstore.Open(audD, cfg.AuditDBDSN, sqlstore.Options{TablePrefix: "audit_"})
		if err != nil {
			_ = st.Close()
			return nil, err
		}
		st = &store.SplitStore{Primary: st, Audit: audSt}
	}

	if cfg.AutoMigrate {
		if err := st.Migrate(context.Background()); err != nil {
			_ = st.Close()
			return nil, err
		}
	}

	mock := gateway.NewMockGateway()
	stk := cfg.STKProvider
	b2c := cfg.B2CProvider
	card := cfg.CardProvider
	caps := engine.Capabilities{
		STKQuery: cfg.STKQueryProvider, C2B: cfg.C2BProvider, B2B: cfg.B2BProvider,
		Reversal: cfg.ReversalProvider, Status: cfg.StatusProvider, Balance: cfg.BalanceProvider,
		Airtel: cfg.AirtelProvider, Disbursement: cfg.DisbursementProvider,
		Refund: cfg.RefundProvider, AirtelTx: cfg.AirtelTxProvider,
	}
	var airtel *gateway.AirtelMoney
	airtelSecret := cfg.AirtelWebhookSecret
	if cfg.Airtel != nil {
		airtel = gateway.NewAirtelMoney(*cfg.Airtel)
		if caps.Airtel == nil {
			caps.Airtel = airtel
		}
		if caps.Disbursement == nil {
			caps.Disbursement = airtel
		}
		if caps.Refund == nil {
			caps.Refund = airtel
		}
		if caps.AirtelTx == nil {
			caps.AirtelTx = airtel
		}
		if airtelSecret == "" {
			airtelSecret = cfg.Airtel.WebhookSecret
		}
	}
	if cfg.Mpesa != nil && cfg.Mpesa.ConsumerKey != "" {
		mp := gateway.NewMpesaDaraja(*cfg.Mpesa)
		if stk == nil {
			stk = mp
		}
		if b2c == nil {
			b2c = mp
		}
		if caps.STKQuery == nil {
			caps.STKQuery = mp
		}
		if caps.C2B == nil {
			caps.C2B = mp
		}
		if caps.B2B == nil {
			caps.B2B = mp
		}
		if caps.Reversal == nil {
			caps.Reversal = mp
		}
		if caps.Status == nil {
			caps.Status = mp
		}
		if caps.Balance == nil {
			caps.Balance = mp
		}
	}
	var cardSecret string
	if cfg.Card != nil && cfg.Card.Endpoint != "" {
		if card == nil {
			card = gateway.NewCardGateway(*cfg.Card)
		}
		cardSecret = cfg.Card.WebhookSecret
	} else if cfg.Card != nil {
		cardSecret = cfg.Card.WebhookSecret
	}
	if stk == nil {
		stk = mock
	}
	if b2c == nil {
		b2c = mock
	}
	if card == nil {
		card = mock
	}

	aud := audit.NewLogger(st)
	led := ledger.NewService(st)
	rec := reconcile.NewService(st, aud)
	eng := engine.NewWithCapabilities(st, led, aud, stk, b2c, card, caps)
	return &PaymentHub{
		Store: st, Audit: aud, Ledger: led, Reconcile: rec, Engine: eng,
		CardSecret: cardSecret, MpesaWebhookSecret: cfg.MpesaWebhookSecret,
		AirtelWebhookSecret: airtelSecret, Airtel: airtel,
	}, nil
}

func (h *PaymentHub) Close() error {
	if h.Store != nil {
		return h.Store.Close()
	}
	return nil
}
