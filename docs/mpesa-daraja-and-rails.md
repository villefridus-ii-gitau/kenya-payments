# M-Pesa Daraja, Airtel Money, and Card Webhooks

This page lists what is implemented. For a step-by-step explanation of STK Push,
callbacks and configuration, start with [Getting Started](getting-started.md).

## The payment lifecycle in one paragraph

You call `STKPush`; Safaricom prompts the customer. Your `STKPush` result is
`pending`. Safaricom later sends a callback to your
`CallbackURL`. Your application passes that raw body to `HandleCallback`, which
checks the signature/token (if you mounted the HTTP API), verifies the amount,
dedupes replays, marks the payment `succeeded`, and posts a balanced ledger
journal exactly once.

## M-Pesa endpoints in `gateway.MpesaDaraja`

The table shows the endpoint versions used by the adapter. Confirm each
product and sandbox credential against the [Daraja developer portal](https://developer.safaricom.co.ke/).

| Operation | Method | Daraja path |
|---|---|---|
| OAuth token (cached using provider `expires_in`, renewed early) | `GET` | `/oauth/v1/generate?grant_type=client_credentials` |
| STK Push | `InitiateSTKPush` | `/mpesa/stkpush/v1/processrequest` |
| STK Push query | `QuerySTKPush` | `/mpesa/stkpushquery/v1/query` |
| C2B URL registration | `RegisterC2BURLs` | `/mpesa/c2b/v1/registerurl` |
| C2B simulation (sandbox) | `SimulateC2B` | `/mpesa/c2b/v1/simulate` |
| B2C payout | `SendB2C` | `/mpesa/b2c/v3/paymentrequest` |
| B2B transfer | `SendB2B` | `/mpesa/b2b/v1/paymentrequest` |
| Full/partial reversal | `Reverse` | `/mpesa/reversal/v1/request` |
| Transaction status | `TransactionStatus` | `/mpesa/transactionstatus/v1/query` |
| Account balance | `AccountBalance` | `/mpesa/accountbalance/v1/query` |

Callbacks are normalized by `ParseSTKCallback`, `ParseC2BCallback`, `ParseB2CResult`,
`ParseReversalResult`, `ParseB2BResult` and the generic `ParseResultCallback`.
The SQL-backed settlement handlers commit the journal, status, and replay
record in a single transaction within the same database.

## Implemented Airtel Money endpoints (`gateway.AirtelMoney`)

| Operation | Method | Airtel path |
|---|---|---|
| OAuth token (cached, early renewal) | `getOAuthToken` | `/auth/v1/token?grant_type=client_credentials` |
| Collection / STK push | `InitiateSTKPush` | `/merchant/v1/payments/` |
| Payout / disbursement | `Disburse` | `/payments/v1/disbursements/` |
| Refund / reversal | `Refund` / `Reverse` | `/merchant/v1/refund/` |
| Transaction status | `QueryTransaction` | `/query/v1/wallets/{msisdn}/transactions/{id}` |
| Wallet balance | `QueryBalance` | `/query/v1/wallets/{msisdn}/balance` |
| Callback normalization | `ParseCallback` | `ParseAirtelCallback` |

Airtel money-moving calls carry a CSPRNG-generated `X-Reference-Id` for
idempotency/traceability. Provide `Token` for a static token or `ClientID` +
`ClientSecret` for automatic OAuth with both Basic and `X-Client-*` headers.

## Webhook security

- `gateway.VerifyCardWebhookSignature`: HMAC-SHA512/SHA256 in constant time; fails closed on empty secret or prefix/algorithm mismatch.
- M-Pesa STK, C2B, B2C and reversal webhooks accept `X-KP-Webhook-Token` (constant-time shared secret) or `X-KP-Webhook-Signature` (HMAC) when `Config.MpesaWebhookSecret` is set.
- Airtel callbacks require `X-Airtel-Signature` (HMAC) when `AirtelConfig.WebhookSecret` / `Config.AirtelWebhookSecret` is set; otherwise the endpoint rejects the request.
- The `X-KP-Webhook-*` headers are this application's authentication contract. If the provider account cannot deliver them directly, have a trusted callback ingress authenticate the provider delivery before injecting the header. Bind the ingress to the configured tenant.
- Provider responses and webhook bodies have a 1 MiB default limit. Remote provider connections use TLS 1.2 or newer and reject redirects. HTTP clients receive generic upstream error messages.

## Settlement coverage

- M-Pesa STK and C2B confirmations and Airtel collection callbacks can post local settlement journals. Keep C2B validation on a separate host route and send confirmations to the library's C2B webhook.
- M-Pesa B2C records an accepted payout as `pending` and posts the journal on a successful result. Route provider timeouts to the host to investigate uncertain outcomes before resubmitting.
- The engine currently posts B2B and reversal journals at provider acceptance. Live use needs confirmed-result accounting and correlation in the host integration. Airtel disbursements that return `pending` also require provider-status reconciliation.
- The card callback authenticates deliveries and reports `processed: false`. The host supplies card settlement. The generic payment refund endpoint reverses local ledger entries. Use the applicable provider workflow to return funds.
