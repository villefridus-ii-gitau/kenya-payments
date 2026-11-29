# SDKs

Python and TypeScript use the HTTP API created by `kp.Mount(...)`. Go code can
import the module root and call the engine directly through `Client`.

## Go (recommended)

```go
import kp "github.com/kenya-payments/kenya-payments"

client, err := kp.NewClient(kp.Config{
    Dialect: kp.DialectSQLite, DSN: "payments.db", AutoMigrate: true,
    Mpesa: &kp.MpesaConfig{
        BaseURL: "https://sandbox.safaricom.co.ke",
        ConsumerKey: key, ConsumerSecret: secret, ShortCode: "174379",
        Passkey: passkey, CallbackURL: "https://myapp.example/v1/webhooks/mpesa/stk",
    },
    MpesaWebhookSecret: webhookSecret,
    APIAuthToken: adminToken,
})
```

See [`getting-started.md`](getting-started.md) and
[`example_test.go`](../example_test.go). The `sdk/go` package is a thin
compatibility facade (`sdk.NewHub`, `sdk.Mount`, `sdk.NewVerifier`); new code
should use the module root.

## Python

```bash
pip install -e sdk/python
```

```python
from kenya_payments import KenyaPaymentsClient, kes_to_cents

client = KenyaPaymentsClient(
    "http://127.0.0.1:8093/api/payments",
    api_token="my-admin-token",  # required for financial endpoints
)
client.health()

client.stk_push({
    "tenant_id": "demo",
    "order_reference": "ORD-1",
    "phone": "0712345678",
    "amount_cents": kes_to_cents(1500),
    "idempotency_key": "stk-ORD-1",
})
```

Helpers: `kes_to_cents`, `cents_to_kes`, `calculate_kenya_vat`,
`normalize_provider`, `normalize_route_category`. The client has methods for
every predefined route (payments, invoices, payouts, ledger, reconciliation,
all M-Pesa/Airtel rails and audit).

## TypeScript

Use Node.js 24 for the example and test suite. The SDK has no npm dependencies.

```typescript
import { KenyaPaymentsClient, kesToCents } from './index.ts';

const client = new KenyaPaymentsClient(
  'http://127.0.0.1:8093/api/payments',
  15000,
  'my-admin-token', // required for financial endpoints
);
await client.health();
await client.stkPush({
  tenant_id: 'demo',
  order_reference: 'ORD-1',
  phone: '0712345678',
  amount_cents: kesToCents(1500),
  idempotency_key: 'stk-ORD-1',
});
```

Helpers: `kesToCents`, `centsToKes`, `calculateKenyaVat`, `normalizeProvider`,
`normalizeRouteCategory`. The client covers the same routes as the Python SDK.

## Authentication for non-Go clients

Supply a bearer token for financial reads and writes and include the tenant
identifier. Use HTTPS outside local development. Both clients reject redirects.
Provider webhooks use separate authentication credentials.
