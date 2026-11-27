# CLI & HTTP REST API Reference (`kenya-payments`)

New here? Read [Getting Started](getting-started.md) first. This page is a
reference for the CLI and the HTTP API you get when you call `kp.Mount(...)`.

## How HTTP requests work

1. **Reads** (`GET`) require a `tenant_id` query parameter. Without it the API
   returns `400`; it will never silently return every tenant's records.
2. **Mutations** (`POST`) require `Authorization: Bearer <APIAuthToken>` unless
   your own middleware authenticates the request, or you explicitly opt out for
   local development. Unconfigured mutations return `503`.
3. **Provider webhooks** are authenticated separately:
   - M-Pesa: `X-KP-Webhook-Token` or `X-KP-Webhook-Signature`, using
     `Config.MpesaWebhookSecret`.
   - Airtel: `X-Airtel-Signature`, using `Config.AirtelWebhookSecret`.
   - Card: `X-Paystack-Signature` / `X-Webhook-Signature`, using the card webhook
     secret.
4. Errors are JSON: `{"error":"..."}`. HTTP status codes follow normal REST
   conventions, with `502`/`504` for upstream provider failures.

### Example

```bash
# List payments for one tenant
curl 'http://127.0.0.1:8093/api/payments/v1/payments?tenant_id=demo'

# Start an STK Push (mutation)
curl -X POST http://127.0.0.1:8093/api/payments/v1/payments/stk-push \
  -H 'Authorization: Bearer my-admin-token' \
  -H 'Content-Type: application/json' \
  -d '{"tenant_id":"demo","order_reference":"ORD-1","phone":"0712345678","amount_cents":10000}'
```

## CLI

- `kenya-payments routes [--category ...]` (categories: `all`, `system`, `payments`, `invoices`, `payouts`, `ledger`, `reconcile`, `mpesa`, `airtel`, `webhooks`, `audit`)
- `kenya-payments migrate --db-dialect sqlite --db-dsn payments.db --table-prefix kp_`
- `kenya-payments stk-push --phone 0712345678 --order ORD-1 --amount-cents 150000`
- `kenya-payments trial-balance --db-dialect sqlite --db-dsn payments.db --tenant gck`
- `kenya-payments verify [--db-dialect sqlite --db-dsn payments.db]`
- `kenya-payments serve --addr 127.0.0.1:8093 [--auth-token secret] [--db-dialect sqlite --db-dsn payments.db]`

## M-Pesa endpoints

| Path | Body / purpose |
|---|---|
| `POST /v1/mpesa/stk/query` | `{tenant_id, checkout_request_id}` — query and settle STK Push |
| `POST /v1/mpesa/c2b/register` | `C2BRegisterRequest` — register confirmation/validation URLs |
| `POST /v1/mpesa/c2b/simulate` | `C2BSimulateRequest` — sandbox C2B injection |
| `POST /v1/mpesa/b2b` | `B2BRequest` — B2B transfer + ledger journal |
| `POST /v1/mpesa/reversal` | `ReversalRequest` — full/partial reversal + reversal journal |
| `POST /v1/mpesa/transaction-status` | `TransactionStatusRequest` |
| `POST /v1/mpesa/account-balance` | `AccountBalanceRequest` |
| `POST /v1/webhooks/mpesa/c2b` | Daraja C2B validation/confirmation callback |
| `POST /v1/webhooks/mpesa/b2c` | Daraja B2C/B2B result callback |
| `POST /v1/webhooks/mpesa/reversal` | Daraja reversal result callback |

## Airtel Money endpoints

| Path | Body / purpose |
|---|---|
| `POST /v1/airtel/stk-push` | `STKPushRequest` — Airtel collection prompt |
| `POST /v1/airtel/payout` | `AirtelPayoutRequest` — B2C disbursement + journal |
| `POST /v1/airtel/refund` | `AirtelRefundRequest` — reverse collection + journal |
| `POST /v1/airtel/transaction-status` | `{tenant_id, msisdn, transaction_id}` |
| `POST /v1/airtel/balance` | `{tenant_id, msisdn}` |
| `POST /v1/webhooks/airtel` | Signed Airtel callback (`X-Airtel-Signature`) |

Mutating endpoints fail closed (503) until `Config.APIAuthToken` is configured
(`Authorization: Bearer <token>`), host middleware marks the request via
`api.WithAuthenticated`, or `AllowUnauthenticatedMutations` is set for local
development. Read endpoints require `tenant_id`.

All endpoints accept a maximum 1 MiB request body (override with
`api.ServerOptions.MaxRequestBodyBytes`). Webhook endpoints honor the
authentication secrets described in `docs/mpesa-daraja-and-rails.md`. M-Pesa
webhooks return 503 until `Config.MpesaWebhookSecret` is configured; the CLI
and `kp.NewMemoryClient()` opt into unauthenticated webhooks for local use.
