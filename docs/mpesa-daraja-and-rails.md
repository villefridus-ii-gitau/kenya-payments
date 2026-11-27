# M-Pesa Daraja 2.0, Airtel Money & Card Webhooks

This page lists what is implemented. For a step-by-step explanation of STK Push,
callbacks and configuration, start with [Getting Started](getting-started.md).

## The payment lifecycle in one paragraph

You call `STKPush`; Safaricom prompts the customer. Your `STKPush` result is
`pending`, not `succeeded`. Safaricom later sends a callback to your
`CallbackURL`. Your application passes that raw body to `HandleCallback`, which
checks the signature/token (if you mounted the HTTP API), verifies the amount,
dedupes replays, marks the payment `succeeded`, and posts a balanced ledger
journal exactly once.

## Implemented M-Pesa Daraja 2.0 endpoints (`gateway.MpesaDaraja`)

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
Every callback handler deduplicates on an immutable webhook event key and posts
balanced double-entry journals exactly once.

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
- Provider responses and webhook bodies are capped at 1 MiB; error text is truncated to 4 KiB; outbound TLS negotiates 1.2 or newer.
- `ProviderError` normalizes Daraja/Airtel error codes without echoing raw bodies.
