# Double-Entry Ledger, Kenya VAT & Reconciliation

- `ledger.Service.PostJournal` enforces `SUM(debits) == SUM(credits)` and positive cent lines.
- Marketplace collections split automatically into `mpesa_clearing` (debit), `platform_fee_revenue` (credit), and `escrow:<beneficiary>` (credit).
- `reconcile.Service.Reconcile` compares vault settlements against external M-Pesa/Bank statement lines and classifies `matched`, `amount_mismatch`, `missing_in_vault`, and `missing_in_statement`.
