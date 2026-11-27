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
4. **Split audit DB** — add `AuditDBDialect` and `AuditDBDSN` to move immutable
   audit entries to a separate database via `store.SplitStore`.

For SQL modes, import the bundled drivers once:

```go
import _ "github.com/kenya-payments/kenya-payments/store/sql/drivers"
```

Set `AutoMigrate: true` when you want the library to create its tables. SQL
Server and Oracle drivers are intentionally external; `Open` reports a missing
driver with an actionable error.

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
