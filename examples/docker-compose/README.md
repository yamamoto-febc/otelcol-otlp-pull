# OTLP Pull with Docker Compose

Watch metrics, logs and traces flow through two OpenTelemetry Collectors. Stop the receiving Collector (Central) to see the sending Collector (Source) buffer requests, then restart Central to drain the queues.

**Use synthetic data on a trusted local machine only.** This demo uses plaintext OTLP and OTLP Pull without authentication. Grafana allows anonymous access. Only Grafana is published on the host, at `127.0.0.1:3000`. The Compose networks group services but allow traffic in both directions. See the [security policy](../../SECURITY.md) and the [Linux network isolation test instructions](../../docs/maintainer.md#linux-network-isolation).

## Start the demo

Use a checkout of this repository, Docker with BuildKit and Compose v2 or later on amd64 or arm64, and a free local port 3000. The first build downloads images, the OpenTelemetry Collector Builder (OCB) and Go modules. Compose builds one image from the local components using [builder.yaml](../../builder.yaml).

Run these commands from the repository root.

```sh
cd examples/docker-compose
docker compose up --build -d
```

Three telemetrygen services send data to Source over OTLP/gRPC on the `ingress` network. On the `collection` network, Central polls Source every 200 ms when idle and forwards data to Grafana LGTM over OTLP/gRPC. LGTM routes the signals to Prometheus, Loki and Tempo. Its Prometheus also scrapes both Collectors every five seconds.

## Check delivery

Open [OTLP Pull Overview](http://127.0.0.1:3000/d/otlp-pull-overview/otlp-pull-overview) in Grafana. If prompted, sign in with `admin` and `admin`. You can also find the dashboard under **Dashboards**. Wait for both Collectors to show **Up** and for the send and receive rates to appear.

In **Explore**, select each data source and run the corresponding query over the last five minutes.

| Data source | Query |
| --- | --- |
| Prometheus (PromQL) | `gen{service_name="otlp-pull-demo"}` |
| Loki (LogQL) | `{service_name="otlp-pull-demo"}` |
| Tempo (TraceQL) | `{ resource.service.name = "otlp-pull-demo" }` |

Open a matching trace to see the `lets-go` root span. The generators each target a rate of one per second with batching disabled. A request can contain multiple items, so item rates can differ from queue growth.

## Watch the queues

With the dashboard open, stop Central for about 30 seconds.

```sh
docker compose stop central
```

Central should show **Down**. Source keeps accepting input and the three queue lines rise. Each queue holds up to 128 requests, including requests in progress. A full queue rejects new requests.

```sh
docker compose start central
```

Watch the queues return to their previous level as Central catches up. The rates use a 30-second window, so the recovery burst can remain visible after the queues drain. Gaps indicate missing samples. The **Source failures per second** panel shows separate rates for items the queue rejected (Enqueue) and items that failed during export (Send). Each series can be absent until its first failure. These counters cannot measure retry attempts or final data loss.

Telemetrygen keeps running after export errors, including when Source restarts or its queue fills. Failed exports can leave gaps in the generated data.

Central disables its downstream queue and retries for this demo. It waits for the OTLP response and reports temporary failures to Source, which retries indefinitely. Acceptance by Central or LGTM does not guarantee backend persistence. Delivery is best effort and can include duplicates or losses. See [delivery semantics](../../docs/protocol.md#delivery-semantics) and [persistent queue limits](../../exporter/otlppullexporter/README.md#persistent-queues).

## Stop or reset

Remove the containers and networks while keeping Source's queue and LGTM's data in named volumes.

```sh
docker compose down
```

To delete both volumes and start fresh, add `-v`.

```sh
docker compose down -v
```

The [Prometheus configuration](prometheus.yaml) adapts the [Grafana LGTM 0.44.0 defaults](https://github.com/grafana/docker-otel-lgtm/blob/v0.44.0/docker/prometheus.yaml) under the [Apache License 2.0](../../LICENSE) by adding the two Collector scrape targets.
