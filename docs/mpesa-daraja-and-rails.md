# M-Pesa Daraja 2.0, Airtel Money & Card Webhooks

- `gateway.MpesaDaraja`: Caches Daraja OAuth tokens, builds `Base64(ShortCode+Passkey+Timestamp)` passwords, initiates STK Push & B2C payouts, and parses `Body.stkCallback`.
- `engine.Engine.HandleMpesaSTKCallback`: Deduplicates replayed `CheckoutRequestID::MpesaReceiptNumber` callbacks via `kp_webhooks` so ledger entries are never posted twice.
- `gateway.VerifyCardWebhookSignature`: Validates HMAC-SHA512 (`X-Paystack-Signature`) and HMAC-SHA256 in constant time.
