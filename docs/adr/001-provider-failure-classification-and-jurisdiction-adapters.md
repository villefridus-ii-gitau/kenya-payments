# ADR-001: Provider failure classification and jurisdiction adapters

## Status
Accepted.

## Context
Provider declines were indistinguishable from outages, which would open
circuit breakers on ordinary customer behaviour. Country-specific limits and
rails were mixed into core payment logic.

## Decision
- `gateway.ClassifyProviderError` separates business outcomes from outages.
- `jurisdiction` adapters own per-country limits, rails and fail-closed lookups.
- `kyc` levels and a fail-loud provider registry gate money movement.

## Consequences
Retries are only attempted for transient failures. Adding a country requires a
new adapter, not edits to the core flow. Unknown countries and providers deny.
