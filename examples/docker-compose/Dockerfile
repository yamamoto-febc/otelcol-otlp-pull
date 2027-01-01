FROM golang:1.27.5-bookworm AS build

# Match mise.toml and the Linux checksums in mise.lock.
ARG TARGETARCH
RUN case "$TARGETARCH" in \
      amd64) checksum=bb5e1b4156bc4224cbddfd03e9242ec537c92e18f537043f0d5d8884975ec637 ;; \
      arm64) checksum=76b4db5b61ab2ad3ef2fda710b77635cdb4eae13082411f4e597f4cdffc94e5f ;; \
      *) exit 1 ;; \
    esac && \
    curl -fsSL "https://github.com/open-telemetry/opentelemetry-collector-releases/releases/download/cmd/builder/v0.167.0/ocb_0.167.0_linux_${TARGETARCH}" -o /usr/local/bin/ocb && \
    echo "$checksum  /usr/local/bin/ocb" | sha256sum -c - && \
    chmod +x /usr/local/bin/ocb

ENV GOWORK=off GOTOOLCHAIN=local CGO_ENABLED=0 GOPRIVATE=github.com/yamamoto-febc/otelcol-otlp-pull
WORKDIR /src
COPY builder.yaml go.mod go.sum ./
COPY exporter/otlppullexporter/ exporter/otlppullexporter/
COPY receiver/otlppullreceiver/ receiver/otlppullreceiver/
COPY internal/wire/ internal/wire/
# The generated build/go.mod resolves the local module through its parent.
RUN ocb --config builder.yaml

FROM busybox:1.37.0
COPY --from=build /src/build/otlp-pull-collector /usr/local/bin/
RUN mkdir /queue && chown 10001:10001 /queue
USER 10001:10001
ENTRYPOINT ["/usr/local/bin/otlp-pull-collector"]
