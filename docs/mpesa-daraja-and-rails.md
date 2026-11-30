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
- M-Pesa STK, C2B, B2C, B2B, and reversal webhooks accept `X-KP-Webhook-Token` or `X-KP-Webhook-Signature` when `Config.MpesaWebhookSecret` is set.
- Airtel callbacks require `X-Airtel-Signature` (HMAC) when `AirtelConfig.WebhookSecret` / `Config.AirtelWebhookSecret` is set; otherwise the endpoint rejects the request.
- The `X-KP-Webhook-*` headers are this application's authentication contract. If the provider account cannot deliver them directly, have a trusted callback ingress authenticate the provider delivery before injecting the header. Bind the ingress to the configured tenant.
- Provider responses and webhook bodies have a 1 MiB default limit. Remote provider connections use TLS 1.2 or newer and reject redirects. HTTP clients receive generic upstream error messages.

## Settlement coverage

- M-Pesa STK and C2B confirmations and Airtel collection callbacks can post local settlement journals. Keep C2B validation on a separate host route and send confirmations to the library's C2B webhook.
- M-Pesa B2C records an accepted payout as `pending` and posts the journal on a successful result. Route provider timeouts to the host to investigate uncertain outcomes before resubmitting.
- Daraja B2B transfers and reversals reserve an operation and record acceptance as `pending`. Configure `B2BResultURL` and `ReversalResultURL` for the corresponding webhook routes. Final results correlate by conversation reference and post at most one journal per operation. Partial reversals reserve the remaining balance and prorate fees across confirmations.
- Airtel disbursements and refunds may remain `pending` after acceptance. The host obtains a final result through its Airtel integration and calls `ConfirmAirtelPayout` or `ConfirmAirtelRefund` with the verified reference and amount. Those Go methods are intended for authenticated provider results inside the host.
- Generic card webhooks acknowledge a verified delivery with `processed: false`. Enable Paystack mode for managed card settlement. The generic refund endpoint changes the local ledger. Use the provider's refund workflow to return funds.

An accepted B2B response includes `operation_id`. A pending reversal or Airtel
refund exposes `pending_reversal_id` on the payment. Read the operation with
`Client.GetProviderOperation` or `GET /v1/provider-operations`. A dispatch
timeout can leave a record in `created`. A successful HTTP response from the
provider advances it to `pending`. Preserve the idempotency key while checking
the provider's result.

## Paystack checkout and settlement

Set `CardConfig.Paystack` and `SecretKey` to enable the built-in Paystack
checkout adapter. Its default endpoint is Paystack's transaction initialize
URL. A checkout uses a unique provider-safe reference derived from the payment
ID. Configure the card webhook URL in Paystack to point at `/v1/webhooks/card`
under the application mount and bind that mount's `WebhookTenantID`.
[Paystack Transaction API](https://paystack.com/docs/api/transaction/)

Populate `PaystackWebhookKeys` with the `whk_` key IDs and `whsec_` signing
secrets from the Paystack dashboard. The verifier accepts matching signatures
within five minutes of the signing timestamp and supports multiple keys during
rotation. With the map empty it verifies the legacy `X-Paystack-Signature` with
`WebhookSecret` or `SecretKey`. A verified `charge.success` must match the stored
reference, amount, currency, and tenant before it can settle the payment.
[Paystack webhook documentation](https://paystack.com/docs/payments/webhooks/)
