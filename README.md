# OTLP Pull for OpenTelemetry Collector

## Overview

OTLP Pull lets the receiving OpenTelemetry Collector (Central) connect to the sending Collector (Source). Use it for low to moderate telemetry volumes when only Central can initiate the connection. If Source can reach Central, use OTLP push.

OTLP Pull carries standard OpenTelemetry Protocol (OTLP) payloads over its own pull protocol outside the official OTLP specification. Standard OTLP clients cannot communicate directly with the pull endpoint.

[![The network blocks OTLP push from Source to Central. With OTLP Pull, Central connects to Source and receives telemetry in the response.](docs/otlp-push-and-pull.webp)](docs/otlp-push-and-pull.webp)

> [!IMPORTANT]
> OTLP Pull is experimental. The receiver and exporter have Development stability for metrics, logs and traces.

## Usage

Add the [exporter](exporter/otlppullexporter/README.md) to the Source pipeline and the [receiver](receiver/otlppullreceiver/README.md) to the corresponding Central pipeline. The following snippets illustrate Collectors running on separate hosts. For network deployments, restrict access to trusted receivers and follow the [security policy](SECURITY.md).

[![An application sends telemetry to Source's OTLP receiver. Central's otlp_pull receiver polls Source's otlp_pull exporter for queued telemetry. Central's OTLP exporter forwards it to the backend.](docs/otlp-pull-architecture.webp)](docs/otlp-pull-architecture.webp)

**Source** serves queued telemetry on a fixed address.

```yaml
exporters:
  otlp_pull:
    endpoint: 192.0.2.10:14317 # Listen address of the otlp_pull exporter
    # Configure TLS and authentication as needed.
```

**Central** connects to the exporter on Source and polls for telemetry.

```yaml
receivers:
  otlp_pull:
    endpoint: 192.0.2.10:14317 # Address of the otlp_pull exporter
    # Configure TLS and authentication as needed.
```

See the complete [Source](examples/secure-source.yaml) and [Central](examples/secure-central.yaml) examples for all three signals with TLS and authentication.

## Behavior and limitations

- **Connectivity.** Central initiates gRPC calls. The network must allow return traffic. Both `Pull` and `ReportResult` must reach the same Source process. Use the same OTLP Pull revision at both ends.
- **Payload size.** Each serialized OTLP export request must fit within 4 MiB − 1 KiB. See the [exporter payload limits](exporter/otlppullexporter/README.md#timeouts-and-payload-limits).
- **Delivery.** Delivery is best effort. Retries can duplicate telemetry and failures can lose it. Avoid workloads such as billing or auditing that require complete, unique records.
- **Acceptance.** Central reports `ACCEPTED` when the next consumer returns success. This gives no assurance of backend delivery or durable storage. An asynchronous Batch Processor can return success before data reaches a persistent exporter queue.
- **Persistence.** Source queues requests in memory by default. A restart discards them. A [persistent queue](exporter/otlppullexporter/README.md#persistent-queues) can recover requests, but storage exhaustion and recovery errors can still cause loss.

If Central needs batching and persistent admission, consider batching in the downstream exporter's sending queue. In Collector v0.167.0, the exporter helper writes the request and queue metadata to persistent storage before returning success on admission. Batching follows admission. Recovery still has the limits above. See the [delivery semantics](docs/protocol.md#delivery-semantics).

## Installation

### Build from a release

Install [OpenTelemetry Collector Builder (OCB)](https://github.com/open-telemetry/opentelemetry-collector-releases) v0.167.0 and a security-patched Go release that meets the minimum in [go.mod](go.mod).

Clone the release tag and generate an OCB configuration for that version. Use the same tag for the checkout and the generated configuration. The script removes the local replacement so OCB fetches the published module.

```sh
git clone --depth 1 --branch v0.1.0 https://github.com/yamamoto-febc/otelcol-otlp-pull.git otlp-pull
mkdir collector
cd collector
sh ../otlp-pull/scripts/release-builder.sh v0.1.0 > builder.yaml
ocb --config builder.yaml
```

For a later release, use its tag in both commands. The Collector binary is written to `build/otlp-pull-collector`.

### Build from a local checkout

Install Make. We recommend [mise](https://mise.jdx.dev/) for the Go and OCB versions in [mise.toml](mise.toml). From the repository root, run the following command to build both components. With automatic installation enabled, mise installs only these two tools.

```sh
mise exec go github:open-telemetry/opentelemetry-collector-releases -- make
```

If you already have Go and [OCB](https://github.com/open-telemetry/opentelemetry-collector-releases) on your PATH, run `make` directly. Use Go at or above the minimum in [go.mod](go.mod) and match OCB to the Collector version in [builder.yaml](builder.yaml). For deployments, use a security-patched Go release.

The build produces `build/otlp-pull-collector`.

To validate the examples, install OpenSSL with `req -addext` and Apache `htpasswd` with bcrypt support. Run `make validate`.

### Collector versions

| Dependency | Reference build |
| --- | --- |
| Collector and Contrib | 0.167.0 |
| Stable Collector modules | 1.73.0 |

## Try it locally

Use the [Docker Compose demo](examples/docker-compose/README.md) to explore all three signals in Grafana and watch Source's queues fill and drain across a Central restart.

From the repository root, start Source and Central in separate terminals. Use synthetic data only. The debug exporter prints payloads.

```sh
./build/otlp-pull-collector --config examples/source.yaml
```

```sh
./build/otlp-pull-collector --config examples/central.yaml
```

In a third terminal, use mise to run Go and send a synthetic trace to the Source OTLP/gRPC endpoint. If Go is already on your PATH, you can omit `mise exec go --`.

```sh
mise exec go -- go run github.com/open-telemetry/opentelemetry-collector-contrib/cmd/telemetrygen@v0.167.0 \
  traces --otlp-insecure --otlp-endpoint 127.0.0.1:4317 --traces 1 --service otlp-pull-demo
```

In Central's debug output, look for `service.name: Str(otlp-pull-demo)` and the spans below it. Stop both Collectors with Ctrl+C.

## Documentation

- [Exporter configuration](exporter/otlppullexporter/README.md) and [receiver configuration](receiver/otlppullreceiver/README.md)
- [Protocol and delivery semantics](docs/protocol.md) and [architecture decisions](docs/adr/)
- [Security policy](SECURITY.md) and [integration tests](CONTRIBUTING.md#run-checks)

### Complete examples

| Example | Configuration |
| --- | --- |
| [source](examples/source.yaml) and [central](examples/central.yaml) | Plaintext on loopback with an in-memory queue. |
| [multi](examples/multi.yaml) | Poll two Sources. Set `SOURCE` and `SECOND_SOURCE` to distinct endpoints. |
| [batched](examples/batched.yaml) | Batch by item count on Source. |
| [persistent](examples/persistent.yaml) | Set a separate `QUEUE_DIR` for each Source. Review [storage limits](exporter/otlppullexporter/README.md#persistent-queues) before use. |
| [secure-source](examples/secure-source.yaml) and [secure-central](examples/secure-central.yaml) | Use TLS and Basic authentication for the pull connection. Set [`AUTH_DIR`](SECURITY.md#tls-and-basic-authentication). |

## Contributing

See the [contributor guide](CONTRIBUTING.md) for issues, pull requests and [local checks](CONTRIBUTING.md#run-checks). The [maintainer guide](docs/maintainer.md) covers repository settings, privileged checks and releases.

## License

Copyright (c) 2027 Kazumichi Yamamoto.

Licensed under the [Apache License 2.0](LICENSE).
