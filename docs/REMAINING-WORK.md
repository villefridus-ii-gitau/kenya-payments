# Remaining work — known gaps, limitations and deferred items

This document records everything that is **not yet done**, deliberately
deferred, or only partially addressed, as of the December 2026 hardening
passes (commits `0325300`…`76d3234`). It exists so that gaps are tracked
in the repo rather than rediscovered by users. Items are grouped by area;
each states what is missing, why, and the practical impact. Nothing listed
here is a known *correctness* defect in the shipped paths — the hardening
passes closed those — but several items are real coverage or robustness
debts.

## 1. Testing and CI coverage

### 1.1 No live-database integration tests for Postgres/MySQL
The SQL store is only ever *executed* against SQLite in CI. Postgres and
MySQL drivers are bundled, but no CI job starts a server, and no test reads
a DSN from the environment, so dialect behaviours only SQLite cannot show
(unique-index enforcement under concurrency, `ON CONFLICT` semantics,
`MEDIUMTEXT` limits, identifier casing, serializable-transaction retries
under real contention) are unverified against a real engine.
Next step: service containers in CI plus an env-gated integration test in
`store/sql` that skips when the DSN env vars are unset.

### 1.2 SQL Server and Oracle are generation-tested only
Their drivers are intentionally not bundled (see
`store/sql/drivers/drivers.go` — users import their own), so CI cannot open
a connection without adding test-only dependencies. Current coverage is
statement-string assertions (`upsert_test.go`) and a mock `database/sql`
driver that records SQL (`dialect_test.go`). Engine semantics of the
generated `MERGE` statements have never run against a real server.

### 1.3 No load/soak stress testing
Benchmarks are smoke-only (`-benchtime=100x`, two benchmarks exist), there
is no benchmark regression gate against a stored baseline, no memory
profiling in CI, and no sustained-concurrency soak beyond the race
detector and the concurrency unit tests. Throughput degradation under load
would not be caught.

### 1.4 Single Go version
CI tests only the version from `go.mod` (1.27.4). Older/newer toolchains
are never exercised; a version matrix becomes meaningful only if the
minimum supported version is ever lowered.

### 1.5 Coverage is reported, not gated
`go test -cover` runs and a func-level summary is printed, but no threshold
fails the build. Coverage can drift down silently.

### 1.6 Fuzz budgets are small; corpus commits are manual
Per-target fuzzing is 20s on push/PR and 5m nightly. The CI token is
read-only by design (`permissions: contents: read`), so a failing nightly
run must be committed back as a regression seed by a human. Fuzzing depth
beyond minutes-per-target has never been run on this codebase.

### 1.7 macOS/Windows test legs are unverified until their first green CI run
A dedicated `test-platforms` job now executes the suite on native
macOS/Windows runners. The first attempt instead ran `go test` with
`GOOS=windows` on the Ubuntu cross-build runner and failed immediately
with `exec format error` (cross-compiled binaries cannot execute on the
host) — fixed by moving execution to native runners. The first native
Windows run then passed every package except the CLI tests, whose helper
built the test binary without the `.exe` suffix Windows requires
(fixed); the macOS leg has not yet reported. Until both legs are green,
platform-specific paths remain partially unverified on darwin/windows.

### 1.8 Examples are compiled, not executed
Go examples are covered by `go build ./...`; the Python/TypeScript
quickstarts under `examples/` require a running server and are not run by
CI. The root `example_test.go` examples *do* run as tests.

### 1.9 Staticcheck version pin will age
CI pins `staticcheck@v0.8.2`. The previous pin (2025.1) already broke
against the Go 1.27 toolchain (export-data version mismatch), so this step
needs a periodic bump and may fail CI until bumped after a toolchain jump.

## 2. Database and store limitations

### 2.1 List pagination loads all filtered rows
`Filter.Limit/Offset` slice in memory after fetching and sorting every
matching row (both stores). There is no `LIMIT` pushdown into SQL and no
SQL-side ordering on payload timestamps, so a tenant with a very large
history still costs a full scan per list call. The HTTP default (100) bounds
response size, not database work.

### 2.2 Composite primary key can overflow VARCHAR(128) on Postgres/MySQL
Record IDs are stored as `tenant::id` in an `id VARCHAR(128)` column, but
tenant and ID are each validated to ≤128 chars separately. A pair such as
100-char tenant + 100-char ID (= 201 chars) passes validation and then
fails at insert with a raw driver error on Postgres/MySQL (SQLite ignores
the length). Fix: validate the *composite* length, or widen the column.

### 2.3 SQL `AppendAudit` surfaces raw driver errors
A duplicate audit sequence on the SQL store returns the underlying driver
constraint text instead of mapping to `store.ErrAlreadyExists` the way
other writes do.

### 2.4 Store payload fields are trusted
Direct `SavePayment`/`SaveJournal`/… calls validate only ID/tenant
identity fields. Currency, status, rail and amount sanity are enforced by
the engine/ledger layers above the store, not at the store boundary, so a
direct store user can persist records the engine would reject. This is by
design (stores are the last layer), but it is a footgun for direct users.

### 2.5 Webhook dedup keys are global, not tenant-scoped
Both stores key webhook records by `provider::eventKey` alone. Correctness
relies on provider event keys (checkout IDs, conversation IDs) being
globally unique; two tenants receiving the same provider/event pair would
collide. Providers are validated to contain no `::` separator, which closes
the cross-provider collision class but not this one.

### 2.6 `SplitStore.Close` masks the audit store's error
If closing the primary fails, a simultaneous audit-close failure is
discarded. Only the primary's error is returned.

### 2.7 Multi-process safety depends on the store implementing atomic audit append
With a custom `CollectionStore` that lacks `AtomicAuditAppender`, audit
appends use a process-local mutex plus a last-entry read. That is safe
single-process only; multi-process deployments must use the SQL store.
This is documented in code but easy to miss.

## 3. Engine and gateway residuals

### 3.1 B2C payout terminal replays are silent
`handleB2CResult` returns `replayed=true` when a terminal payout receives
*any* later result — including a contradictory one (success after failure).
Daraja B2B/reversal finalization (`finalizeProviderOperation`) now returns
`ErrIdempotencyConflict` in that situation; the B2C path was not aligned.

### 3.2 Airtel payout initiation does not verify the echoed amount
`InitiateAirtelPayout` verifies the response reference ID, but not
`res.AmountCents` against the requested amount (the refund path does check
amounts).

### 3.3 Mock gateway fidelity gaps
The mock reports B2C status `succeeded` where real Daraja reports
`pending`; `InitCheckout` accepts an empty reference; and the production
"mock must not serve live traffic" check (`requireProvider`) detects only
the concrete `*gateway.MockGateway` type — a wrapper embedding it bypasses
the check. The mock is a test double, but these divergences can mask bugs
in downstream tests.

### 3.4 Provider payloads still ignore unknown fields
By design, for forward compatibility with provider payload evolution.
Duplicates and conflicts within known fields are rejected; entirely new
fields are skipped. Callers who need strictness must validate themselves.

### 3.5 Paystack unknown events are indistinguishable from ignored ones
`ParsePaystackCharge` returns `(nil, nil)` for any event name other than
`charge.success`, so a misspelled event (`eventt`) looks exactly like a
legitimately ignored event (e.g. `transfer.success`).

### 3.6 Gateway constructors remain infallible by design
`NewMpesaDaraja`/`NewAirtelMoney`/`NewCardGateway` accept any config;
validation happens in `Validate()` via `payments.New`, or at first use as a
transport/configuration error for direct users. A zero-value adapter fails
at first use, not at construction.

### 3.7 `ParsedSTKCallback.AmountKES` is still a float64
Parsing is now exact (integer cents internally), but the exported field
type is legacy. Changing it would break the public API; consumers should
prefer comparing via the engine, which validates in cents.

### 3.8 No outbound delivery/retry subsystem
The library settles inbound callbacks; delivering notifications/webhooks
*out* to host systems (with retries) is entirely the host's responsibility.

## 4. KYC / jurisdiction design residuals

### 4.1 KYC checks with no expiry never expire
A `Check` with a zero `ExpiresAt` is valid forever (existing tested
behaviour). Deployments that require expiry must set it.

### 4.2 Jurisdiction validation only applies to `NewAdapter`
The alpha-2 code, explicit-rails and limit checks live in `NewAdapter`.
A custom `jurisdiction.Adapter` implementation bypasses them entirely —
the type system cannot enforce NewAdapter for foreign implementations.

## 5. HTTP API / UI residuals

### 5.1 Hakikisha lookup accepts case-folded JSON field names
Go's decoder folds `requestId`/`RequestID`/`REQUESTID` together. Unknown
fields and duplicates are rejected, but exact-key enforcement (the
Safaricom contract) is not implemented.

### 5.2 Hakikisha handler has no rate limiting
Authentication (Basic/Bearer) and the 4 KiB body limit only. A credentialed
caller can enumerate account numbers as fast as the resolver answers.

### 5.3 Webhook authentication has no freshness window
M-Pesa/Airtel/card webhook HMACs cover the body only; there is no timestamp
to expire. Replay protection rests entirely on the engine's webhook-event
ledger (`HasWebhookEvent`), which requires a working store.

### 5.4 Studio UI has no pagination controls
List endpoints now default to 100 items with `limit`/`offset`/`count`
metadata, but the embedded UI (`ui/index.html`) sends neither parameter and
does not surface the truncation.

### 5.5 Reconciliations cannot be listed over HTTP
Reports are created (`POST /v1/reconcile`) and stored, but there is no
`GET` list/get endpoint for them; only direct store access can read them.

## 6. CLI / SDK residuals

### 6.1 Inconsistent DSN defaults across subcommands
`migrate` defaults `--db-dsn payments.db`; `trial-balance`, `verify-audit`
and `stk-push` default to empty (an error for SQLite dialects);
`verify` special-cases an empty DSN to a mock hub. Behaviour is safe but
surprising.

### 6.2 CLI hubs always allow unauthenticated mutations/webhooks internally
`openHubWithMigration` sets both opt-outs unconditionally (loopback dev
tool assumption). `serve` protects routes with its bearer middleware when a
token is set, but there is no CLI flag to require hub-level authentication
instead of trusting the loopback posture.

### 6.3 Go SDK is a thin wrapper
`sdk/go` inherits every API limitation above; it has no additional
validation of its own.

## 7. Release and process gaps

### 7.1 No CHANGELOG
There is no maintained changelog file; release notes would have to be
assembled from commit messages.

### 7.2 No release automation
No tagging/release workflow, no artifact publishing or signing (SBOM,
checksums) in CI. Releases are manual.

### 7.3 Release gate checklist has never been signed off
`docs/audit-checklists/RELEASE_GATE.md` exists, but every box is unchecked
and no reviewer/date/commit SHA sign-off is recorded in the repository.

### 7.4 Security audit depth
The misuse-hardening passes were self-audits plus fuzzing. There has been
no independent external security audit, and no bug-bounty/disclosure
process documented in the repo.
