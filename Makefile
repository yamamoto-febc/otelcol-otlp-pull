PROTO := internal/wire/otlp_pull.proto
COLLECTOR ?= build/otlp-pull-collector
OTLP_PULL_OUTAGE ?= 8s
TEST_TAGS := integration,outage,experiment,isolation,load

.DEFAULT_GOAL := build
.PHONY: build generate lint verify check compatibility test race integration outage isolation validate

build:
	ocb --config builder.yaml

generate:
	protoc --go_out=. --go_opt=paths=source_relative \
		--go-grpc_out=. --go-grpc_opt=paths=source_relative $(PROTO)

lint:
	golangci-lint run --build-tags=$(TEST_TAGS) ./...

verify:
	@set -e; files=$$(gofmt -l receiver exporter integration internal); \
	if [ -n "$$files" ]; then echo "$$files" >&2; exit 1; fi
	go vet -tags=$(TEST_TAGS) ./...
	@set -eu; tmp=$$(mktemp -d); trap 'rm -rf "$$tmp"' EXIT; \
		go test -c -tags=$(TEST_TAGS) -o "$$tmp/" ./...
	go mod verify
	go mod tidy -diff

check: verify
	govulncheck $(if $(VULN_DB),-db "$(VULN_DB)") ./...

compatibility:
	go build -mod=readonly ./...
	go test -mod=readonly -count=1 ./...

test:
	go test -count=1 ./...

race:
	go test -race -count=1 ./...

integration:
	OTLP_PULL_COLLECTOR="$(abspath $(COLLECTOR))" \
		go test -race -count=1 -v -tags=integration ./integration

outage:
	OTLP_PULL_COLLECTOR="$(abspath $(COLLECTOR))" OTLP_PULL_OUTAGE="$(OTLP_PULL_OUTAGE)" \
		go test -race -count=1 -v -tags=outage ./integration

isolation:
	bash integration/linux-network.sh

validate:
	@set -eu; \
	umask 077; \
	tmp=$$(mktemp -d); \
	trap 'rm -rf "$$tmp"' EXIT; \
	export AUTH_DIR="$$tmp" QUEUE_DIR="$$tmp/queue"; \
	mkdir "$$QUEUE_DIR"; \
	openssl req -x509 -newkey rsa:2048 -nodes -days 1 -subj /CN=localhost \
		-addext subjectAltName=IP:127.0.0.1 -keyout "$$tmp/server.key" -out "$$tmp/server.pem"; \
	openssl rand -hex 24 > "$$tmp/password"; \
	htpasswd -niB central < "$$tmp/password" > "$$tmp/htpasswd"; \
	for config in examples/*.yaml; do \
		echo "Validating $$config"; \
		"$(COLLECTOR)" validate --config "$$config"; \
	done
