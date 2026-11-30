# Double-Entry Ledger, Kenya VAT & Reconciliation

Money in this library is always integer KES cents. A settlement does not just
change a payment status: it writes a **journal** with debits and credits that
must balance exactly.

## What a settlement looks like

For a KES 1500.00 payment with a 5% platform fee:

```
mpesa_clearing        DEBIT  150000
platform_fee_revenue  CREDIT   7500
merchant_revenue      CREDIT 142500
```

Debits and credits must balance in each currency. Each line records a debit or
a credit. A failed journal leaves the payment unsettled.

Refunds and partial reversals post the opposite entries for the reversed
amount, and pro-rate the fee/ beneficiary split. The remaining balance is
tracked on `PaymentIntent.ReversedCents`; only a full reversal marks the payment
terminal.

Provider reversals and refunds reserve a pending operation first. The final
result controls when the ledger journal posts and uses the operation ID as its
reference. A series of partial confirmations returns the original fee exactly
when the payment is fully reversed.

## Kenya VAT

`kp.CalculateVAT(subtotalCents, exempt)` computes the 16% general rate to the
nearest cent. Set `exempt=true` only for lines your business has classified as
exempt. The library calculates and stores invoice records. The host handles
eTIMS issuance and submission when required. [KRA VAT guidance](https://www.kra.go.ke/individual/filing-paying/types-of-taxes/value-added-tax)

`kp.SplitAmount(total, feeBps)` divides a total into platform fee and beneficiary
amounts that add up to the exact cent.

## Reconciliation

`client.Reconcile(ctx, tenantID, provider, lines)` compares your settlement
statement with succeeded vault payments. Each line needs an `external_ref`
(receipt/transaction ID), `amount_cents` and optionally `currency`.

Result statuses:

- `matched` — reference, amount and currency agree
- `amount_mismatch` — same reference, different amount
- `currency_mismatch` — same reference and amount, different currency
- `missing_in_vault` — statement line has no matching payment
- `missing_in_statement` — payment has no matching statement line
- `duplicate_in_statement` — the same reference appears twice

Provider names are normalized: `"M-Pesa"`, `"mpesa_daraja"` and the typo
`"mpsea"` all match M-Pesa payments. Unknown provider names, empty statements
and empty tenant IDs are rejected rather than producing a misleading report.

## Auditing

`client.TrialBalance(ctx, tenantID, "KES")` confirms total debits equal total
credits and reports `has_postings` so an empty ledger is not mistaken for a
healthy one. `client.VerifyAuditChain(ctx, tenantID)` verifies the SHA-256 hash
chain of redacted audit entries. When no tenant is given to the low-level
verifier, each tenant's chain is verified independently.
