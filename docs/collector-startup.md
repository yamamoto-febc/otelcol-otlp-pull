# Fatal server errors during Collector startup

**A shared gRPC server failure could deadlock Collector v0.167.0 during startup.** Code inspection identified the following sequence. We have yet to reproduce it in a running Collector.

## Source analysis

1. [Graph.StartAll](https://github.com/open-telemetry/opentelemetry-collector/blob/v0.167.0/service/internal/graph/graph.go) reports `StatusStarting` before calling the exporter. The first signal starts `Serve` before its helper finishes starting. An unexpected `Serve` error triggers a synchronous `StatusFatalError` report through the host wrapper.
2. The public [`Reporter.Report` documentation](https://github.com/open-telemetry/opentelemetry-collector/blob/v0.167.0/component/componentstatus/status.go) describes component reports as occurring after start and before shutdown. Internally, the [v0.167.0 status reporter](https://github.com/open-telemetry/opentelemetry-collector/blob/v0.167.0/service/internal/status/status.go) accepts a fatal transition from both `StatusStarting` and `StatusOK`. It holds its mutex while calling the [host](https://github.com/open-telemetry/opentelemetry-collector/blob/v0.167.0/service/internal/graph/host.go). After notifying extensions, the host sends the error on an unbuffered channel.
3. [Collector.Run](https://github.com/open-telemetry/opentelemetry-collector/blob/v0.167.0/otelcol/collector.go) first receives from that channel after startup succeeds. If the send is already waiting, `Graph.StartAll` needs the same mutex to report the result of `Start` or start the next component. Startup and the send each wait for the other.

If the helper fails to start, rollback can block even earlier. The last signal waits for the server goroutine to finish, and that goroutine closes its completion channel only after the report returns. `Collector.Shutdown` waits for `Run` and cannot break either cycle. A synchronous listener setup error returns directly from `Start`. Once the control loop is receiving, a single fatal report can complete and trigger shutdown.

## Proposed Collector changes

The cycle can also occur within the documented reporting window. After the exporter's `Start` succeeds and the Collector reports `StatusOK`, a fatal report can still hold the mutex while another component is starting. Delaying the report until the exporter's `Start` returns would leave this case unresolved. The fix depends on the Collector. The Collector should accept fatal reports throughout startup, reload and shutdown without blocking the status reporter. One option is to retain the first fatal error for the active service and signal shutdown with a nonblocking notification. This preserves extension notifications and avoids a full channel blocking a second report. The Collector would need to handle pending errors during failed startup and prevent an old service's notification from carrying over to its replacement.

## Test coverage

[TestStartRollbackWaitsForFatalReport](../exporter/otlppullexporter/lifecycle_test.go) uses a blocking test host to verify that rollback waits for fatal reporting. A permanent listener failure can trigger the synchronous report in [server.go](../exporter/otlppullexporter/server.go). The test isolates the wait in the exporter. Reproducing the full Collector deadlock remains open.
