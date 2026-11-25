# SDKs (`kenya-payments`)

- **Go (module root, recommended)**: `import kp "github.com/kenya-payments/kenya-payments"` —
  `kp.NewMemoryClient`, `kp.NormalizePhone`, `kp.FromMajor`, `kp.CalculateVAT`,
  `client.STKPush`, `client.TrialBalance`, `client.VerifyAuditChain`, `kp.Mount`.
  All types are aliases of the internal packages, and `example_test.go` is a runnable guide.
- **Go (`sdk/go`, compatibility facade)**: `sdk.NewHub`, `sdk.Mount`, `sdk.NewVerifier`.
- **Python (`sdk/python`)**: Zero-dependency `KenyaPaymentsClient`, `kes_to_cents`, `cents_to_kes`, `calculate_kenya_vat`.
- **TypeScript (`sdk/typescript`)**: Zero-dependency `KenyaPaymentsClient`, `kesToCents`, `centsToKes`.
