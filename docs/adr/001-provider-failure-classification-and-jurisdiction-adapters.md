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
- Host applications can use `kyc` and `jurisdiction` before calling the engine.
  The engine applies its rail-specific validation on dispatch.

## Consequences
The classifier identifies failures eligible for a retry when the provider can
deduplicate the request. Engine reservations hold an uncertain dispatch for
reconciliation. The policy registries reject unknown countries and providers
when the host calls them.
