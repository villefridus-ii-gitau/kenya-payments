# SDKs (`kenya-payments`)

- **Go (module root, recommended)**: `import kp "github.com/kenya-payments/kenya-payments"` —
  `kp.NewMemoryClient`, `kp.NormalizePhone`, `kp.FromMajor`, `kp.CalculateVAT`,
  `client.STKPush`, `client.TrialBalance`, `client.VerifyAuditChain`, `kp.Mount`.
  All types are aliases of the internal packages, and `example_test.go` is a runnable guide.
- **Go (`sdk/go`, compatibility facade)**: `sdk.NewHub`, `sdk.Mount`, `sdk.NewVerifier`.
- **Python (`sdk/python`)**: Zero-dependency `KenyaPaymentsClient` with methods for every predefined route (payments, invoices, payouts, ledger, reconciliation, all M-Pesa/Airtel rails and audit), plus `kes_to_cents`, `cents_to_kes`, `calculate_kenya_vat`, `normalize_provider`, `normalize_route_category` and a route table mirroring `routes.AllRoutes()`.
- **TypeScript (`sdk/typescript`)**: Zero-dependency `KenyaPaymentsClient` with the same full route coverage, plus `kesToCents`, `centsToKes`, `calculateKenyaVat`, `normalizeProvider`, `normalizeRouteCategory` and the mirrored route table.
