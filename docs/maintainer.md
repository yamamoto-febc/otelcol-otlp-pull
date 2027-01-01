# Maintaining OTLP Pull

Use the [contributor guide](../CONTRIBUTING.md) for submission requirements and local checks. Maintainers review changes, decide on exceptions, arrange privileged checks and publish releases. Repository administrators manage access, rulesets and Actions permissions.

## Review and merge pull requests

1. Review the latest diff against the [design and behavior contracts](../CONTRIBUTING.md#analyze-and-review-changes). Check the evidence, the scope of the tests and any unverified cases. Resolve design conflicts and document approved exceptions.
2. Check [sign-offs and attribution](../CONTRIBUTING.md#sign-off-each-commit) for every contributor commit. Apply the [licensing policy](#licensing) to external code.
3. Review [CI](../.github/workflows/ci.yml) on the latest head. Require the verify job and all three compatibility jobs to pass. Arrange [Linux network isolation](#linux-network-isolation) when a change affects isolation. Record the result and any remaining limitations in the PR.
4. A maintainer must review external contributions before merging. A sole maintainer may review and merge their own PR without third-party approval. Apply the same checks to both. For a release PR, follow the [release procedure](#prepare-a-release) before merging.
5. Check the push run on `main`, which also runs the outage suite. Investigate failures before publishing.

## Repository settings and Actions

Enable [private vulnerability reporting](https://docs.github.com/en/code-security/how-tos/report-and-fix-vulnerabilities/configure-vulnerability-reporting/configure-for-a-repository) and verify that the reporting link in the [security policy](../SECURITY.md#reporting-a-vulnerability) opens the form.

Grant write access only to trusted users. They can dispatch the isolation workflow with branch code that runs with `sudo` on a disposable runner.

Maintain an active [branch ruleset](https://docs.github.com/en/repositories/configuring-branches-and-merges-in-your-repository/managing-rulesets/available-rules-for-rulesets) for `main`.

- Require pull requests and block direct pushes. Allow no bypasses.
- Require the `verify` check and every `compatibility` matrix check. Require branches to be up to date before merging. Update the required checks when the matrix changes.
- Set required approvals to zero so a sole maintainer can merge their own PR. Enforce maintainer review of external PRs through the [merge procedure](#review-and-merge-pull-requests).

Review runner data transfers, retention, permissions and execution conditions before enabling or changing automation. Apply this review to [CI](../.github/workflows/ci.yml), [isolation](../.github/workflows/isolation.yml), [tagpr](../.github/workflows/tagpr.yml) and the [Dependabot template](../.github/dependabot.yml.in). Enable dependency updates by installing the reviewed template as `.github/dependabot.yml`.

Under **Settings → Actions → General → Workflow permissions**, keep the default token read-only and enable **Allow GitHub Actions to create and approve pull requests** for tagpr. Only the release job grants `GITHUB_TOKEN` write access to contents and pull requests and read access to issues. Maintainers approve and merge release PRs.

Check that rules allow tagpr to rebuild its own `tagpr-from-*` branches and create `v*` tags. Its generated commits lack DCO trailers. Agree on a bot sign-off policy and verify signing requirements before enabling releases. The workflow creates [lightweight tags](https://github.com/Songmu/tagpr/blob/v1.22.1/docs/guides/tag-and-release.md#signed-tags) by default.

## Linux network isolation

Review the exact commit and the disposable Linux environment separately before running this privileged suite. Inspect the workflow, build inputs and [isolation script](../integration/linux-network.sh). The script creates a network namespace, restricts outbound connections from the Source UID and supplies the isolated Source launcher.

- **GitHub Actions** — In **Actions → Linux network isolation → Run workflow**, select the reviewed branch. The [workflow](../.github/workflows/isolation.yml) checks out `github.sha`, the branch tip at dispatch. Verify the run SHA against the reviewed commit. If the branch advanced, cancel the run and review the new tip before dispatching again.
- **Local Linux host** — Use an account with `sudo` access, a UID other than 0 or 65534 and a nonzero primary GID. Install `unshare`, `ip`, `nft`, `setpriv` and Python 3. Run `make build` to create `build/otlp-pull-collector`, then run `make isolation`.

Record the tested SHA and the results for both blocked Push connections and Pull delivery. If the check could not run, record why and what remains unverified.

## Go and dependency maintenance

- Track the [Go compatibility policy](../CONTRIBUTING.md#go-compatibility). Update the patch pins in CI as releases arrive and keep the development toolchain pinned in mise. When a new series becomes stable, review the minimum and update `go.mod`, the CI matrix, the directive check, the required status checks and the documented policy together.
- Review [protocol and dependency changes](../CONTRIBUTING.md#protocol-and-dependency-changes) against the [wire compatibility decision](adr/0003-wire-compatibility.md) and the resolved Collector build. Recheck the [queue recovery findings](queue-recovery.md) when storage or exporter helper behavior changes. Decide on compatibility exceptions before accepting an upgrade.
- Refresh the [Go vulnerability database](https://vuln.go.dev/vulndb.zip) before release. Check the source and reference Collector binary scans in CI.

## Prepare a release

The receiver and exporter share [one Go module](adr/0003-wire-compatibility.md). [tagpr](https://github.com/Songmu/tagpr/tree/v1.22.1) uses [root Git tags as the sole version source](../.tagpr). Before releasing v2 or later, update the [module path and imports](https://go.dev/ref/mod#major-version-suffixes) and the builder configuration.

The [release workflow](../.github/workflows/tagpr.yml) runs on pushes to `main` in the public `yamamoto-febc/otelcol-otlp-pull` repository. Approve publication and review permissions before enabling releases. Each push creates or refreshes the release PR. To start the first release or refresh an existing release PR without a push, use **Actions → Prepare release → Run workflow** and select `main`. The job skips other branches and repositories.

1. Check the [version labels](https://github.com/Songmu/tagpr/blob/v1.22.1/docs/guides/versioning.md) after every refresh. The default is a patch bump. Merged PRs labeled `minor` or `major` can add `tagpr:minor` or `tagpr:major` to the release PR. Major takes precedence. For the first release, verify that no version tags exist, add `tagpr:minor` to the release PR and remove `tagpr:major` if present. Run the workflow on `main` to refresh the proposal and confirm it selects `v0.1.0` from `v0.0.0`. A label change alone does not trigger the workflow. If a merged PR causes an unwanted label to return, correct its label first.
2. Review the diff and [generated notes](https://github.com/Songmu/tagpr/blob/v1.22.1/docs/guides/changelog-and-releases.md) against the changes since the previous release. [GitHub's configuration](../.github/release.yml) excludes tagpr's own PRs. Check the English wording and look for omissions, especially changes made outside PRs.
3. Approve any pending [bot-triggered CI runs](https://docs.github.com/en/actions/how-tos/write-workflows/choose-when-workflows-run/trigger-a-workflow) after each update. Require passing checks on the latest head and record verification and limitations in the PR.
4. Immediately before merging, confirm that the labels, PR title and first entry in `CHANGELOG.md` all select the intended version. tagpr calculates the final tag from the labels at merge time.
5. Merge only when ready to publish. The push to `main` triggers tagpr to tag the merged commit and publish a GitHub Release in the same run. Wait for it to finish before merging another PR.
6. Verify the tag target and published notes. Follow [Build from a release](../README.md#build-from-a-release) with the new tag for both components to check module resolution. The release builder script takes the tag explicitly. The version in the local builder configuration is replaced by the checkout and does not need to track each release.

## Licensing

The [DCO](../CONTRIBUTING.md#sign-off-each-commit) alone does not grant relicensing rights. Before accepting external code, including merges, copies and cherry-picks, assess whether future licensing or a transfer of stewardship requires a contributor license agreement. Announce any change in terms before accepting further contributions.
