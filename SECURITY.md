# Security policy

## Security model and trust assumptions

OTLP Pull requires Source and Central to share one trust domain. Source trusts every receiver with access to its listener to read telemetry and report delivery outcomes honestly. A compromised receiver can leak data, suppress delivery or trigger retries even over an authenticated TLS connection.

The diagram shows the scope of TLS with certificate verification and receiver authentication when configured.

![Within one trust domain, TLS and receiver authentication protect the pull connection only. OTLP ingress, metrics endpoints, queue storage, credentials, downstream output and diagnostic data require separate protection.](docs/trust-boundary.svg)

## Security capabilities

OTLP Pull uses the Collector's gRPC configuration for TLS and authentication extensions. Central can verify the Source certificate and supply credentials. With server authentication configured, the Collector checks both RPCs before decoding their requests. The Source listener defaults to plaintext without authentication on loopback.

OTLP Pull validates the signal and tracks each claim in memory. Source accepts a valid result only for an active, claimed attempt. See the [protocol](docs/protocol.md#reportresult).

## Security limitations and non-goals

Attempt IDs correlate results with claims. They do not authorize access. OTLP Pull does not bind a claim to a receiver identity or enforce per-tenant or per-signal permissions. Another receiver with access to the listener and the attempt ID can report the result. Source cannot independently verify that Central processed the data or that a backend stored it.

OTLP Pull provides no network isolation, encryption at rest or diagnostic redaction. Receiver warnings can include endpoints and RPC errors. Consumer errors can appear in span status.

## Deployment responsibilities

Operators must restrict listener access to trusted receivers and choose controls appropriate to the environment. Use TLS with certificate verification and authenticate receivers, or provide equivalent protections in the deployment environment. Use separate exporters and listeners for isolation.

Protect OTLP ingress, metrics endpoints, downstream output, queue directories and credentials separately. Restrict access to logs, traces and test artifacts. Keep sensitive values out of endpoint strings and error messages. Keep credentials, attempt IDs and telemetry out of diagnostics. Use only synthetic data with the debug exporter.

### TLS and Basic authentication

See the `AUTH_DIR` instructions in the [Source](examples/secure-source.yaml) and [Central](examples/secure-central.yaml) examples. These examples protect the pull connection. Source still accepts plaintext OTLP, Central prints detailed payloads and both disable Collector metrics.

## Supported versions

The initial supported release is v0.1.0. Use the same OTLP Pull release for the receiver and exporter. Security fixes and reproducible defects take priority on a best-effort basis.

## Reporting a vulnerability

Keep suspected vulnerabilities out of public issues and pull requests. Include the affected version, impact, a minimal synthetic reproduction and any known mitigation. Remove credentials, customer data, live endpoints and private logs.

Use [GitHub private vulnerability reporting](https://github.com/yamamoto-febc/otelcol-otlp-pull/security/advisories/new).
