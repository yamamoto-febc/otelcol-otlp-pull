# Match each delivery attempt to one unary Pull

**Status** — Accepted, recorded retrospectively

**Decision date** — Unknown

**Recorded** — 2026-12-27

## Context

Multiple receivers can poll one Source. Each exporter call needs an outcome even if the receiver disconnects after claiming the request.

A stream would require both sides to track outstanding work across disconnects. A blocking Pull could reduce empty responses but would need rules for matching waiting callers to new attempts and cancelling them on shutdown.

## Decision

Use two unary RPCs over reusable gRPC connections. Pull claims one eligible attempt or returns empty immediately. Receivers wait between empty polls.

Source checks eligibility and claims the attempt under one mutex to prevent duplicate claims. The same process must handle ReportResult because it owns the claim. The first valid result, timeout or cancellation ends the attempt.

## Consequences

If a receiver disconnects after claiming work, Source may wait until expiry. A retry can overlap a slow consumer. One receiver can claim an entire burst.

Revisit immediate responses if polling traffic or idle latency becomes unacceptable. Compare alternatives under cancellation, shutdown and contention.

## Evidence

- [Attempt ownership and cancellation](../../exporter/otlppullexporter/attempt.go)
- [Receiver polling loop](../../receiver/otlppullreceiver/poller.go)
- [Concurrent claims](../../exporter/otlppullexporter/attempt_test.go)
- [Failure scenarios](../../integration/fault_test.go)
