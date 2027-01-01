# Language

Follow the [language policy](CONTRIBUTING.md#language) even when the user gives instructions in another language. Write commit messages, PR titles, bodies and review comments, issue titles, bodies and comments, code comments, repository documentation, changelog entries and release notes in English. Use concise, natural technical English without boilerplate or decorative formatting. You may use the user's language for conversation and progress reports.

# Change and review

Follow [Analyze and review changes](CONTRIBUTING.md#analyze-and-review-changes) before editing and when reviewing the full diff. Report design conflicts, decisions that require maintainer approval, coverage changes and unverified cases with source references.

# Documentation style

- Use Collector terminology and define OTLP Pull terms on first use.
- Keep the root README focused on purpose, setup and examples. Put settings, defaults and operational limits in component READMEs, delivery semantics in the protocol and design trade-offs in ADRs.
- Link to the authoritative explanation. Keep security warnings and configuration constraints next to the affected settings and examples.
- Check examples and claims against the implementation and tests. Preserve known failures, reproducible steps, attribution and licensing.
- Use Go comments for intent, invariants and subtle behavior, especially concurrency, cancellation and delivery. Avoid restating the code.

# Tests

- Follow [Run checks](CONTRIBUTING.md#run-checks) for the affected suites. Use file-level build constraints and name tests for the behavior they verify.
- Follow the [maintainer procedure](docs/maintainer.md#linux-network-isolation) for privileged isolation checks.

# Go compatibility

Follow the [Go compatibility policy](CONTRIBUTING.md#go-compatibility). Run `make compatibility` with the minimum compiler in `go.mod`. Report dependency or tooling conflicts for maintainer review before changing the baseline.
