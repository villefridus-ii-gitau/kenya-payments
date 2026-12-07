# kenya-payments

A Go library for Kenyan payments with M-Pesa Daraja and Airtel Money adapters, card checkout initialization, VAT calculations, a double-entry ledger, reconciliation, and a tamper-evident audit trail. Build with Go 1.27.4 or newer.

## Start here

**New to the library?** Read the [Getting Started guide](docs/getting-started.md). It explains the vocabulary, walks through a mock STK Push and callback, then shows a production M-Pesa configuration and HTTP mounting.

Before accepting live traffic, review [Deployment and operations](docs/architecture.md#deployment-and-operations) and the [provider workflows](docs/mpesa-daraja-and-rails.md#settlement-coverage).

### The shortest possible example

```bash
go get github.com/villefridus-ii-gitau/kenya-payments
```

When upgrading an existing application, update its Go imports and
`go.mod` to the organization module path shown above.

```go
package main

import (
    "context"
    "fmt"
    "log"

    kp "github.com/villefridus-ii-gitau/kenya-payments"
)

func main() {
    client, err := kp.NewMemoryClient() // zero-config mock: no real money moves
    if err != nil {
        log.Fatal(err)
    }
    defer client.Close()

    payment, err := client.STKPush(context.Background(), kp.STKPushRequest{
        TenantID: "demo", OrderReference: "ORD-1",
        Phone: "0712345678", AmountCents: 150000, // KES 1500.00
    })
    if err != nil {
        log.Fatal(err)
    }
    fmt.Println(payment.ID, payment.Status)
}
```

`NewMemoryClient()` uses an in-memory store and a mock provider. For real
M-Pesa you must supply `BaseURL`, `ConsumerKey`, `ConsumerSecret`, `ShortCode`,
`Passkey` and callback URLs — see the [configuration checklist](docs/getting-started.md#7-configure-real-m-pesa).

## Core Capabilities

- **Integer-Cent KES Math, CBK Limits & KRA VAT** ([`money/money.go`](money/money.go)): Exact minor-unit arithmetic (`int64` cents), Safaricom/CBK `KES 1`–`KES 250,000` validation, Kenya **16% VAT** vs **medical VAT-exempt** calculation, and exact basis-point marketplace split math.
- **Daraja and Airtel Money adapters** with OAuth token caching, collections, disbursements, status and balance queries, and normalized webhooks. See the [provider endpoint and settlement coverage](docs/mpesa-daraja-and-rails.md).
- **M-Pesa Hakikisha** with B2C and B2B recipient lookups and a partner-hosted C2B Paybill name lookup. See the [Hakikisha setup guide](docs/mpesa-daraja-and-rails.md#m-pesa-hakikisha).
- **Double-Entry General Ledger & Statement Reconciliation** ([`ledger/`](ledger/ledger.go), [`reconcile/`](reconcile/reconcile.go)): Strictly enforces `SUM(debits) == SUM(credits)` (`ErrUnbalancedJournal`), automated Trial Balance auditing, and settlement discrepancy detection.
- **Database-Agnostic Persistence** ([`store/`](store/store.go)): Shared host SQL DB (`kp_` prefix), Dedicated Finance DB, Split Audit DB (`store.SplitStore`), or NoSQL / In-Memory.
- **Tamper-evident SHA-256 audit chain** with [PII redaction](redaction/redaction.go).
- **Predefined Routes, Smart 404 Suggestions, Embedded Studio UI (`/ui/`), CLI, Go/Python/TS SDKs**.

## Using the single-import API (once you know the basics)

The module root is the public API. Import it once and use the exported functions
and the `Client` facade — no need to know the internal package layout:

```go
import kp "github.com/villefridus-ii-gitau/kenya-payments"

// Stateless helpers.
phone, err := kp.NormalizePhone("0712345678") // "254712345678"
cents := kp.FromMajor(1500)                 // 150000 (M-Pesa sends whole KES)
vat, total := kp.CalculateVAT(cents, false)   // 24000, 174000

// Stateful payment operations.
client, err := kp.NewMemoryClient() // zero-config; use kp.New(kp.Config{...}) for SQL
defer client.Close()
payment, err := client.STKPush(ctx, kp.STKPushRequest{
    TenantID: "demo", OrderReference: "ORD-1", Phone: phone, AmountCents: cents,
})
client.TrialBalance(ctx, "demo", "KES")
client.VerifyAuditChain(ctx, "demo")

// Full M-Pesa & Airtel rails from the same import.
client.RegisterC2BURLs(ctx, kp.C2BRegisterRequest{TenantID: "demo", ShortCode: "174379"})
client.SimulateC2B(ctx, kp.C2BSimulateRequest{TenantID: "demo", MSISDN: phone, AmountCents: cents})
client.InitiateB2B(ctx, kp.B2BRequest{TenantID: "demo", RecipientShortCode: "600000", AmountCents: cents})
client.ReversePayment(ctx, kp.ReversalRequest{TenantID: "demo", TransactionID: "RKT1"})
client.AirtelSTKPush(ctx, kp.STKPushRequest{TenantID: "demo", OrderReference: "ORD-2", Phone: phone, AmountCents: cents})
client.AirtelPayout(ctx, kp.AirtelPayoutRequest{TenantID: "demo", PayoutID: "po-1", RecipientID: "CG-1", MSISDN: phone, AmountCents: cents})
client.AirtelRefund(ctx, kp.AirtelRefundRequest{TenantID: "demo", OriginalTransactionID: "AT1", AmountCents: cents})

// One-line HTTP mounting on a host application's mux (all endpoints included).
kp.Mount(mux, client.Hub, kp.MountOptions{Prefix: "/api/payments"})
```

`NewMemoryClient` uses the in-memory adapter; for PostgreSQL/MySQL/SQLite pass
`kp.Config{Dialect: kp.DialectSQLite, DSN: "payments.db", AutoMigrate: true}` and
import `_ "github.com/villefridus-ii-gitau/kenya-payments/store/sql/drivers"`.
All root types are Go aliases of the internal types, so they interoperate with
the granular packages (`gateway`, `ledger`, `store`, …) when needed. See
[`example_test.go`](example_test.go) for runnable examples.

### Misuse hardening

The library is written for callers who will inevitably misuse it, and fails
closed with a clear error instead of panicking or silently doing the wrong
thing:

- **Nil and zero values never panic.** Nil contexts are treated as
  `context.Background()`; nil/zero clients, engines, gateways, stores,
  servers and registries return errors (`ErrNilClient`,
  `engine.ErrNotConfigured`, `gateway.ErrGatewayNotConfigured`) instead of
  dereferencing nil pointers — including in the Daraja token-refresh
  goroutine.
- **Names tolerate spelling, values do not.** Provider, rail, status,
  category, country and KYC-level spellings fold case, separators and small
  typos (`mpsea`, `M-Pesa`, `STKPush`, `settled`); unknown values are
  rejected. Money callbacks must carry a present, matching amount, receipt
  and payer phone; contradictory redeliveries to terminal operations are
  conflicts, not silent replays.
- **HTTP is strict.** Unknown or duplicate query parameters and duplicate
  JSON keys are 400s (with a "did you mean" suggestion), list endpoints are
  bounded (`?limit=` default 100, max 1000, `?offset=`; responses carry
  `limit`/`offset`/`count`), and empty collections render `[]` not `null`.
- **Configuration fails at construction.** Padded/blank credentials and
  DSNs, non-numeric shortcodes, non-HTTPS callback URLs, base URLs with
  query strings and unbounded timeouts are rejected by `payments.New`
  rather than discovered at the provider.
- **Stores validate identifiers.** Padded, control-character, non-UTF-8 or
  overlong tenant/record IDs are rejected instead of forming shadow
  records; empty-tenant lookups cannot leak other tenants' data.

### Provider, rail and status names

Gateways write different provider labels (`mpesa`, `mpesa_daraja`,
`mpesa_b2c`, `airtel_money_ke`, `card_gateway`, `bank_pesalink`). The library
matches provider families, so `kp.NormalizeProvider("M-Pesa")`,
`"mpesa_daraja"` and even the typo `"mpsea"` all resolve to `mpesa`, and
`Reconcile(ctx, tenant, provider, lines)` cannot be fooled into producing an
empty but authoritative-looking report by a misspelled provider. Unknown
provider names are rejected with a clear error. `kp.NormalizeRail` and
`kp.NormalizeStatus` apply the same case/separator/typo tolerance to rails and
statuses; unknown rails are rejected instead of silently choosing M-Pesa.
HTTP list filters (`?rail=`, `?status=`), route categories (`?category=mpse`)
and reconciliation requests use the same normalization.

Known gaps, deferred items and deliberate limitations are tracked in
[docs/REMAINING-WORK.md](docs/REMAINING-WORK.md).

## Developing on this repository

```bash
go vet ./...
go mod verify
go test -race -cover ./...
govulncheck ./...
go build -o bin/kenya-payments ./cli

./bin/kenya-payments verify --db-dialect sqlite --db-dsn ./payments.db --tenant gck
./bin/kenya-payments serve --addr 127.0.0.1:8093 --auth-token dev-secret --db-dialect sqlite --db-dsn ./payments.db
```

## Security, performance, and portability

- Financial HTTP reads and writes require authentication. Use the operator bearer token for trusted services and tenant-scoped host middleware for tenant users. Provider webhooks authenticate separately. See the [HTTP reference](docs/api-and-cli.md#how-http-requests-work).
- SQL stores reserve idempotency keys before dispatch. Uncertain outcomes keep their reservation until reconciled. Daraja B2B and reversal accounting waits for provider confirmation. [Provider workflows](docs/mpesa-daraja-and-rails.md#settlement-coverage)
- Paystack checkout and signed charge settlement are available through `CardConfig.Paystack`. Generic card adapters can keep their own settlement flow. [Card configuration](docs/mpesa-daraja-and-rails.md#paystack-checkout-and-settlement)
- Provider clients require TLS 1.2 or newer for remote connections and reject redirects. API JSON requests and provider responses have a 1 MiB default limit.
- SQL lists decode rows incrementally. Journal reference and idempotency lookups use database indexes. `go test ./store -bench BenchmarkPaymentLookup` measures payment lookup performance.
- The bundled PostgreSQL, MySQL, and SQLite drivers are pure Go. CI checks CGO-free builds on Linux, macOS, and Windows targets. SQL Server and Oracle use external drivers. See the [database support notes](docs/architecture.md).

### Examples

- `go run ./examples/go/package_import` (single-import public API)
- `go run ./examples/go/full_rails` (all M-Pesa + Airtel endpoints)
- `go run ./examples/go/shared_db_app`
- `go run ./examples/go/separate_payments_db`
- `go run ./examples/go/mpesa_stk_and_b2c`
- `go run ./examples/go/escrow_ledger_reconciliation`
- `PYTHONPATH=sdk/python python3 examples/python/quickstart.py`
- `node examples/typescript/quickstart.ts`
