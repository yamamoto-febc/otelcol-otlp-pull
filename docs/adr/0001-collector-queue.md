# Reuse the Collector queue, retry policy, and timeout

**Status** — Accepted, recorded retrospectively

**Decision date** — Unknown

**Recorded** — 2026-12-27

## Context

Source needs to hold requests until a receiver polls it. The receiver can observe the next consumer's result directly. A downstream failure can still occur after that call.

## Options

The following comparison is retrospective. The decision record establishes the choice and delivery boundary. It leaves the original weighting of these trade-offs open.

- **Collector exporter helper (selected).** Reuse the Collector's queue, storage integration, retry policy, timeouts and optional batching. This keeps delivery state and recovery within the existing exporter lifecycle. Retention follows queue and retry settings. Operators have no independent replay mechanism.
- **Separate SQLite spool.** Define retention, durable admission and replay independently of the Collector queue. This would expand the project into database management, delivery state and recovery. The spool would need its own rules for acknowledging, retaining and replaying data and integration with Collector shutdown and retries.

## Decision

Use the Collector exporter helper. Operators can choose memory or persistent storage. Reusing the helper keeps queue maintenance with the Collector and lets OTLP Pull focus on matching requests to receivers.

Use the next consumer's success as the delivery boundary because it is the last outcome the receiver can observe directly.

## Consequences

The Collector manages storage and retry policy. A lost result can trigger a duplicate. Shutdown can discard in-flight requests, especially with retries disabled. A full store can prevent dispatch or recovery. Even after queue admission, a restart can lose requests between deletion and requeueing. See the [exporter guide](../../exporter/otlppullexporter/README.md#persistent-queues) and [recovery investigation](../queue-recovery.md).

Revisit a separate spool if deployments need independent retention, replay or durable acceptance. Define the recovery guarantees and maintenance costs first.

## Evidence

- [Exporter helper options](../../exporter/otlppullexporter/server.go)
- [Queue and retry tests](../../exporter/otlppullexporter/metrics_test.go)
- [Storage capacity tests](../../integration/storage_test.go)
- [Delivery semantics](../protocol.md#delivery-semantics)
