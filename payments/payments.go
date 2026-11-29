// Package payments provides the unified PaymentHub orchestrator wiring stores,
// double-entry ledger, reconciler, Kenyan gateways (Daraja M-Pesa/Airtel/Card/Mock),
// and immutable financial audit logging.
package payments

import (
	"context"
	stdsql "database/sql"
	"fmt"
	"net/url"
	"reflect"
	"strings"
	"time"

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
	// Production requires transactional persistence and configured providers.
	Production bool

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

	// MpesaWebhookSecret requires every M-Pesa webhook to carry
	// either X-KP-Webhook-Token (shared secret) or X-KP-Webhook-Signature
	// (HMAC-SHA256/SHA512 hex, optionally sha256=/sha512= prefixed).
	MpesaWebhookSecret string
	// APIAuthToken, when set, is required as `Authorization: Bearer <token>`
	// on all financial HTTP endpoints. It grants access across tenants.
	APIAuthToken string
	// AllowUnauthenticatedMutations allows both reads and writes in development.
	AllowUnauthenticatedMutations bool
	// AllowUnauthenticatedWebhooks opts out of M-Pesa webhook authentication.
	// It exists only for zero-config development (kp.NewMemoryClient); never
	// enable it on an Internet-facing deployment.
	AllowUnauthenticatedWebhooks bool
	// AirtelWebhookSecret verifies Airtel callback HMACs. When empty the
	// Airtel callback endpoint is disabled (fail closed).
	AirtelWebhookSecret string
}

type PaymentHub struct {
	Store      store.Store
	Audit      *audit.Logger
	Ledger     *ledger.Service
	Reconcile  *reconcile.Service
	Engine     *engine.Engine
	Production bool
	// CardSecret verifies card gateway webhook HMACs. Empty disables the
	// endpoint (fail closed) rather than accepting unsigned deliveries.
	CardSecret string
	// APIAuthToken guards financial HTTP endpoints. Empty means they are
	// disabled unless AllowUnauthenticatedMutations was set.
	APIAuthToken                  string
	AllowUnauthenticatedMutations bool
	// MpesaWebhookSecret authenticates every M-Pesa webhook. Empty means the
	// endpoints are disabled unless AllowUnauthenticatedWebhooks was set.
	MpesaWebhookSecret           string
	AllowUnauthenticatedWebhooks bool
	// AirtelWebhookSecret authenticates Airtel callbacks.
	AirtelWebhookSecret string
	// Airtel exposes the configured Airtel adapter for direct advanced use.
	Airtel *gateway.AirtelMoney
}

// validateGatewayConfigs fails at hub construction for misconfigured adapters
// instead of defaulting to a sandbox or failing on the first network call.
func validateGatewayConfigs(cfg Config) error {
	if cfg.Mpesa != nil {
		if err := cfg.Mpesa.Validate(); err != nil {
			return fmt.Errorf("invalid M-Pesa config: %w", err)
		}
	}
	if cfg.Airtel != nil {
		if err := cfg.Airtel.Validate(); err != nil {
			return fmt.Errorf("invalid Airtel config: %w", err)
		}
	}
	// A webhook-only Card config (just WebhookSecret) is valid; any actual
	// gateway credentials require an endpoint.
	if cfg.Card != nil && (cfg.Card.Endpoint != "" || cfg.Card.SecretKey != "") {
		if err := cfg.Card.Validate(); err != nil {
			return fmt.Errorf("invalid card config: %w", err)
		}
	}
	return nil
}

// isNil treats a typed-nil interface (for example (*MockGateway)(nil)) as
// absent. Such values otherwise survive `== nil` checks and panic on first use.
func isNil(v any) bool {
	if v == nil {
		return true
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan:
		return rv.IsNil()
	default:
		return false
	}
}

func New(cfg Config) (*PaymentHub, error) {
	if err := validateGatewayConfigs(cfg); err != nil {
		return nil, err
	}
	if cfg.Production && (cfg.AllowUnauthenticatedMutations || cfg.AllowUnauthenticatedWebhooks || cfg.AuditDBDSN != "") {
		return nil, fmt.Errorf("production requires authenticated requests and a single transactional payment and audit store")
	}
	if cfg.Production && cfg.Mpesa != nil {
		if strings.TrimSpace(cfg.MpesaWebhookSecret) == "" {
			return nil, fmt.Errorf("production M-Pesa requires MpesaWebhookSecret")
		}
		if isNil(cfg.STKProvider) {
			callback, err := url.Parse(cfg.Mpesa.CallbackURL)
			if strings.TrimSpace(cfg.Mpesa.Passkey) == "" || err != nil || callback.Scheme != "https" || callback.Hostname() == "" || callback.User != nil {
				return nil, fmt.Errorf("production M-Pesa STK requires a passkey and HTTPS callback URL")
			}
		}
	}
	st := cfg.Store
	if isNil(st) {
		st = nil
	}
	if cfg.Production {
		_, transactional := st.(store.AtomicTransactor)
		_, reservable := st.(store.OperationReserver)
		if !transactional || !reservable {
			_ = st.Close()
			return nil, fmt.Errorf("production requires a persistent store supporting transactions and operation reservations")
		}
	}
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
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		err := st.Migrate(ctx)
		cancel()
		if err != nil {
			_ = st.Close()
			return nil, err
		}
	}

	mock := gateway.NewMockGateway()
	if isNil(cfg.STKProvider) {
		cfg.STKProvider = nil
	}
	if isNil(cfg.B2CProvider) {
		cfg.B2CProvider = nil
	}
	if isNil(cfg.CardProvider) {
		cfg.CardProvider = nil
	}
	stk, b2c, card := cfg.STKProvider, cfg.B2CProvider, cfg.CardProvider
	caps := engine.Capabilities{
		Production: cfg.Production,
		STKQuery:   cfg.STKQueryProvider, C2B: cfg.C2BProvider, B2B: cfg.B2BProvider,
		Reversal: cfg.ReversalProvider, Status: cfg.StatusProvider, Balance: cfg.BalanceProvider,
		Airtel: cfg.AirtelProvider, Disbursement: cfg.DisbursementProvider,
		Refund: cfg.RefundProvider, AirtelTx: cfg.AirtelTxProvider,
	}
	// A typed-nil capability must fall back to the mock, not panic later.
	if isNil(caps.STKQuery) {
		caps.STKQuery = nil
	}
	if isNil(caps.C2B) {
		caps.C2B = nil
	}
	if isNil(caps.B2B) {
		caps.B2B = nil
	}
	if isNil(caps.Reversal) {
		caps.Reversal = nil
	}
	if isNil(caps.Status) {
		caps.Status = nil
	}
	if isNil(caps.Balance) {
		caps.Balance = nil
	}
	if isNil(caps.Airtel) {
		caps.Airtel = nil
	}
	if isNil(caps.Disbursement) {
		caps.Disbursement = nil
	}
	if isNil(caps.Refund) {
		caps.Refund = nil
	}
	if isNil(caps.AirtelTx) {
		caps.AirtelTx = nil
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
		if cfg.Production && strings.TrimSpace(airtelSecret) == "" {
			_ = st.Close()
			return nil, fmt.Errorf("production Airtel requires a webhook secret")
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
		Store: st, Audit: aud, Ledger: led, Reconcile: rec, Engine: eng, Production: cfg.Production,
		CardSecret: cardSecret, MpesaWebhookSecret: cfg.MpesaWebhookSecret,
		APIAuthToken: cfg.APIAuthToken, AllowUnauthenticatedMutations: cfg.AllowUnauthenticatedMutations,
		AllowUnauthenticatedWebhooks: cfg.AllowUnauthenticatedWebhooks,
		AirtelWebhookSecret:          airtelSecret, Airtel: airtel,
	}, nil
}

func (h *PaymentHub) Close() error {
	if h == nil {
		return nil
	}
	if h.Store != nil {
		return h.Store.Close()
	}
	return nil
}
