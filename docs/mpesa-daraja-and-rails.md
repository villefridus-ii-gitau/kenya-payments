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
| OAuth token (cached with early renewal and one refresh per adapter) | `GET` | `/oauth/v1/generate?grant_type=client_credentials` |
| STK Push | `InitiateSTKPush` | `/mpesa/stkpush/v1/processrequest` |
| STK Push query | `QuerySTKPush` | `/mpesa/stkpushquery/v1/query` |
| C2B URL registration | `RegisterC2BURLs` | `/mpesa/c2b/v1/registerurl` |
| C2B simulation (sandbox) | `SimulateC2B` | `/mpesa/c2b/v1/simulate` |
| B2C payout | `SendB2C` | `/mpesa/b2c/v3/paymentrequest` |
| B2C Hakikisha | `B2CHakikisha` | `/mpesa/b2c/hakikisha/v1/hakikisha` |
| B2B transfer | `SendB2B` | `/mpesa/b2b/v1/paymentrequest` |
| B2B Hakikisha (Query Org Info) | `B2BHakikisha` | `/sfcverify/v1/query/info` |
| Full/partial reversal | `Reverse` | `/mpesa/reversal/v1/request` |
| Transaction status | `TransactionStatus` | `/mpesa/transactionstatus/v1/query` |
| Account balance | `AccountBalance` | `/mpesa/accountbalance/v1/query` |

Callbacks are normalized by `ParseSTKCallback`, `ParseC2BCallback`, `ParseB2CResult`,
`ParseReversalResult`, `ParseB2BResult` and the generic `ParseResultCallback`.
The SQL-backed settlement handlers commit the journal, status, and replay
record in a single transaction within the same database.

## M-Pesa Hakikisha

Hakikisha resolves the recipient's name before payment. Ask Safaricom to
enable the required product for your Daraja app and confirm the approved
shortcode, environment, and callback URLs. The outbound lookups are disabled
until configured and use the adapter's OAuth credentials.
[Daraja developer portal](https://developer.safaricom.co.ke/)

### Check a payout or transfer recipient

Set `MpesaConfig.B2CHakikishaShortCode` to the approved merchant shortcode
to enable B2C. A lookup accepts a Kenyan mobile number and returns
`DisplayName` along with the provider's name components. Safaricom can mask
the middle and last names. Display the result with the masking intact.
[B2C Hakikisha portal contract reference](https://github.com/kepas-tech/daraja-js/blob/d5291e7/docs/specs/b2c-hakikisha.md)

Set `MpesaConfig.EnableB2BHakikisha` to enable Query Org Info. Pass
`kp.MpesaIdentifierTill` (`"2"`) for a till or `kp.MpesaIdentifierShortCode`
(`"4"`) for an organization shortcode. Keep the identifier as a string.
The result returns the organization name, its registered shortcode, and the
charge profile ID when supplied. A till can resolve to its organization
shortcode.
[Premisave Query Org Info implementation](https://github.com/peacemakerbill/premisave-wallet-service/blob/5adc77d/src/main/java/com/premisave/wallet/service/MpesaService.java)

```go
customer, err := client.B2CHakikisha(ctx, kp.B2CHakikishaRequest{
    TenantID: tenantID, Phone: phone,
})
if err != nil {
    return err
}
// Show customer.DisplayName before offering the payout.

organization, err := client.B2BHakikisha(ctx, kp.B2BHakikishaRequest{
    TenantID: tenantID, IdentifierType: kp.MpesaIdentifierShortCode,
    Identifier: paybill,
})
if err != nil {
    return err
}
// Show organization.OrganizationName before offering the transfer.
```

These read-only lookups run before the separate payment and settlement flows.
The HTTP routes require an operator credential and set `Cache-Control: no-store`.
The Daraja adapter redacts names and phone numbers from errors. Keep them out
of application request and response logs.

### Host C2B Paybill name lookup

Use one `kp.NewC2BHakikishaHandler` per approved Paybill. Safaricom sends
`POST /oauth2/v1/generate?grant_type=client_credentials` with Basic Auth and
receives an opaque `access_token` and a quoted `expires_in` in seconds.
It posts `requestId`, `timestamp`, `accountNumber`, and `shortcode` to
`/api/v1/c2b/hakikisha/name-lookup` with that Bearer token. The handler
authenticates the caller, checks the Paybill, then calls the host's resolver.
It echoes the request fields with `accountName` on success.
[Premisave C2B Hakikisha API reference](https://github.com/peacemakerbill/premisave-c2b-hakikisha-service-m-pesa/blob/df731aa/README.md#api-reference)

```go
func mountHakikisha(
    mux *http.ServeMux,
    tokenKey []byte,
    resolve func(context.Context, string) (string, error),
) error {
    handler, err := kp.NewC2BHakikishaHandler(kp.C2BHakikishaConfig{
        ShortCode: os.Getenv("MPESA_HAKIKISHA_PAYBILL"),
        Username:  os.Getenv("MPESA_HAKIKISHA_USERNAME"),
        Password:  os.Getenv("MPESA_HAKIKISHA_PASSWORD"),
        TokenKey:  tokenKey,
        ResolveAccountName: resolve,
    })
    if err != nil {
        return err
    }
    mux.Handle("/safaricom/", http.StripPrefix("/safaricom", handler))
    return nil
}
```

Give Safaricom the HTTPS URLs with the host's prefix. Scope `resolve` to this
tenant and Paybill. It receives the account number as entered. Return an
empty name with no error for an unknown, inactive, or ambiguous account.
The handler returns `400` for unknown accounts or mismatched Paybills, `422`
for missing fields, and `500` for resolver failures.
This handler can be hosted independently of the payment hub and its C2B
validation and confirmation URLs.

Supply at least 32 random bytes from a secret store for `TokenKey`. Share
the key and credentials across replicas of the same mount. Tokens expire
after five minutes by default and are invalidated when the key or credentials
rotate. Apply request rate limits on the HTTPS ingress and redact
`Authorization` and lookup bodies from its logs.

### Daraja compatibility from the repository review

For transfers, set `B2BRequest.CommandID` to the provisioned B2B command and
pass `AccountReference` for a Paybill transfer. Sender and recipient identifier
types default to the organization shortcode type. Set
`RecipientIdentifierType` when providing a till. Transaction Status accepts
the M-Pesa receipt in `TransactionID` or a provider conversation reference in
`OriginalConversationID`. It and Account Balance send the shortcode
identifier type with the initiator.
[Safaricom PHP SDK](https://github.com/safaricom/mpesa-php-sdk/blob/master/src/Mpesa.php)
[Premisave Daraja client](https://github.com/peacemakerbill/premisave-wallet-service/blob/5adc77d/src/main/java/com/premisave/wallet/service/MpesaService.java)

For C2B URL registration, use provider-facing paths without the word
`mpesa` if your Daraja environment rejects it. Keep a separate validation
endpoint and forward confirmations from the trusted ingress to the library's
C2B webhook.
[Premisave C2B callback controller](https://github.com/peacemakerbill/premisave-wallet-service/blob/5adc77d/src/main/java/com/premisave/wallet/controller/MpesaC2BCallbackController.java)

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
