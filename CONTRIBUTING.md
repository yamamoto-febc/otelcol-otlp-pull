# Contributing to OTLP Pull

## Review your submission

You may use AI to generate code, analyze behavior, write documentation and submit issues or pull requests. You do not need to disclose AI use.

You are responsible for what you submit. Before submitting, make sure you understand the work, review it yourself and verify technical claims against the implementation, tests or a reproducible example. Report what you checked and any limitations. Discuss bulk changes with maintainers first.

Maintainers may close submissions without further review for unsupported claims, insufficient detail, unsolicited bulk changes or automated submission without human review.

## Analyze and review changes

Before editing, identify the decision and constraints in the [ADRs](docs/adr/), the expected behavior in the [protocol](docs/protocol.md) and component guides, and the affected code, configuration and tests. Distinguish intended requirements from implementation details. Flag ambiguity that affects a design choice and identify decisions that need maintainer approval.

State which behaviors must hold, which should change and how to verify both. Make each test's purpose, preconditions and expected outcome clear. Keep dependencies explicit.

During review, compare the diff with the design and behavioral contracts. Look for unintended effects and explain any change in verification scope. Check that modified tests still catch the relevant regression, especially when implementation and tests change together. Passing tests alone cannot establish that the contract holds. Cite the relevant sources and distinguish observations from assumptions.

Keep decisions, constraints and non-goals in existing ADRs or comments, contracts in the relevant guides, and verification in executable tests. Generate test inventories, coverage comparisons and implementation summaries on demand.

## Propose a change

For a bug report, describe the network constraint, connection direction and steps to reproduce the behavior with synthetic data. Include the Collector version, OS and relevant settings. Remove credentials, payloads and private topology details. Follow the [security policy](SECURITY.md) for suspected vulnerabilities.

Keep pull requests focused. Explain changes to delivery, defaults or wire compatibility. Include test results and limitations. In delivery tests, track input IDs separately from attempt IDs because retries get new IDs.

## Set up the development tools

Install Make and a C compiler for race detection. Make uses the tools on your PATH and respects your Go environment, including `GOWORK` and `GOTOOLCHAIN`.

We recommend [mise](https://mise.jdx.dev/) to match the [CI workflow](.github/workflows/ci.yml). Review [mise.toml](mise.toml) and [mise.lock](mise.lock), then run `mise install --locked` from the repository root. Activate mise in your shell or prefix each command below with `mise exec --`. If you manage the tools yourself, run the commands directly.

## Go compatibility

Support the two latest stable series under the [Go release policy](https://go.dev/doc/devel/release#policy). Set the `go` directive to the older series' initial release (currently 1.26.0). This is the library compatibility floor. Use a current security-patched release for development and deployment. Pin the development toolchain in mise and omit the `toolchain` directive.

Run `make compatibility` with the minimum compiler and the latest patch of each supported series on PATH. The [CI workflow](.github/workflows/ci.yml) pins all three versions and runs the full checks once with mise. Update the patch pins as releases arrive. Review the floor when a new series becomes stable and update go.mod, the CI matrix, the CI check for the Go directive and this policy together.

Check dependency requirements before upgrading. If a dependency needs a later patch or series, select a compatible version or request an explicit maintainer decision. Document any approved exception, its impact and the plan to restore the policy.

## Run checks

Run `go test ./...` from the repository root for unit tests. Use `make test` for an uncached run and `make race` for race detection with a C compiler. Go selects additional suites by build tag. CI checks for skips and requires at least one passing test per required process suite. Tags are additive, so use `./integration` for Collector tests to avoid rerunning the component tests.

| Build tag | Command | Scope |
| --- | --- | --- |
| None | `go test ./...` | Unit tests |
| `integration` | `make integration` | Collector processes on loopback with synthetic data |
| `outage` | `make outage` | Failure and recovery during a Central outage |
| `experiment` | `OTLP_PULL_COLLECTOR="$PWD/build/otlp-pull-collector" go test -tags=experiment -count=1 -v ./integration` | Delivery and drain experiments |
| `load` | `go test -tags=load -race -count=1 -v ./...` | Connection churn and, on Unix, polling load |
| `isolation` | `make isolation` | Linux network isolation with a blocked Push control and Pull delivery |

Running `make` builds the Collector. Rebuild after changing components or the builder configuration. The `validate`, `integration` and `outage` targets use `build/otlp-pull-collector` by default. Set `COLLECTOR` to override this path. For validation and integration tests, install OpenSSL with `req -addext` and Apache `htpasswd` with bcrypt support.

For direct process tests, set `OTLP_PULL_COLLECTOR` to the absolute binary path. For example, to check delivery across a Central restart, run

```sh
OTLP_PULL_COLLECTOR="$PWD/build/otlp-pull-collector" \
  go test -tags=integration -count=1 -v -run '^TestThreeSignalsAndRestart$' ./integration
```

Use `-run` with `-tags=experiment` to select `TestDelivery` or `TestDrain` individually. For outage tests, set `OTLP_PULL_OUTAGE` to a Go duration of at least five seconds. The Makefile defaults to eight seconds. For example, run `make outage OTLP_PULL_OUTAGE=15s`. Above one minute, only the memory and persistent scenarios run.

Run `make isolation` only after reviewing the commit and the disposable Linux host. Build the Collector at the default path first. Use a non-root account distinct from UID 65534 with sudo access, `unshare`, `ip`, `nft`, `setpriv` and Python 3. The [script](integration/linux-network.sh) creates a network namespace, restricts outbound connections from the Source UID and supplies the isolated Source launcher. The tag alone only selects Go tests.

To run [Linux network isolation](.github/workflows/isolation.yml) manually in GitHub Actions, select a branch under **Run workflow**. The job checks out the commit at the tip of that branch when you start the run (`github.sha`). Grant repository write access only to trusted users because they can run branch code with sudo access on the disposable runner.

- Run `make verify` to check formatting, vet and compile the combined test suites, and verify the module dependencies. Run `make lint` to lint the same code. Linux includes the isolation tests. The [lint configuration](.golangci.yml) checks error paths, result handling, resource cleanup, duration arithmetic and test assertions. Use a specific linter name and explain each necessary suppression at the call site. Remove unused suppressions.
- Check coverage with `go test -count=1 -cover ./receiver/... ./exporter/...`.
- Run `make check` to run `verify` and scan with govulncheck. By default, govulncheck queries the Go vulnerability database over the network. To keep module names local, unpack the [database](https://vuln.go.dev/vulndb.zip) and run `make check VULN_DB=file:///path/to/vulndb`. Refresh the database before release.

Keep `go vet` in `make verify`. Review context ownership explicitly. Poll workers outlive startup and exporter shutdown cancels individual pushes. Check that both lifetimes end correctly. Compare configuration defaults exactly in tests, including floating-point values.

## Protocol and dependency changes

For [protocol](docs/protocol.md) changes, preserve field numbers and enum values. Run `make generate` with protoc, protoc-gen-go and protoc-gen-go-grpc. Commit both generated Go files, check that a second run produces identical output and test both components together.

When changing tool versions, update `mise.toml` and run `mise lock`. Review the download URLs and checksums in [mise.lock](mise.lock) against the upstream releases.

For dependency updates, align the Collector, Contrib and builder release series. Verify the OCB checksum and resolved versions in `go.mod` and `build/go.mod`. Review the generated Collector and rerun the integration tests.

When upgrading exporterhelper or file_storage, check the resolved versions and replacements with `go version -m build/otlp-pull-collector`. Review recovery order, metadata updates, error handling, storage batches and the mapping of `fsync`. Recheck the [recovery investigation](docs/queue-recovery.md) and update the [exporter guide](exporter/otlppullexporter/README.md#persistent-queues) if the risks change.

## Build from a release

In a copy of [builder.yaml](builder.yaml), replace both `v0.0.0` entries with the same OTLP Pull release tag and remove the local module replacement. Run `ocb --config <path-to-builder.yaml>`.

## Prepare a release

The [receiver and exporter share one Go module](docs/adr/0003-wire-compatibility.md). [tagpr](https://github.com/Songmu/tagpr/tree/v1.22.1) uses [Git tags as the sole version source](.tagpr). Use root tags such as `v0.1.0` for both components. Before releasing v2 or later, update the [module path and imports](https://go.dev/ref/mod#major-version-suffixes) and the builder configuration.

### Enable release automation

The [workflow](.github/workflows/tagpr.yml) runs only on `main` in the public `yamamoto-febc/otelcol-otlp-pull` repository. Before activation, review the workflow permissions and approve publication.

1. Protect `main` with required maintainer review, up-to-date branches and all [CI](.github/workflows/ci.yml) checks, including every compatibility job. Disallow bypass and direct pushes.
2. In **Settings → Actions → General → Workflow permissions**, keep the default token read-only and enable **Allow GitHub Actions to create and approve pull requests**. Only the release job grants `GITHUB_TOKEN` write access to contents and pull requests and read access to issues. Maintainers approve and merge the release PR.
3. Check that repository rules allow tagpr to rebuild its own `tagpr-from-*` branch and create `v*` tags. Its generated commits lack DCO trailers. Resolve the bot sign-off policy with maintainers and verify signing requirements before activation. Keep the [sign-off requirement](#sign-off-each-commit) for contributors. tagpr creates [lightweight tags](https://github.com/Songmu/tagpr/blob/v1.22.1/docs/guides/tag-and-release.md#signed-tags) by default.

### Select the first version

1. Confirm that the module repository has no release tags. Add the `minor` label to the PR that introduces tagpr before merging it. With no tags, tagpr starts from `v0.0.0` and uses the merged PR's label to propose `v0.1.0`.
2. The first push to public `main` with the workflow in place creates the release PR from `tagpr-from-v0.0.0`. If the workflow was merged while the repository was private, the next push after publication starts it.
3. Check that the release PR has `tagpr:minor` and no major label. If tagpr proposes the default `v0.0.1`, add `tagpr:minor` to the release PR and wait for the next push to `main` to refresh it. Changing a label alone does not start the workflow.
4. Confirm that the title and the first entry in `CHANGELOG.md` both show `v0.1.0` before following the review steps below. The initial components were committed directly, so check that the PR-based notes describe what ships.

### Review and publish each release

1. Each push to `main` refreshes the open release PR or starts a new one. The [version rules](https://github.com/Songmu/tagpr/blob/v1.22.1/docs/guides/versioning.md) default to a patch bump. Merged PRs labeled `minor` or `major` can add `tagpr:minor` or `tagpr:major` to the release PR. Major takes precedence. Check the labels again after every refresh and immediately before merging. tagpr calculates the final tag from the labels at merge time.
2. Review the diff and generated notes. [GitHub generates the notes](https://github.com/Songmu/tagpr/blob/v1.22.1/docs/guides/changelog-and-releases.md) from merged PRs. [Release notes configuration](.github/release.yml) excludes tagpr's own PRs. Approve pending [bot-triggered CI runs](https://docs.github.com/en/actions/how-tos/write-workflows/choose-when-workflows-run/trigger-a-workflow) after each update. Require passing checks on the latest head and record verification and limitations in the PR.
3. Merge the release PR only when ready to publish. The resulting push to `main` runs tagpr, which tags the merged commit and publishes a GitHub Release in the same workflow. Wait for it to finish before merging another PR. Verify that the tag points to the release commit and that the published notes match the intended changes. [Build from the release](#build-from-a-release) to check module resolution.

## Sign off each commit

Read the [Developer Certificate of Origin 1.1](https://developercertificate.org/) and use `git commit -s`. Each `Signed-off-by` trailer must match the author's name and email. Reviewers check every commit and hold changes with missing or inconsistent sign-offs.

Contributions and distribution use the Apache License 2.0. Preserve third-party attribution and identify the source and license of imported material.

The DCO alone does not grant relicensing rights. Before accepting external code, including merges, copies and cherry-picks, the maintainer will assess whether future licensing or a transfer of stewardship requires a contributor license agreement. Announce any change in terms before accepting further contributions.

## Automation under review

Enable the `.github/` workflow and dependency-update templates only after approving runner data transfers, permissions and retention. Run privileged isolation checks only on a disposable Linux host.
