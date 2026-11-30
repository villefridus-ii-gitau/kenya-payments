# Kenya payments skill

## Trigger
Use when adding a payment rail, changing money movement, idempotency, ledger posting, reconciliation or KYC checks.

## Workflow
1. Read `docs/mpesa-daraja-and-rails.md` and `docs/ledger-and-reconciliation.md`.
2. Keep amounts in integer minor units; enforce debit/credit invariants at construction.
3. Persist a reservation before dispatch and use `store.AtomicTransactor` to commit local settlement writes together.
4. Classify provider failures with `gateway.ClassifyProviderError`; never retry a business decline.
5. Use `kyc` levels and the fail-loud registry; a missing provider must deny, not pass.
6. Verify webhook signatures on the raw body before unmarshalling.
7. Add unit, misuse and race tests. Run `go test -race ./...`.

## References
- `docs/DESIGN-DOC-TEMPLATE.md`, `docs/audit-checklists/RELEASE_GATE.md`
- `gateway/outcome.go`, `kyc/kyc.go`, `ledger/`, `reconcile/`
