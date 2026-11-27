# kenya-payments

A Go library for Kenyan payments: **M-Pesa Daraja (STK, C2B, B2C, B2B, reversals), Airtel Money, card/PesaLink, KRA VAT invoices, a double-entry ledger, reconciliation and a tamper-evident audit trail**.

## Start here

**New to the library?** Read the [Getting Started guide](docs/getting-started.md). It explains the vocabulary, walks through a mock STK Push and callback, then shows a production M-Pesa configuration and HTTP mounting.

### The shortest possible example

```bash
go get github.com/kenya-payments/kenya-payments
```

```go
package main

import (
    "context"
    "fmt"
    "log"

    kp "github.com/kenya-payments/kenya-payments"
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
- **Full Daraja 2.0 & Airtel Money rails** ([`gateway/`](gateway/mpesa_endpoints.go)): OAuth token caching, STK Push + query, C2B registration/simulation, B2C, B2B, full/partial reversal, transaction status, account balance, Airtel collection/disbursement/refund/status/balance, normalized callbacks, HMAC verification, and replay deduplication.
- **Double-Entry General Ledger & Statement Reconciliation** ([`ledger/`](ledger/ledger.go), [`reconcile/`](reconcile/reconcile.go)): Strictly enforces `SUM(debits) == SUM(credits)` (`ErrUnbalancedJournal`), automated Trial Balance auditing, and settlement discrepancy detection.
- **Database-Agnostic Persistence** ([`store/`](store/store.go)): Shared host SQL DB (`kp_` prefix), Dedicated Finance DB, Split Audit DB (`store.SplitStore`), or NoSQL / In-Memory.
- **Immutable SHA-256 Financial Audit Chain & PII Redaction** ([`audit/`](audit/audit.go), [`redaction/`](redaction/redaction.go)).
- **Predefined Routes, Smart 404 Suggestions, Embedded Studio UI (`/ui/`), CLI, Go/Python/TS SDKs**.

## Using the single-import API (once you know the basics)

The module root is the public API. Import it once and use the exported functions
and the `Client` facade — no need to know the internal package layout:

```go
import kp "github.com/kenya-payments/kenya-payments"

// Stateless helpers.
phone, err := kp.NormalizePhone("0712345678") // "254712345678"
cents := kp.FromMajor(1500)                 // 150000 (M-Pesa sends whole KES)
vat, total := kp.CalculateVAT(cents, false)   // 24008, 174058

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
import `_ "github.com/kenya-payments/kenya-payments/store/sql/drivers"`.
All root types are Go aliases of the internal types, so they interoperate with
the granular packages (`gateway`, `ledger`, `store`, …) when needed. See
[`example_test.go`](example_test.go) for runnable examples.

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

## Developing on this repository

```bash
go vet ./...
go test -race -cover ./...
go build -o bin/kenya-payments ./cli

./bin/kenya-payments verify --db-dialect sqlite --db-dsn ./payments.db --tenant gck
./bin/kenya-payments serve --addr 127.0.0.1:8093 --auth-token dev-secret --db-dialect sqlite --db-dsn ./payments.db
```

## Security, performance & portability notes

- **Fail-closed webhooks**: card/Airtel webhook HMAC verification rejects requests
  when no secret is configured. M-Pesa webhooks likewise fail closed (503) unless
  `Config.MpesaWebhookSecret` is set; send `X-KP-Webhook-Token` or
  `X-KP-Webhook-Signature` (HMAC-SHA256/SHA512, compared in constant time).
  `kp.NewMemoryClient()` sets `AllowUnauthenticatedWebhooks` for local tests and
  examples only — never enable it on an Internet-facing server.
- **Bounded inputs**: all API JSON bodies and provider HTTP responses are size-limited
  (1 MiB default, configurable with `api.ServerOptions.MaxRequestBodyBytes`); errors
  echo at most 4 KiB of untrusted provider text. HTTP clients enforce TLS 1.2 minimum.
- **Mount-time middleware**: `api.MountOptions.Middleware` / `api.ServerOptions.Middleware`
  is the hook for authentication, rate limiting and request logging. Mutating endpoints
  (payments, payouts, invoices, refunds, reconciliation and `/v1/verify/run`) fail closed
  with 503 unless `Config.APIAuthToken` is set (`Authorization: Bearer <token>`), host
  middleware authenticates the request, or `AllowUnauthenticatedMutations` is explicitly
  enabled for local development (`kp.NewMemoryClient()` and the CLI do this). Webhooks
  are authenticated independently by their provider secrets.
- **Index-backed lookups**: payment lookup by checkout ID, order reference or
  idempotency key avoids full-table scans, with a scan fallback for data written by
  other processes. `go test ./store -bench BenchmarkPaymentLookup` measures the hot path.
- **No CGO**: all bundled SQL drivers are pure Go. Cross-compilation verified with
  `CGO_ENABLED=0` for linux/amd64, windows/amd64 and darwin/arm64. SQL Server and
  Oracle drivers are intentionally external; `sql.Open` now reports a missing driver
  with an actionable message instead of failing mysteriously at `Ping`.

### Examples

- `go run ./examples/go/package_import` (single-import public API)
- `go run ./examples/go/full_rails` (all M-Pesa + Airtel endpoints)
- `go run ./examples/go/shared_db_app`
- `go run ./examples/go/separate_payments_db`
- `go run ./examples/go/mpesa_stk_and_b2c`
- `go run ./examples/go/escrow_ledger_reconciliation`
- `PYTHONPATH=sdk/python python3 examples/python/quickstart.py`
- `node examples/typescript/quickstart.ts`
