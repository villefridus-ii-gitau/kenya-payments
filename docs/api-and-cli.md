# CLI & HTTP REST API Reference (`kenya-payments`)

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
