# Upgrade both ends of the wire protocol together

**Status** — Accepted, recorded retrospectively

**Decision date** — 2026-12-27 for the package name and same-version policy

**Recorded** — 2026-12-27

## Context

gRPC routes calls by fully qualified service and method name. Changing the service name breaks interoperability even if Protobuf field numbers stay the same. Mixed versions would require testing each supported pairing.

## Decision

Use `otlppull.v1.OTLPPullService` without capability negotiation. Ship both components in one Go module and deploy the same release at both ends.

Preserve field numbers and enum values. Use unused field numbers for additions and reject unknown enum values. Introduce a new service version for changes in meaning or new required fields.

## Consequences

Coordinated upgrades limit the combinations to test and make delivery contract changes explicit.

Revisit mixed versions if operators need rolling upgrades across independently managed Collectors. Define supported pairs and test both upgrade directions first.

## Evidence

- [Protobuf service and message definitions](../../internal/wire/otlp_pull.proto)
- [Collector build manifest](../../builder.yaml)
- [Protocol behavior](../protocol.md)
- [TestLegacyRPC](../../exporter/otlppullexporter/pressure_test.go) checks that both legacy methods return `Unimplemented`.
