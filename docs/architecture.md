# Architecture & Database Topologies

New here? Start with [Getting Started](getting-started.md). This page explains
where data lives when you configure a hub.

The library supports four persistence modes:

1. **In-memory** — `kp.NewMemoryClient()`. No setup, mock providers, ideal for
   learning and tests. Data disappears when the process exits.
2. **Shared application DB** — `Config.SharedSQLDB` plus `TablePrefix: "kp_"`.
   Financial tables coexist safely with your existing `orders`/`bookings`
   tables in PostgreSQL, MySQL or SQLite.
3. **Dedicated payments DB** — `Config.Dialect` and `Config.DSN`. Financial data
   is isolated in its own database; PostgreSQL can also use `SchemaName`.
4. **Split audit DB** — add `AuditDBDialect` and `AuditDBDSN` to move tamper-evident
   audit entries to a separate database via `store.SplitStore`.

For SQL modes, import the bundled drivers once:

```go
import _ "github.com/villefridus-ii-gitau/kenya-payments/store/sql/drivers"
```

The bundled PostgreSQL, MySQL, and SQLite drivers build without CGO. SQL Server
and Oracle require external drivers and validation on the target version.
An existing SQL Server or Oracle installation can wrap its driver with
`Config.SharedSQLDB`.

## Deployment and operations

Set `Config.Production` for a live hub. It requires transactions, operation
reservations, and atomic audit appends. It rejects development authentication
opt-outs and requires explicit providers for the rails you use. Use one
transactional database for payments, invoices, journals, webhooks, and audit.

1. Run `kenya-payments migrate` with the target dialect, schema, and table prefix
   before starting application instances. Set `AutoMigrate: false` and grant
   the runtime account access to the migrated tables. Failed unique-index
   creation signals existing duplicate idempotency keys or audit sequences.
   Investigate and reconcile those records before retrying the migration.
2. Mount the API on the host service. Terminate HTTPS at the host or its trusted
   proxy. Configure header, request, response, and idle timeouts, rate limits,
   and graceful shutdown on the host. `GET /health` is a liveness check. Use a
   database ping or a dependency-aware endpoint in the host for readiness.
3. Load credentials from a secret manager or environment. Use a separate
   webhook secret and API token. Keep the cross-tenant operator token within
   trusted backend services. Bind tenant callers from authenticated identity
   with `api.WithAuthenticatedTenant` and enforce permissions per route in host
   middleware. Configure `WebhookTenantID` on each mount that handles tenant-bound
   provider deliveries.
4. Enable each rail after confirming its callback and settlement flow against
   the provider sandbox. Compare the provider statement, stored records, and
   trial balance. See [Settlement coverage](mpesa-daraja-and-rails.md#settlement-coverage).

For SQL-backed dispatches, a record in `created` means that the provider
outcome may be unknown. An automatic retry with the same key never dispatches
it again while that reservation exists. Check the provider with the stored
payment or payout reference, reconcile the result, and involve an operator
before resubmitting with a new key. `pending` means the provider acknowledged
the request and a further result may be needed. A crash between dispatch and
its response can require provider-side investigation.

Use `kp.NewClientContext(ctx, cfg)` to bound database startup and migration in
your application's lifecycle. `Close` releases dedicated connections. A
`SharedSQLDB` remains owned by the host. Custom stores implement
`store.ProviderOperationStore` when they support B2B transfers or provider
refunds and reversals.

When upgrading from a version that booked Daraja B2B transfers and reversals
at acceptance, drain and reconcile those outstanding requests before deploying.
Run `migrate` to add the provider operation and correlation tables. Historical
journals retain their original references. New journals use the operation ID.

When exporting data, restrict access to payment, invoice, and payout fields
that contain customer details. Back up the financial database and verify audit
chain heads against copies stored outside that database. Restoring only one of
several related tables can invalidate settlement and reconciliation results.

SQLite works for local and single-node deployments. A shared SQLite connection
should use a suitable busy timeout and immediate write transactions. For
multiple service instances, select a shared PostgreSQL or MySQL primary and
validate its failover behavior and workload capacity.

## Layers

```
your app
   │
   ├── kenyapayments.Client / kp helpers   (single-import facade)
   │
   ├── engine        orchestration, idempotency, webhooks, journals
   ├── gateway       Daraja / Airtel / Card provider adapters
   ├── ledger        strict double-entry postings
   ├── reconcile     settlement statement comparison
   ├── audit         SHA-256 hash chain, PII redaction
   └── store         in-memory / SQL / split-store persistence
```

You only need the root package for normal use; the sub-packages are available
when you need deeper customization.
