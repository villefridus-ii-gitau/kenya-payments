# kenya-payments — Kenyan Payment Orchestration, M-Pesa Daraja, Double-Entry Ledger & Reconciliation SDK

A modular, database-agnostic **Kenyan Payment Orchestration, M-Pesa Daraja 2.0 (STK/C2B/B2C), Airtel Money, Card/PesaLink, KRA VAT Invoice & Double-Entry Ledger SDK**.

## Core Capabilities

- **Integer-Cent KES Math, CBK Limits & KRA VAT** ([`money/money.go`](money/money.go)): Exact minor-unit arithmetic (`int64` cents), Safaricom/CBK `KES 1`–`KES 250,000` validation, Kenya **16% VAT** vs **medical VAT-exempt** calculation, and exact basis-point marketplace split math.
- **Daraja 2.0, Airtel Money, Card & Sandbox Gateways** ([`gateway/`](gateway/mpesa.go)): OAuth token caching, STK Push, B2C Payouts, `Body.stkCallback` parsing, HMAC-SHA512/256 Card webhook verification, and replay deduplication.
- **Double-Entry General Ledger & Statement Reconciliation** ([`ledger/`](ledger/ledger.go), [`reconcile/`](reconcile/reconcile.go)): Strictly enforces `SUM(debits) == SUM(credits)` (`ErrUnbalancedJournal`), automated Trial Balance auditing, and settlement discrepancy detection.
- **Database-Agnostic Persistence** ([`store/`](store/store.go)): Shared host SQL DB (`kp_` prefix), Dedicated Finance DB, Split Audit DB (`store.SplitStore`), or NoSQL / In-Memory.
- **Immutable SHA-256 Financial Audit Chain & PII Redaction** ([`audit/`](audit/audit.go), [`redaction/`](redaction/redaction.go)).
- **Predefined Routes, Smart 404 Suggestions, Embedded Studio UI (`/ui/`), CLI, Go/Python/TS SDKs**.

## Quick Start

```bash
go vet ./...
go test -race -cover ./...
go build -o bin/kenya-payments ./cli

./bin/kenya-payments verify --db-dialect sqlite --db-dsn ./payments.db --tenant gck
./bin/kenya-payments serve --addr :8093 --db-dialect sqlite --db-dsn ./payments.db
```

### Examples

- `go run ./examples/go/shared_db_app`
- `go run ./examples/go/separate_payments_db`
- `go run ./examples/go/mpesa_stk_and_b2c`
- `go run ./examples/go/escrow_ledger_reconciliation`
- `PYTHONPATH=sdk/python python3 examples/python/quickstart.py`
- `node examples/typescript/quickstart.ts`
