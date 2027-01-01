# Contributing to OTLP Pull

Use this guide to report a problem, propose a change or submit a pull request (PR). For repository settings, privileged checks and releases, see the [maintainer guide](docs/maintainer.md).

## Language

Use English for all repository and GitHub contributions, including work produced with AI.

- Commit messages
- PR titles, descriptions and review comments
- Issue titles, descriptions and comments
- Source code comments and repository documentation
- Changelog entries and release notes

Write concise, natural technical English. Avoid boilerplate and decorative formatting. You can discuss the work and report progress to a user in their language.

## Open an issue

For a suspected vulnerability, use the private reporting channel in the [security policy](SECURITY.md). For other issues, use the [issue template](.github/ISSUE_TEMPLATE/issue.md).

- For a bug, describe what you expected and what happened. Include the Collector version, OS, relevant settings, network constraints and connection direction. Give steps to reproduce the problem with synthetic data.
- For a proposal, explain the use case and the change you need. Link to an example or the relevant code or documentation. Discuss bulk changes with maintainers first.

Omit credentials, real payloads and private topology details. State what you verified and what remains uncertain.

## Review your submission

You may use AI to generate code, analyze behavior, write documentation and submit issues or PRs. Disclosure is optional. You are responsible for understanding and reviewing the work yourself. Verify technical claims against the implementation, tests or a reproducible example.

Maintainers may close submissions without further review for unsupported claims, insufficient detail, unsolicited bulk changes or automated submission without human review.

## Analyze and review changes

Before editing, identify the relevant contracts, design decisions, code, configuration and tests.

- The [protocol](docs/protocol.md) defines delivery behavior.
- The [exporter](exporter/otlppullexporter/README.md) and [receiver](receiver/otlppullreceiver/README.md) guides define settings, defaults and operational limits.
- The [architecture decision records (ADRs)](docs/adr/) explain design choices, constraints and non-goals.

Distinguish requirements from implementation details. Identify what should change, what must still hold and how to check both. Flag ambiguities and decisions that need maintainer approval before proceeding.

Update the relevant guide, ADR or code comment when a contract or decision changes. Link to the authoritative explanation. Keep verification in executable tests. Generate test inventories, coverage comparisons and implementation summaries on demand.

Make each test's purpose, dependencies, preconditions and expected outcome clear. For delivery tests, track input IDs separately from attempt IDs because retries get new IDs. Compare configuration defaults exactly, including floating-point values. Review context ownership when changing lifetimes. Check that poll workers survive startup and stop on shutdown, and that exporter shutdown cancels individual pushes.

Review the full diff against the contracts. Look for unintended effects and explain changes in coverage. For each modified test, identify the regression that would make it fail, especially when changing the implementation and test together. Cite evidence and distinguish observations from assumptions.

## Set up the development tools

Install Make and a C compiler for race detection. Make uses the tools on your PATH and respects your Go environment, including `GOWORK` and `GOTOOLCHAIN`.

To match [CI](.github/workflows/ci.yml), review [mise.toml](mise.toml) and [mise.lock](mise.lock), then run `mise install --locked` from the repository root. Activate [mise](https://mise.jdx.dev/) or prefix commands with `mise exec --`. If you manage the tools yourself, run the commands directly.

## Go compatibility

Support the two latest stable series under the [Go release policy](https://go.dev/doc/devel/release#policy). The `go` directive in [go.mod](go.mod) sets the library minimum to the initial release of the older series, currently Go 1.26.0. Keep this minimum and omit the `toolchain` directive. Use a current security-patched release for development and deployment.

Check language features, standard library APIs and dependency requirements against the minimum. Run `make compatibility` with the minimum compiler and the latest patch of each supported series on PATH, one version at a time. CI checks all three and runs its `verify` job once with the pinned mise tools.

If a dependency needs a later patch or series, choose a compatible version or request a maintainer decision. Document any approved exception, its impact and the plan to restore compatibility. See [maintaining the Go baseline](docs/maintainer.md#go-and-dependency-maintenance).

## Run checks

For documentation changes, check links and anchors, verify examples and claims against the relevant sources and run `git diff --check`. For Go changes, run the unit tests, `make verify` and `make lint`. Run each affected suite with its own tags. Report any checks you could not run in the [PR](#submit-a-pull-request).

### Local checks

Run commands from the repository root. Build tags are additive. Use `./integration` for Collector process tests to avoid rerunning component tests.

| Build tag | Command | Scope |
| --- | --- | --- |
| None | `go test ./...` | Unit tests |
| `integration` | `make integration` | Collector processes on loopback with synthetic data |
| `outage` | `make outage` | Failure and recovery during a Central outage |
| `experiment` | `OTLP_PULL_COLLECTOR="$PWD/build/otlp-pull-collector" go test -tags=experiment -count=1 -v ./integration` | Delivery and drain experiments |
| `load` | `go test -tags=load -race -count=1 -v ./...` | Connection churn with `/proc/self/fd` and polling load on Unix |

- Use `make test` for uncached unit tests and `make race` for race detection. Check coverage with `go test -count=1 -cover ./receiver/... ./exporter/...`.
- Run `make verify` to check formatting, run `go vet`, compile the combined suites and verify module dependencies. Run `make lint` on the same code. Linux includes isolation tests in these checks. The [lint configuration](.golangci.yml) checks error paths, result handling, resource cleanup, duration arithmetic and test assertions. Name the specific linter and explain each necessary suppression at the call site. Remove unused suppressions.
- Run `make check` to run `verify` and scan with govulncheck. By default, govulncheck queries the Go vulnerability database over the network. To keep module names local, unpack the [database](https://vuln.go.dev/vulndb.zip) and run `make check VULN_DB=file:///path/to/vulndb`.

### Collector process tests

Run `make build` before process tests and rebuild after changing components or the builder configuration. For `make validate` and `make integration`, install OpenSSL with `req -addext` and Apache `htpasswd` with bcrypt support. Run `make validate` to check example configurations.

The `validate`, `integration` and `outage` targets use `build/otlp-pull-collector` by default. Set `COLLECTOR` to override the path. For direct process tests, set `OTLP_PULL_COLLECTOR` to the absolute binary path. To check delivery across a Central restart, run

```sh
OTLP_PULL_COLLECTOR="$PWD/build/otlp-pull-collector" \
  go test -tags=integration -count=1 -v -run '^TestThreeSignalsAndRestart$' ./integration
```

Use `-run` with `-tags=experiment` to select `TestDelivery` or `TestDrain` individually. For outage tests, set `OTLP_PULL_OUTAGE` to a Go duration of at least five seconds. The Makefile defaults to eight seconds. For example, run `make outage OTLP_PULL_OUTAGE=15s`. Above one minute, only the memory and persistent scenarios run.

### CI and privileged checks

[CI](.github/workflows/ci.yml) runs integration tests on PRs and pushes to `main`. It also runs outage tests on pushes to `main`. Each required process suite must pass at least one test without skips.

For changes that affect network isolation, request the [privileged Linux check](docs/maintainer.md#linux-network-isolation) in your PR. It tests blocked Push connections and Pull delivery. The `isolation` build tag alone only selects the Go tests.

## Protocol and dependency changes

For [protocol](docs/protocol.md) changes, follow the [wire compatibility decision](docs/adr/0003-wire-compatibility.md). Preserve field numbers and enum values. Run `make generate` with protoc, protoc-gen-go and protoc-gen-go-grpc. Commit both generated Go files, check that a second run produces identical output and test both components together.

When changing tool versions, update `mise.toml` and run `mise lock`. Review the download URLs and checksums in [mise.lock](mise.lock) against the upstream releases.

For dependency updates, align the Collector, Contrib and builder release series. Verify the OCB checksum and resolved versions in `go.mod` and `build/go.mod`. Review the generated Collector and rerun the integration tests.

When upgrading exporterhelper or file_storage, check the resolved versions and replacements with `go version -m build/otlp-pull-collector`. Review recovery order, metadata updates, error handling, storage batches and the mapping of `fsync`. Recheck the [recovery investigation](docs/queue-recovery.md) and update the [exporter guide](exporter/otlppullexporter/README.md#persistent-queues) if the risks change.

## Sign off each commit

Read the [Developer Certificate of Origin 1.1](https://developercertificate.org/) and use `git commit -s`. Each `Signed-off-by` trailer must match the author's name and email. Reviewers check every commit and hold changes with missing or inconsistent sign-offs.

Contributions and distribution use the [Apache License 2.0](LICENSE). Preserve third-party attribution and identify the source and license of imported material.

## Submit a pull request

Push a focused branch to your fork and open a PR against `main` using the [PR template](.github/pull_request_template.md).

- **Change** — Explain the problem, the change and why it works. Link the related issue if available. Note any impact on delivery, defaults or wire compatibility.
- **Verification** — List the checks you ran, their results and any limitations. Name each skipped check, explain why you could not run it and flag any follow-up for a maintainer. For example, “I could not run the isolation suite without a disposable Linux host. Please run it on this PR's latest commit.”

Review the diff and CI results after each update. A maintainer reviews external contributions before merging.
