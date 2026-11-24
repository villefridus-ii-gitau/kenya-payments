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
}

type PaymentHub struct {
	Store     store.Store
	Audit     *audit.Logger
	Ledger    *ledger.Service
	Reconcile *reconcile.Service
	Engine    *engine.Engine
	CardSecret string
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
	if cfg.Mpesa != nil && cfg.Mpesa.ConsumerKey != "" {
		mp := gateway.NewMpesaDaraja(*cfg.Mpesa)
		if stk == nil {
			stk = mp
		}
		if b2c == nil {
			b2c = mp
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
	eng := engine.New(st, led, aud, stk, b2c, card)
	return &PaymentHub{Store: st, Audit: aud, Ledger: led, Reconcile: rec, Engine: eng, CardSecret: cardSecret}, nil
}

func (h *PaymentHub) Close() error {
	if h.Store != nil {
		return h.Store.Close()
	}
	return nil
}
