# Getting started with kenya-payments

This guide assumes you know basic Go. It walks from a zero-config payment in
memory to a production-ready configuration. Every code block can be copied into
a `main.go` (or a test) and run.

## 1. Install

```bash
go get github.com/villefridus-ii-gitau/kenya-payments
```

Import the root package once. It contains all the public helpers, type aliases
and the `Client` facade:

```go
import kp "github.com/villefridus-ii-gitau/kenya-payments"
```

If you use SQL persistence, also import the bundled pure-Go drivers once:

```go
import _ "github.com/villefridus-ii-gitau/kenya-payments/store/sql/drivers"
```

## 2. Learn the three vocabulary words

| Word | Meaning | Example |
|---|---|---|
| **tenant** | Your customer/account namespace. Never mix tenants. | `"demo"`, `"acme-ltd"` |
| **rail** | The payment network. | `kp.RailMpesaSTK`, `kp.RailAirtelMoney`, `kp.RailCard` |
| **provider** | The company/operator behind a rail. | `mpesa`, `airtel`, `card`, `bank` |

You will also see:

- **cents** — money is always an `int64` number of KES cents. `150000` means KES 1500.00.
- **idempotency key** — a unique string you choose so that retrying a request never creates a second payment.
- **webhook / callback** — an HTTP request the provider sends later to say "this payment succeeded/failed".
- **ledger journal** — a balanced accounting entry: total debits must equal total credits.

## 3. Try a payment with no configuration

`NewMemoryClient()` is a zero-config client for learning, tests and examples. It
uses the deterministic mock provider — **no real money moves**.

```go
package main

import (
    "context"
    "fmt"
    "log"

    kp "github.com/villefridus-ii-gitau/kenya-payments"
)

func main() {
    ctx := context.Background()
    client, err := kp.NewMemoryClient()
    if err != nil {
        log.Fatal(err)
    }
    defer client.Close()

    // 0712345678 becomes the Daraja form 254712345678.
    phone, err := kp.NormalizePhone("0712345678")
    if err != nil {
        log.Fatal(err)
    }

    payment, err := client.STKPush(ctx, kp.STKPushRequest{
        TenantID:       "demo",
        OrderReference: "ORD-1",
        Phone:          phone,
        AmountCents:    150000, // KES 1500.00 — whole shillings only
        IdempotencyKey: "ord-1-attempt-1",
    })
    if err != nil {
        log.Fatal(err)
    }
    fmt.Println("payment:", payment.ID, payment.Status)
}
```

Run it:

```bash
go run .
```

Expected: `payment: pay_... pending`.

### What just happened

1. The phone number was normalized to `254712345678`.
2. The amount was checked against the KES 1–250,000 limit.
3. A payment intent was saved with status `pending`.
4. An idempotency key was recorded, so calling `STKPush` again with the same
   tenant and key returns the same payment instead of charging twice.

## 4. Settle the payment with a callback

Safaricom does not settle a payment when you call `STKPush`. It sends a webhook
later. Here is how your application handles it.

```go
callback := []byte(`{
  "Body": {"stkCallback": {
    "CheckoutRequestID": "` + payment.CheckoutRequestID + `",
    "ResultCode": 0,
    "CallbackMetadata": {"Item": [
      {"Name": "Amount", "Value": 1500},
      {"Name": "MpesaReceiptNumber", "Value": "RCPT-1"}
    ]}
  }}
}`)

settled, replayed, err := client.HandleCallback(ctx, callback)
if err != nil {
    log.Fatal(err)
}
fmt.Println("status:", settled.Status, "replayed:", replayed)
```

Expected: `status: succeeded replayed: false`.

Call `HandleCallback` a second time with the exact same body. You will get
`replayed: true` and no second ledger entry. This is replay protection.

> The callback `Amount` must match the stored payment. A mismatched or missing
> success code is rejected rather than settling the wrong amount.

## 5. Verify the accounting

```go
tb, err := client.TrialBalance(ctx, "demo", "KES")
if err != nil {
    log.Fatal(err)
}
fmt.Println("balanced:", tb.Balanced, "debits:", tb.TotalDebits)

chain, err := client.VerifyAuditChain(ctx, "demo")
if err != nil {
    log.Fatal(err)
}
fmt.Println("audit valid:", chain.Valid, "entries:", chain.EntryCount)
```

A settled payment produces a balanced journal: money leaves `mpesa_clearing`
and arrives at `merchant_revenue` (and the platform fee account, if you set
`PlatformFeeBps`).

## 6. Use pure helpers without a client

These are package-level functions; no client or configuration needed:

```go
phone, _ := kp.NormalizePhone("+254 712-345-678") // 254712345678
cents := kp.FromMajor(1500)                       // 150000
vat, total := kp.CalculateVAT(cents, false)        // 24000, 174000
fee, beneficiary := kp.SplitAmount(cents, 500)     // 7500, 142500
formatted := kp.Format(cents, "KES")               // KES 1500.00

safe := kp.Redact("call 0712345678 or jane@example.co.ke")
// call [REDACTED_PHONE] or [REDACTED_EMAIL]
```

## 7. Configure real M-Pesa

Set the Daraja environment explicitly and configure a persistent store. Migrate
the store before running the example and import the SQL drivers in your host
application. See [Deployment and operations](architecture.md#deployment-and-operations).

```go
client, err := kp.NewClient(kp.Config{
    Production: true,
    Dialect:    kp.DialectPostgres,
    DSN:        os.Getenv("KP_DB_DSN"),

    Mpesa: &kp.MpesaConfig{
        BaseURL:        "https://sandbox.safaricom.co.ke", // or the live API URL
        ConsumerKey:    os.Getenv("MPESA_CONSUMER_KEY"),
        ConsumerSecret: os.Getenv("MPESA_CONSUMER_SECRET"),
        ShortCode:      os.Getenv("MPESA_SHORT_CODE"),
        Passkey:        os.Getenv("MPESA_PASSKEY"),
        CallbackURL:    "https://myapp.example/api/payments/v1/webhooks/mpesa/stk",

        // Only needed for B2C payouts:
        InitiatorName:      os.Getenv("MPESA_INITIATOR_NAME"),
        SecurityCredential: os.Getenv("MPESA_SECURITY_CREDENTIAL"),
        B2CResultURL:       "https://myapp.example/api/payments/v1/webhooks/mpesa/b2c",
        B2CTimeoutURL:      "https://myapp.example/callbacks/mpesa/b2c-timeout",
    },

    // Required to accept M-Pesa webhooks over HTTP.
    MpesaWebhookSecret: os.Getenv("MPESA_WEBHOOK_SECRET"),

    // Operator credential. Use host middleware for tenant access.
    APIAuthToken: os.Getenv("KP_API_AUTH_TOKEN"),
})
if err != nil {
    log.Fatal(err) // invalid config fails here, not on the first payment
}
defer client.Close()
```

### Configuration checklist

| Field | Needed for | Notes |
|---|---|---|
| `BaseURL` | all M-Pesa calls | Explicit sandbox or live URL; no default |
| `ConsumerKey`, `ConsumerSecret` | OAuth | From Daraja app |
| `ShortCode` | all M-Pesa calls | Paybill/buy-goods number |
| `Passkey` | STK Push | Used to build the Daraja password |
| `CallbackURL` | STK Push | URL Daraja calls after a prompt |
| `InitiatorName`, `SecurityCredential` | B2C payouts | Daraja B2C initiator |
| `B2CResultURL`, `B2CTimeoutURL` | B2C payouts | Result and timeout callbacks |
| `MpesaWebhookSecret` | HTTP webhooks | Webhooks return 503 without it |
| `APIAuthToken` | Financial HTTP endpoints | Use `Authorization: Bearer <token>` or authenticated host middleware |

`NewMemoryClient()` sets two local-development opt-outs
(`AllowUnauthenticatedWebhooks` and `AllowUnauthenticatedMutations`) so examples
work without secrets. **Never enable those in an Internet-facing service.**

## 8. Mount the HTTP API

If you want to use the API from another language or service:

```go
mux := http.NewServeMux()
_, err = kp.Mount(mux, client.Hub, kp.MountOptions{
    Prefix:          "/api/payments",
    WebhookTenantID: "demo",
})
if err != nil {
    log.Fatal(err)
}
server := &http.Server{
    Addr:              "127.0.0.1:8093",
    Handler:           mux,
    ReadHeaderTimeout: 5 * time.Second,
    ReadTimeout:       15 * time.Second,
    WriteTimeout:      45 * time.Second,
    IdleTimeout:       60 * time.Second,
}
if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
    log.Fatal(err)
}
```

Then:

```bash
# Financial requests require the API token.
curl -X POST http://127.0.0.1:8093/api/payments/v1/payments/stk-push \
  -H "Authorization: Bearer $KP_API_AUTH_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"tenant_id":"demo","order_reference":"ORD-2","phone":"0712345678","amount_cents":10000,"idempotency_key":"stk-ORD-2"}'

# Reads require tenant_id.
curl -H "Authorization: Bearer $KP_API_AUTH_TOKEN" \
  'http://127.0.0.1:8093/api/payments/v1/payments?tenant_id=demo'

# M-Pesa webhooks require the webhook token.
curl -X POST http://127.0.0.1:8093/api/payments/v1/webhooks/mpesa/stk \
  -H "X-KP-Webhook-Token: $MPESA_WEBHOOK_SECRET" \
  -H 'Content-Type: application/json' \
  -d '{"Body":{"stkCallback":{"CheckoutRequestID":"...","ResultCode":0}}}'
```

`GET /api/payments/health` and the embedded UI at `/ui/` are read-only.
`GET /api/payments/v1/routes?category=mpesa` lists available routes; typos like
`mpse` are understood.

## 9. Common mistakes and what happens

| Mistake | Library behavior |
|---|---|
| `"M-Pesa"`, `"mpsea"` instead of `"mpesa"` | Normalized to the correct provider family |
| Unknown provider/rail/status | Clear error, not a silently wrong report |
| `"0712345678"` without normalization | Engine normalizes it for you |
| Amount `150050` cents | Rejected: provider rails use whole shillings |
| Amount below KES 1 or above KES 250,000 | Rejected with `ErrInvalidAmount` |
| Reused idempotency key | Returns the matching record or HTTP `409` for an unresolved dispatch or conflicting payment details |
| Webhook delivered twice | `replayed: true`, no second journal |
| Refunded payment settled by a late callback | Rejected; state cannot go backwards |
| Missing `tenant_id` on HTTP reads | HTTP 400 |
| Unsigned M-Pesa webhook | HTTP 503/401, never accepted |
| Empty statement passed to `Reconcile` | Error instead of a misleading report |
| Misspelled category (`mpse`) | Resolved to `mpesa` |

## 10. Where to go next

- [`docs/mpesa-daraja-and-rails.md`](mpesa-daraja-and-rails.md) — every M-Pesa/Airtel operation and webhook format.
- [`docs/ledger-and-reconciliation.md`](ledger-and-reconciliation.md) — accounting model and statement reconciliation.
- [`docs/api-and-cli.md`](api-and-cli.md) — HTTP endpoints, auth rules and CLI commands.
- [`docs/architecture.md`](architecture.md) — database topologies.
- [`docs/sdks.md`](sdks.md) — Python/TypeScript client usage.
- [`example_test.go`](../example_test.go) and [`examples/go/`](../examples/go/) — runnable code.

## Glossary

- **STK Push** — Safaricom prompts the customer's phone to approve a payment.
- **C2B** — customer pays into your paybill/buy-goods number.
- **B2C** — you disburse money to a customer.
- **B2B** — transfer between businesses.
- **Reversal** — undo a settled transaction (full or partial).
- **Reconciliation** — compare your records with the provider's settlement statement.
- **Trial balance** — check that ledger debits equal credits.
- **Audit chain** — hash-linked, tamper-evident log of financial events.
