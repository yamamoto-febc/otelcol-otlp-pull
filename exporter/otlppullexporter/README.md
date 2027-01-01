# OTLP Pull exporter

The `otlp_pull` exporter serves metrics, logs and traces to the [Central receiver](../../receiver/otlppullreceiver/README.md). Signals share a listener but use separate queues and retry policies.

## Configuration

Add `otlp_pull` to the exporters list of each Source pipeline that Central should poll. This [loopback example](../../examples/source.yaml) uses a short timeout and retries indefinitely.

```yaml
exporters:
  otlp_pull:
    endpoint: 127.0.0.1:14317
    timeout: 3s
    retry_on_failure:
      initial_interval: 200ms
      max_interval: 1s
      max_elapsed_time: 0s
```

The listener defaults to plaintext without authentication. For network deployments, restrict access to trusted receivers and configure [TLS and authentication](../../examples/secure-source.yaml). [Protect OTLP ingress separately](../../SECURITY.md).

| Setting | Default | Description |
| --- | --- | --- |
| `endpoint` | `127.0.0.1:14317` | Nonempty TCP address for Pull and ReportResult. |
| `tls`, `auth` | Unset | Server TLS and authenticator extension. |
| `max_recv_msg_size_mib` | `1` | Maximum incoming gRPC request size in MiB. |
| `max_concurrent_streams` | `32` | Maximum concurrent streams per connection. |
| `timeout` | `10s` | Positive timeout for one attempt, including the wait for a receiver and its result. |
| `sending_queue.enabled` | `true` | Queue requests in memory unless `storage` is set. |
| `sending_queue.queue_size` | `128` | Capacity per signal. The default `sizer` counts requests. |
| `sending_queue.num_consumers` | `2` | Workers per signal, up to 64. |
| `sending_queue.block_on_overflow` | `false` | Reject new requests when full. Set to `true` to wait for space. |
| `sending_queue.wait_for_result` | `false` | Return on queue admission. Set to `true` to wait for the result. Incompatible with persistent storage. |
| `retry_on_failure.enabled` | `true` | Retry temporary failures. |
| `retry_on_failure.initial_interval` | `5s` | Initial retry interval. |
| `retry_on_failure.multiplier` | `1.5` | Backoff multiplier. |
| `retry_on_failure.randomization_factor` | `0.5` | Jitter applied to the retry interval. |
| `retry_on_failure.max_interval` | `30s` | Maximum backoff interval. |
| `retry_on_failure.max_elapsed_time` | `5m` | Retry time limit. Set to `0s` for indefinite retries. |

See [Exporter Helper](https://github.com/open-telemetry/opentelemetry-collector/blob/v0.167.0/exporter/exporterhelper/README.md) for batching and other queue and retry options.

## Timeouts and payload limits

Allow time for polling, consumer processing and the result RPC. The example's 3-second timeout can trigger retries before Central reports success. Tune it against measured latency and [receiver timeouts](../../receiver/otlppullreceiver/README.md#configuration). Indefinite retries can grow the backlog.

Split requests upstream to keep each OTLP payload within 4 MiB minus 1 KiB. [Batching by item count](../../examples/batched.yaml) can still exceed this limit.

The exporter returns a temporary error above 64 concurrent pushes per signal, even with the queue disabled. With all three signals at that limit, maximum-size payloads alone can use nearly 768 MiB. Allow extra memory for queued data, connections and gRPC buffers.

## Queue requests and attempts

With the sending queue enabled, the Collector exporter helper owns the request across pushes. OTLP Pull tracks each registered attempt in memory until it ends.

![With batching disabled, the queue worker dispatches request X and the exporter registers attempt A in memory.](queue.svg)

A restart discards every active claim. If the helper recovers a request, the next push registers a new attempt ID. Recovery depends on shutdown timing, retry settings and available storage.

## Persistent queues

### Shutdown and recovery

With retries enabled, the helper keeps an in-flight request for restart when shutdown interrupts retry. If recovery succeeds, the next push registers a new attempt ID.

![Example of successful recovery: request X survives in the persistent queue, but attempt A is discarded and the next push registers a new attempt B.](recovery.svg)

**A clean shutdown can still lose in-flight data.** With retries disabled, cancelling a push can remove the request from storage. The helper also removes requests after a permanent error or when the next retry would exceed the retry deadline. These checks take priority over shutdown.

**A restart can lose accepted requests during recovery.** In Collector v0.167.0, deletion and requeueing use separate transactions. Source review indicates that an interruption between them can lose requests. A read error can also leave the batch deleted. A failed deletion can lead to duplicates on a later restart. The interruption and duplication scenarios remain unreproduced.

Check storage errors and warnings even when startup succeeds. Missing or undecodable records can be skipped. The `Moved items for dispatching back to queue` count can include skipped records. See the [recovery investigation](../../docs/queue-recovery.md#findings-from-source-review).

In the [persistent queue example](../../examples/persistent.yaml), `fsync: true` enables syncing for individual transactions. It cannot make deletion and requeueing atomic. With retries enabled, `retry_on_failure.max_elapsed_time: 0s` allows indefinite send retries, but a retry cannot restore a missing request.

### Storage limits

**A full store can lose accepted requests.** [Persistent queues](../../examples/persistent.yaml) need space for metadata updates during dispatch and recovery.

An [earlier Linux test](../../docs/queue-recovery.md#storage-capacity-experiments) recorded missing requests at the limit, including after restart. Removing the limit after the loss did not recover them.

- Size `queue_size` to reject new work before storage fills. Leave room for database updates, keep `fsync` enabled and test recovery with your request sizes, page size, arrival rate and storage.
- At the limit, reduce intake and pause polling. Check free space before increasing the limit. Avoid restarting at the same limit.
- Compare input IDs with downstream receipts, storage errors, retry logs and exporter counters. Queue size and send failures can both be zero while data is missing.

See [delivery semantics](../../docs/protocol.md#delivery-semantics) for the effects of retries and restarts.

## Known limitations

**Startup can hang in Collector v0.167.0.** If the shared gRPC server fails while components are starting, a fatal report can block startup or rollback. Source review identified this risk. The deadlock has yet to be reproduced in a running Collector. See the [startup investigation](../../docs/collector-startup.md).
