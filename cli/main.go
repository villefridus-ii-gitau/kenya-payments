package main

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/kenya-payments/kenya-payments/api"
	"github.com/kenya-payments/kenya-payments/engine"
	"github.com/kenya-payments/kenya-payments/payments"
	"github.com/kenya-payments/kenya-payments/routes"
	sqlstore "github.com/kenya-payments/kenya-payments/store/sql"
	_ "github.com/kenya-payments/kenya-payments/store/sql/drivers"
	"github.com/kenya-payments/kenya-payments/verify"
)

func main() {
	defer closeHubs()
	if len(os.Args) < 2 {
		printUsage()
		exitWith(1)
	}
	switch os.Args[1] {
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
		h := openHub(*dialect, *dsn, *prefix, "")
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		rep, err := verify.NewRunner(verify.Options{
			BaseURL: *baseURL, Handler: api.NewServer(h), Hub: h, TenantID: *tenant,
		}).RunAll(ctx)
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
		authToken := fs.String("auth-token", "", "Require Authorization: Bearer <token> on every request")
		dialect := fs.String("db-dialect", "sqlite", "DB dialect")
		dsn := fs.String("db-dsn", "", "Database DSN")
		prefix := fs.String("table-prefix", "kp_", "Table prefix")
		schema := fs.String("db-schema", "", "Optional SQL schema")
		parseFlags(fs, os.Args[2:])
		h := openHub(*dialect, *dsn, *prefix, *schema)
		fmt.Printf("kenya-payments listening on http://localhost%s (store=%s)\n", *addr, h.Store.DriverInfo())
		opts := api.ServerOptions{}
		if *authToken != "" {
			opts.Middleware = bearerAuth(*authToken)
		}
		must(http.ListenAndServe(*addr, api.NewServerWithOptions(h, opts)))

	default:
		printUsage()
		exitWith(1)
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

// bearerAuth rejects unauthenticated requests to the development server.
// The core API deliberately performs no authentication of its own, so the CLI
// must install middleware when --auth-token is provided.
func bearerAuth(token string) func(http.Handler) http.Handler {
	wantBearer := []byte("Bearer " + token)
	wantToken := []byte(token)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			providedBearer := []byte(r.Header.Get("Authorization"))
			providedToken := []byte(r.Header.Get("X-Auth-Token"))
			if subtle.ConstantTimeCompare(providedBearer, wantBearer) == 1 ||
				subtle.ConstantTimeCompare(providedToken, wantToken) == 1 {
				next.ServeHTTP(w, r)
				return
			}
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "unauthorized", http.StatusUnauthorized)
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
	cfg := payments.Config{
		TablePrefix: prefix, SchemaName: schema, AutoMigrate: true,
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
