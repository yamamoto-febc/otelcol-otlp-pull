# Change and review

- Follow [Analyze and review changes](CONTRIBUTING.md#analyze-and-review-changes). Trace the requested change to its contract, implementation and tests before editing. Report design conflicts and decisions that require maintainer approval.
- Review the full diff against the intended behavior. Identify lost or added coverage and check what would make each changed test fail. Report evidence, assumptions and unverified cases with source references.

# Documentation style

- Write direct technical English for engineers. Use Collector terminology and define OTLP Pull terms on first use.
- Keep the root README focused on purpose, setup and examples. Put settings, defaults and operational limits in component READMEs, delivery semantics in the protocol and design trade-offs in ADRs.
- Link to the authoritative explanation. Keep security warnings and configuration constraints next to the affected settings and examples.
- Check examples and claims against the implementation and tests. Preserve known failures, reproducible steps, attribution and licensing.
- Use Go comments for intent, invariants and subtle behavior, especially concurrency, cancellation and delivery. Avoid restating the code.

# Tests

- Run `go test ./...` for unit tests. Use file-level build constraints for the [test suites](CONTRIBUTING.md#run-checks). Name tests for the behavior they verify.
- Check each affected suite with its own tags. Run `make verify` and `make lint` to check the combined test code. Use `make isolation` only on a reviewed, disposable Linux host.

# Go compatibility

- Follow the [Go compatibility policy](CONTRIBUTING.md#go-compatibility). Check language features and standard library APIs against the minimum in go.mod. Run `make compatibility` with that compiler.
- Keep the minimum stable and omit the toolchain directive. CI checks both declarations in go.mod. Report dependency or tooling conflicts for maintainer review before changing the baseline.
