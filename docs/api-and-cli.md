# CLI & HTTP REST API Reference (`kenya-payments`)

New here? Read [Getting Started](getting-started.md) first. This page is a
reference for the CLI and the HTTP API you get when you call `kp.Mount(...)`.

## How HTTP requests work

1. **Financial reads and writes** require `Authorization: Bearer <APIAuthToken>`
   or authenticated host middleware. Use `api.WithAuthenticatedTenant` with
   the tenant from the caller's identity. `api.WithAuthenticated` and the
   configured bearer token grant operator access across tenants. Unconfigured
   financial routes return `503`. The health and route catalog are public by default.
   C2B administration, B2B transfers, payouts, Hakikisha lookups, and provider
   status and balance queries require operator access.
2. Send `tenant_id` as a query parameter for financial reads and in the JSON
   body for writes. The payment refund route uses `tenant_id` in the query.
   A mismatch with a tenant-scoped identity returns `403`.
3. **Provider webhooks** authenticate independently.
   - M-Pesa: `X-KP-Webhook-Token` or `X-KP-Webhook-Signature`, using
     `Config.MpesaWebhookSecret`.
   - Airtel: `X-Airtel-Signature`, using `Config.AirtelWebhookSecret`.
   - Card: `X-Paystack-Signature` / `X-Webhook-Signature`, using the card webhook
     secret.
4. Errors include an `error` string. A conflicting idempotency key or unresolved
   dispatch returns `409`. An unresolved B2B transfer, reversal, or Airtel refund
   also returns `operation_id`. Production money-moving requests require an
   `idempotency_key` for payments, payouts, Daraja B2B and reversals, and Airtel
   refunds. B2B also accepts a stable `originator_conversation_id` as its key.
5. **List endpoints are bounded.** `GET /v1/payments`, `/v1/invoices`,
   `/v1/payouts`, `/v1/ledger/journals` and `/v1/audit` accept `?limit=`
   (default `100`, maximum `1000`) and `?offset=` (default `0`) and echo
   `limit`, `offset` and `count` in the response alongside the list. Values
   outside those ranges are `400`s. Query parameters outside each endpoint's
   allowlist, and duplicated parameters, are also `400`s (with a
   "did you mean …?" suggestion for misspelled names) rather than being
   silently ignored.

### Example

```bash
# List payments for one tenant
curl -H "Authorization: Bearer $KP_API_AUTH_TOKEN" \
  'http://127.0.0.1:8093/api/payments/v1/payments?tenant_id=demo'

# Start an STK Push (mutation)
curl -X POST http://127.0.0.1:8093/api/payments/v1/payments/stk-push \
  -H "Authorization: Bearer $KP_API_AUTH_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"tenant_id":"demo","order_reference":"ORD-1","phone":"0712345678","amount_cents":10000,"idempotency_key":"stk-ORD-1"}'
```

## CLI

- `kenya-payments routes [--category ...]` (categories: `all`, `system`, `payments`, `invoices`, `payouts`, `ledger`, `reconcile`, `mpesa`, `airtel`, `webhooks`, `audit`)
- `kenya-payments migrate --db-dialect sqlite --db-dsn payments.db --table-prefix kp_`
- `kenya-payments stk-push --phone 0712345678 --order ORD-1 --amount-cents 150000`
- `kenya-payments trial-balance --db-dialect sqlite --db-dsn payments.db --tenant gck`
- `kenya-payments verify-audit --db-dialect sqlite --db-dsn payments.db --tenant gck`
- `kenya-payments verify [--db-dialect sqlite --db-dsn payments.db]`
- `kenya-payments serve --addr 127.0.0.1:8093 [--auth-token secret] [--db-dialect sqlite --db-dsn payments.db]`

`serve` uses mock providers. It defaults to loopback and handles shutdown
signals. A non-loopback listener requires a bearer token and `--tls-cert`
plus `--tls-key`. Set `KP_API_AUTH_TOKEN` and `KP_DB_DSN` to supply secrets
to `serve` through its environment.

The `verify` command runs payment cases against an isolated in-memory mock
hub. `verify --base-url` runs read-only HTTP checks. The HTTP endpoint
`POST /v1/verify/run` is available in development mode.

## M-Pesa endpoints

| Path | Body / purpose |
|---|---|
| `POST /v1/mpesa/stk/query` | `{tenant_id, checkout_request_id}` — query and settle STK Push |
| `POST /v1/mpesa/c2b/register` | `C2BRegisterRequest` — register confirmation/validation URLs |
| `POST /v1/mpesa/c2b/simulate` | `C2BSimulateRequest` — sandbox C2B injection |
| `POST /v1/mpesa/b2b` | `B2BRequest` returns `202` and `operation_id` on provider acceptance |
| `POST /v1/mpesa/b2c/hakikisha` | `{tenant_id, phone}` returns the registered name in `display_name` using Safaricom's masking |
| `POST /v1/mpesa/b2b/hakikisha` | `{tenant_id, identifier_type, identifier}` returns `organization_name`, `organization_short_code`, and optional `charge_profile_id` |
| `POST /v1/mpesa/reversal` | `ReversalRequest` returns `202` and `pending_reversal_id` on provider acceptance |
| `GET /v1/provider-operations` | Read an operation using `tenant_id` and `operation_id` |
| `POST /v1/mpesa/transaction-status` | `TransactionStatusRequest` supports `transaction_id` or `original_conversation_id` |
| `POST /v1/mpesa/account-balance` | `AccountBalanceRequest` |
| `POST /v1/webhooks/mpesa/c2b` | Daraja C2B confirmation callback |
| `POST /v1/webhooks/mpesa/b2c` | Daraja B2C result callback |
| `POST /v1/webhooks/mpesa/b2b` | Daraja B2B result callback |
| `POST /v1/webhooks/mpesa/reversal` | Daraja reversal result callback |

Outbound Hakikisha requires operator authentication in every mode. Invalid
phone numbers and identifiers return `422`. Disabled lookups return `503`.
Upstream failures and unverified results return `502`. Provider timeouts
return `504`.
Mount the separate C2B token and lookup handler using the
[Hakikisha setup guide](mpesa-daraja-and-rails.md#host-c2b-paybill-name-lookup).

## Airtel Money endpoints

| Path | Body / purpose |
|---|---|
| `POST /v1/airtel/stk-push` | `STKPushRequest` — Airtel collection prompt |
| `POST /v1/airtel/payout` | `AirtelPayoutRequest` — B2C disbursement + journal |
| `POST /v1/airtel/refund` | `AirtelRefundRequest` returns `202` while awaiting confirmation |
| `POST /v1/airtel/transaction-status` | `{tenant_id, msisdn, transaction_id}` |
| `POST /v1/airtel/balance` | `{tenant_id, msisdn}` |
| `POST /v1/webhooks/airtel` | Signed Airtel callback (`X-Airtel-Signature`) |

All endpoints accept a maximum 1 MiB request body (override with
`api.ServerOptions.MaxRequestBodyBytes`). Webhook endpoints honor the
authentication secrets described in `docs/mpesa-daraja-and-rails.md`. M-Pesa
webhooks return 503 until `Config.MpesaWebhookSecret` is configured; the CLI
and `kp.NewMemoryClient()` opt into unauthenticated webhooks for local use.
Set `WebhookTenantID` on each production mount that receives C2B, B2C, B2B,
reversal, Airtel, or Paystack callbacks. A conflicting callback query parameter returns
`403`.
