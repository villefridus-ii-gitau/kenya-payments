package main

import (
	"context"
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
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(1)
	}
	switch os.Args[1] {
	case "routes":
		fs := flag.NewFlagSet("routes", flag.ExitOnError)
		cat := fs.String("category", "all", "Route category")
		_ = fs.Parse(os.Args[2:])
		list, err := routes.ResolvePredefined(*cat)
		must(err)
		printJSON(list)

	case "migrate":
		fs := flag.NewFlagSet("migrate", flag.ExitOnError)
		dialect := fs.String("db-dialect", "sqlite", "SQL dialect")
		dsn := fs.String("db-dsn", "payments.db", "Database DSN")
		prefix := fs.String("table-prefix", "kp_", "Table prefix")
		schema := fs.String("db-schema", "", "Optional SQL schema")
		_ = fs.Parse(os.Args[2:])
		h := openHub(*dialect, *dsn, *prefix, *schema)
		defer h.Close()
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
		_ = fs.Parse(os.Args[2:])
		h := openHub(*dialect, *dsn, *prefix, "")
		defer h.Close()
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
		_ = fs.Parse(os.Args[2:])
		h := openHub(*dialect, *dsn, *prefix, "")
		defer h.Close()
		tb, err := h.Ledger.GetTrialBalance(context.Background(), *tenant, *currency)
		must(err)
		printJSON(tb)
		if !tb.Balanced {
			os.Exit(2)
		}

	case "verify-audit":
		fs := flag.NewFlagSet("verify-audit", flag.ExitOnError)
		dialect := fs.String("db-dialect", "sqlite", "DB dialect")
		dsn := fs.String("db-dsn", "", "Database DSN")
		prefix := fs.String("table-prefix", "kp_", "Table prefix")
		tenant := fs.String("tenant", "default", "Tenant ID")
		_ = fs.Parse(os.Args[2:])
		h := openHub(*dialect, *dsn, *prefix, "")
		defer h.Close()
		ver, err := h.Audit.VerifyChain(context.Background(), *tenant)
		must(err)
		printJSON(ver)
		if !ver.Valid {
			os.Exit(2)
		}

	case "verify":
		fs := flag.NewFlagSet("verify", flag.ExitOnError)
		dialect := fs.String("db-dialect", "sqlite", "DB dialect")
		dsn := fs.String("db-dsn", "", "Database DSN")
		prefix := fs.String("table-prefix", "kp_", "Table prefix")
		baseURL := fs.String("base-url", "", "Optional running server URL")
		tenant := fs.String("tenant", "cli-verify", "Tenant ID")
		asJSON := fs.Bool("json", false, "Print JSON")
		_ = fs.Parse(os.Args[2:])
		h := openHub(*dialect, *dsn, *prefix, "")
		defer h.Close()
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
			os.Exit(2)
		}

	case "serve":
		fs := flag.NewFlagSet("serve", flag.ExitOnError)
		addr := fs.String("addr", ":8093", "HTTP listen address")
		dialect := fs.String("db-dialect", "sqlite", "DB dialect")
		dsn := fs.String("db-dsn", "", "Database DSN")
		prefix := fs.String("table-prefix", "kp_", "Table prefix")
		schema := fs.String("db-schema", "", "Optional SQL schema")
		_ = fs.Parse(os.Args[2:])
		h := openHub(*dialect, *dsn, *prefix, *schema)
		defer h.Close()
		fmt.Printf("kenya-payments listening on http://localhost%s (store=%s)\n", *addr, h.Store.DriverInfo())
		must(http.ListenAndServe(*addr, api.NewServer(h)))

	default:
		printUsage()
		os.Exit(1)
	}
}

func openHub(dialect, dsn, prefix, schema string) *payments.PaymentHub {
	cfg := payments.Config{TablePrefix: prefix, SchemaName: schema, AutoMigrate: true}
	if dialect != "memory" && dsn != "" {
		cfg.Dialect = sqlstore.Dialect(dialect)
		cfg.DSN = dsn
	}
	h, err := payments.New(cfg)
	must(err)
	return h
}

func printJSON(v any) {
	b, _ := json.MarshalIndent(v, "", "  ")
	fmt.Println(string(b))
}

func must(err error) {
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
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
  kenya-payments serve --addr :8093 [--db-dialect sqlite --db-dsn payments.db]`)
}
