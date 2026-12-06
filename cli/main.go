package main

import (
	"context"
	"crypto/subtle"
	"crypto/tls"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/villefridus-ii-gitau/kenya-payments/api"
	"github.com/villefridus-ii-gitau/kenya-payments/engine"
	"github.com/villefridus-ii-gitau/kenya-payments/payments"
	"github.com/villefridus-ii-gitau/kenya-payments/routes"
	sqlstore "github.com/villefridus-ii-gitau/kenya-payments/store/sql"
	_ "github.com/villefridus-ii-gitau/kenya-payments/store/sql/drivers"
	"github.com/villefridus-ii-gitau/kenya-payments/verify"
)

func main() {
	defer closeHubs()
	if len(os.Args) < 2 {
		printUsage()
		exitWith(1)
	}
	switch strings.ToLower(os.Args[1]) {
	case "-h", "--help", "help":
		printUsage()
		return
	case "routes":
		fs := flag.NewFlagSet("routes", flag.ExitOnError)
		cat := fs.String("category", "all", "Route category")
		parseFlags(fs, os.Args[2:])
		list, err := routes.ResolvePredefined(*cat)
		must(err)
		printJSON(list)

	case "migrate":
		fs := flag.NewFlagSet("migrate", flag.ExitOnError)
		dialect := fs.String("db-dialect", "sqlite", "SQL dialect")
		dsn := fs.String("db-dsn", "payments.db", "Database DSN")
		prefix := fs.String("table-prefix", "kp_", "Table prefix")
		schema := fs.String("db-schema", "", "Optional SQL schema")
		parseFlags(fs, os.Args[2:])
		h := openHub(*dialect, *dsn, *prefix, *schema)
		fmt.Printf("Migrated Kenya Payments tables cleanly (%s)\n", h.Store.DriverInfo())

	case "stk-push":
		fs := flag.NewFlagSet("stk-push", flag.ExitOnError)
		dialect := fs.String("db-dialect", "memory", "DB dialect")
		dsn := fs.String("db-dsn", "", "Database DSN")
		prefix := fs.String("table-prefix", "kp_", "Table prefix")
		tenant := fs.String("tenant", "default", "Tenant ID")
		phone := fs.String("phone", "", "Kenyan phone number")
		ord := fs.String("order", "ORD-1", "Order reference")
		amt := fs.Int64("amount-cents", 10000, "Amount in KES cents")
		parseFlags(fs, os.Args[2:])
		h := openHub(*dialect, *dsn, *prefix, "")
		pi, err := h.Engine.InitiateSTKPush(context.Background(), engine.STKPushRequest{
			TenantID: *tenant, OrderReference: *ord, Phone: *phone, AmountCents: *amt,
		})
		must(err)
		printJSON(pi)

	case "trial-balance":
		fs := flag.NewFlagSet("trial-balance", flag.ExitOnError)
		dialect := fs.String("db-dialect", "sqlite", "DB dialect")
		dsn := fs.String("db-dsn", "", "Database DSN")
		prefix := fs.String("table-prefix", "kp_", "Table prefix")
		tenant := fs.String("tenant", "default", "Tenant ID")
		currency := fs.String("currency", "KES", "Currency")
		parseFlags(fs, os.Args[2:])
		h := openHub(*dialect, *dsn, *prefix, "")
		tb, err := h.Ledger.GetTrialBalance(context.Background(), *tenant, *currency)
		must(err)
		printJSON(tb)
		if !tb.Balanced {
			exitWith(2)
		}

	case "verify-audit":
		fs := flag.NewFlagSet("verify-audit", flag.ExitOnError)
		dialect := fs.String("db-dialect", "sqlite", "DB dialect")
		dsn := fs.String("db-dsn", "", "Database DSN")
		prefix := fs.String("table-prefix", "kp_", "Table prefix")
		tenant := fs.String("tenant", "default", "Tenant ID")
		parseFlags(fs, os.Args[2:])
		h := openHub(*dialect, *dsn, *prefix, "")
		ver, err := h.Audit.VerifyChain(context.Background(), *tenant)
		must(err)
		printJSON(ver)
		if !ver.Valid {
			exitWith(2)
		}

	case "verify":
		fs := flag.NewFlagSet("verify", flag.ExitOnError)
		dialect := fs.String("db-dialect", "sqlite", "DB dialect")
		dsn := fs.String("db-dsn", "", "Database DSN")
		prefix := fs.String("table-prefix", "kp_", "Table prefix")
		baseURL := fs.String("base-url", "", "Optional running server URL")
		tenant := fs.String("tenant", "cli-verify", "Tenant ID")
		asJSON := fs.Bool("json", false, "Print JSON")
		parseFlags(fs, os.Args[2:])
		var h *payments.PaymentHub
		if *dsn != "" || *dialect != "sqlite" {
			h = openHubWithMigration(*dialect, *dsn, *prefix, "", false)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		var rep *verify.VerificationReport
		var err error
		if *baseURL != "" {
			rep, err = verify.NewRunner(verify.Options{BaseURL: *baseURL, Hub: h, TenantID: *tenant}).RunAll(ctx)
		} else {
			rep, err = verify.RunMock(ctx, *tenant, h, func(hub *payments.PaymentHub) http.Handler { return api.NewServer(hub) })
		}
		must(err)
		if *asJSON {
			printJSON(rep)
		} else {
			fmt.Print(rep.FormatText())
		}
		if !rep.Passed {
			exitWith(2)
		}

	case "serve":
		fs := flag.NewFlagSet("serve", flag.ExitOnError)
		addr := fs.String("addr", "127.0.0.1:8093", "HTTP listen address")
		authToken := fs.String("auth-token", "", "Require a bearer token (defaults to KP_API_AUTH_TOKEN)")
		mpesaSecret := fs.String("mpesa-webhook-secret", "", "M-Pesa webhook secret (defaults to KP_MPESA_WEBHOOK_SECRET)")
		airtelSecret := fs.String("airtel-webhook-secret", "", "Airtel webhook secret (defaults to KP_AIRTEL_WEBHOOK_SECRET)")
		cardSecret := fs.String("card-webhook-secret", "", "Card webhook secret (defaults to KP_CARD_WEBHOOK_SECRET)")
		tlsCert := fs.String("tls-cert", "", "TLS certificate file")
		tlsKey := fs.String("tls-key", "", "TLS private key file")
		dialect := fs.String("db-dialect", "sqlite", "DB dialect")
		dsn := fs.String("db-dsn", "", "Database DSN (defaults to KP_DB_DSN)")
		prefix := fs.String("table-prefix", "kp_", "Table prefix")
		schema := fs.String("db-schema", "", "Optional SQL schema")
		parseFlags(fs, os.Args[2:])
		if *authToken == "" {
			*authToken = os.Getenv("KP_API_AUTH_TOKEN")
		}
		*authToken = strings.TrimSpace(*authToken)
		if *mpesaSecret == "" {
			*mpesaSecret = os.Getenv("KP_MPESA_WEBHOOK_SECRET")
		}
		if *airtelSecret == "" {
			*airtelSecret = os.Getenv("KP_AIRTEL_WEBHOOK_SECRET")
		}
		if *cardSecret == "" {
			*cardSecret = os.Getenv("KP_CARD_WEBHOOK_SECRET")
		}
		*mpesaSecret = strings.TrimSpace(*mpesaSecret)
		*airtelSecret = strings.TrimSpace(*airtelSecret)
		*cardSecret = strings.TrimSpace(*cardSecret)
		if *dsn == "" {
			*dsn = os.Getenv("KP_DB_DSN")
		}
		listener, err := openListener(*addr, *authToken, *tlsCert, *tlsKey)
		must(err)
		defer listener.Close()
		h := openHub(*dialect, *dsn, *prefix, *schema)
		h.MpesaWebhookSecret = *mpesaSecret
		h.AirtelWebhookSecret = *airtelSecret
		h.CardSecret = *cardSecret
		opts := api.ServerOptions{}
		if *authToken != "" {
			// Provider webhooks carry their own HMAC/shared-secret
			// authentication, never the operator bearer token: exempt a
			// webhook path when its secret is configured (the handlers
			// then fail closed on bad signatures), instead of 401ing
			// every legitimate provider callback.
			webhookOpen := func(r *http.Request) bool {
				switch {
				case strings.HasPrefix(r.URL.Path, "/v1/webhooks/mpesa"):
					return *mpesaSecret != ""
				case strings.HasPrefix(r.URL.Path, "/v1/webhooks/airtel"):
					return *airtelSecret != ""
				case strings.HasPrefix(r.URL.Path, "/v1/webhooks/card"):
					return *cardSecret != ""
				default:
					return false
				}
			}
			opts.Middleware = bearerAuth(*authToken, webhookOpen)
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		must(serve(ctx, listener, api.NewServerWithOptions(h, opts), *tlsCert, *tlsKey))

	default:
		printUsage()
		exitWith(1)
	}
}

func openListener(addr, token, certFile, keyFile string) (net.Listener, error) {
	token = strings.TrimSpace(token)
	if (certFile == "") != (keyFile == "") {
		return nil, fmt.Errorf("--tls-cert and --tls-key must be supplied together")
	}
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	if !listener.Addr().(*net.TCPAddr).IP.IsLoopback() && (token == "" || certFile == "") {
		_ = listener.Close()
		return nil, fmt.Errorf("a non-loopback listener requires a bearer token and TLS")
	}
	return listener, nil
}

func serve(ctx context.Context, listener net.Listener, handler http.Handler, certFile, keyFile string) error {
	server := &http.Server{
		Handler:           handler,
		TLSConfig:         &tls.Config{MinVersion: tls.VersionTLS12},
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      45 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    32 << 10,
	}
	result := make(chan error, 1)
	go func() {
		if certFile != "" {
			result <- server.ServeTLS(listener, certFile, keyFile)
			return
		}
		result <- server.Serve(listener)
	}()
	fmt.Printf("kenya-payments mock server listening on %s\n", listener.Addr())
	select {
	case err := <-result:
		return err
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdownCtx); err != nil {
			_ = server.Close()
			return err
		}
		if err := <-result; !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	}
}

// parseFlags rejects positional arguments because Go's flag package stops at
// the first one; silently ignoring later flags made CLI misuse confusing.
func parseFlags(fs *flag.FlagSet, args []string) {
	if err := fs.Parse(args); err != nil {
		exitWith(2)
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(os.Stderr, "error: unexpected argument %q; flags must precede arguments\n", fs.Arg(0))
		exitWith(2)
	}
}

// bearerAuth protects all development server routes when a token is configured.
// webhookOpen, when provided, exempts provider webhook paths whose own
// secret is configured (those handlers authenticate signatures themselves).
func bearerAuth(token string, webhookOpen func(*http.Request) bool) func(http.Handler) http.Handler {
	wantBearer := []byte("Bearer " + token)
	wantToken := []byte(token)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if webhookOpen != nil && r.URL != nil && webhookOpen(r) {
				next.ServeHTTP(w, r)
				return
			}
			providedBearer := []byte(r.Header.Get("Authorization"))
			providedToken := []byte(r.Header.Get("X-Auth-Token"))
			if subtle.ConstantTimeCompare(providedBearer, wantBearer) == 1 ||
				subtle.ConstantTimeCompare(providedToken, wantToken) == 1 {
				next.ServeHTTP(w, api.WithAuthenticated(r))
				return
			}
			w.Header().Set("WWW-Authenticate", "Bearer")
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte("{\"error\":\"unauthorized\"}\n"))
		})
	}
}

// openHubs tracks every hub so an early exit (usage error, failed
// verification, provider error) still closes its database cleanly.
var openHubs []*payments.PaymentHub

func closeHubs() {
	for i := len(openHubs) - 1; i >= 0; i-- {
		if openHubs[i] != nil {
			_ = openHubs[i].Close()
		}
	}
	openHubs = nil
}

func exitWith(code int) {
	closeHubs()
	os.Exit(code)
}

func openHub(dialect, dsn, prefix, schema string) *payments.PaymentHub {
	return openHubWithMigration(dialect, dsn, prefix, schema, true)
}

func openHubWithMigration(dialect, dsn, prefix, schema string, migrate bool) *payments.PaymentHub {
	dialect = strings.ToLower(strings.TrimSpace(dialect))
	dsn = strings.TrimSpace(dsn)
	cfg := payments.Config{
		TablePrefix: prefix, SchemaName: schema, AutoMigrate: migrate,
		// The CLI is a loopback development tool; its serve command binds to
		// 127.0.0.1 by default.
		AllowUnauthenticatedWebhooks:  true,
		AllowUnauthenticatedMutations: true,
	}
	if dialect != "memory" {
		if dsn == "" {
			must(fmt.Errorf("--db-dsn is required when --db-dialect is %q (use --db-dialect memory for an ephemeral store)", dialect))
		}
		cfg.Dialect = sqlstore.Dialect(dialect)
		cfg.DSN = dsn
	}
	h, err := payments.New(cfg)
	must(err)
	openHubs = append(openHubs, h)
	return h
}

func printJSON(v any) {
	b, _ := json.MarshalIndent(v, "", "  ")
	fmt.Println(string(b))
}

func must(err error) {
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		exitWith(1)
	}
}

func printUsage() {
	fmt.Println(`kenya-payments — M-Pesa Daraja, Double-Entry Ledger & KRA VAT SDK CLI

Usage:
  kenya-payments routes [--category all|system|payments|invoices|payouts|ledger|reconcile|mpesa|airtel|webhooks|audit]
  kenya-payments migrate --db-dialect sqlite --db-dsn payments.db --table-prefix kp_
  kenya-payments stk-push --phone 0712345678 --order ORD-1 --amount-cents 150000
  kenya-payments trial-balance --db-dialect sqlite --db-dsn payments.db --tenant gck
  kenya-payments verify-audit --db-dialect sqlite --db-dsn payments.db --tenant gck
  kenya-payments verify [--db-dialect sqlite --db-dsn payments.db] [--base-url http://localhost:8093]
  kenya-payments serve --addr 127.0.0.1:8093 [--auth-token secret] [--db-dialect sqlite --db-dsn payments.db]`)
}
