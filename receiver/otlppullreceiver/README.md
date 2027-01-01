# OTLP Pull receiver

The `otlp_pull` receiver polls [Source exporters](../../exporter/otlppullexporter/README.md) for metrics, logs and traces.

## Configuration

Add `otlp_pull` to the receivers list of each Central pipeline that should poll Source. This [example](../../examples/central.yaml) uses plaintext on loopback.

```yaml
receivers:
  otlp_pull:
    endpoint: 127.0.0.1:14317
    tls:
      insecure: true
    poll_interval: 200ms
```

For network deployments, verify the server certificate and authenticate Central. See the [TLS and Basic authentication example](../../examples/secure-central.yaml).

| Setting | Default | Description |
| --- | --- | --- |
| `endpoint` | Unset | Address of one Source. |
| `endpoints` | Unset | List of 1–64 distinct Source addresses. See [multi.yaml](../../examples/multi.yaml). |
| `poll_interval` | `1s` | Wait after an empty response or an error. Poll again immediately after a successful exchange with data. |
| `timeout` | `5s` | Separate timeout for each of Pull, consumer processing and ReportResult. |
| `tls.insecure` | `false` | Set to `true` to disable TLS. |
| `auth` | Unset | Client authenticator extension. |

Set either `endpoint` or `endpoints`. Addresses must be nonempty. An empty list counts as unset. Both durations must be positive.

## Polling

Each signal and endpoint pair has its own connection and sequential poll loop. An unavailable Source does not block the other loops.

The [multi-Source example](../../examples/multi.yaml) enables all three signals for two endpoints, so Central runs six independent poll loops, each with its own gRPC client connection. Blue arrows show RPC direction; red dashed paths show failed RPCs to an unavailable Source, not established connections.

![Six independent poll loops on Central, three per endpoint. RPCs to Source A fail while the three loops for Source B continue polling.](polling.svg)

### When does a loop poll again?

Each loop starts a fresh timeout for each RPC and for consumer processing. After a successful ReportResult RPC, the loop polls again immediately regardless of whether it reported ACCEPTED, RETRYABLE or PERMANENT. The diagram shows the normal polling loop while Central is running.

```mermaid
flowchart TB
    pull[Pull] -->|Nonempty attempt ID| process[Validate and process payload]
    process --> report[ReportResult]
    report -->|RPC succeeds, any result| pull
    pull -->|Empty response or error| wait[Wait for poll_interval]
    report -->|RPC error| wait
    wait --> pull
```

### Fan-out and retries

When the Collector sends a request to multiple consumers, Central reports one result for the attempt. If Source records `PERMANENT`, it stops retrying the request even if another consumer failed temporarily. A retry after `RETRYABLE` can deliver the same data again to consumers that already accepted it.

The next `Pull` asks for available work. Source's retry policy determines whether it offers the same request again. See [ReportResult](../../docs/protocol.md#reportresult) for how Central classifies combined errors.

### Deployment patterns

Central receivers can use fixed assignments or share a Source. When receivers share a Source, they compete to claim each attempt; this is not broadcast, and work distribution is not guaranteed to be fair.

![Fixed assignments and a shared Source preserve routing to the same Source process. A multi-backend endpoint can send Pull to one Source and ReportResult to another, resulting in NotFound.](routing.svg)

Use fixed endpoints. Both RPCs must reach the same Source process. A load balancer or a DNS name that resolves to multiple Source instances can route `ReportResult` to a process that never handled `Pull`. The default gRPC balancer is `round_robin`.

For fixed assignments, give each receiver a separate Source endpoint. See [delivery semantics](../../docs/protocol.md#delivery-semantics) for retries and late results.
