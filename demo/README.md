# Release Gatekeeper Demo (`godi/demo`)

A Release Gatekeeper reference service (nested Go module `github.com/dustinheestand/godi/demo`) demonstrating [github.com/dustinheestand/godi](https://github.com/dustinheestand/godi) with [Uber `fx`](https://github.com/uber-go/fx).

> **Looking for why this architecture pays off in real codebases?**
> - Read **[`EVOLUTION.md`](EVOLUTION.md)** for a commit-by-commit walkthrough showing the exact diff and test blast radius of four realistic changes—adding a cross-cutting policy plugin, splitting an intermediate node via a single prefactor, sharing that node across a diamond, and converting a synchronous request field into a lazy async lookup.
> - Read **[`TESTING.md`](TESTING.md)** for the Go testing philosophy used throughout this repo: why kitchen-sink table-driven tests hurt modifiability, how `fx`-wired unit tests + zero-default `setUp*` helpers + scoped `cmp.Diff` assertions keep tests focused, and the real `fx.Group` randomization bug that discipline caught.

## What it demonstrates

- **One module per file, `fx`-wired unit tests**: Every `*Module` and handler in `gatekeeper/` lives in its own `<name>.go` + `<name>_test.go`, with **100.0% statement coverage** across all five production packages (`gatekeeper`, `collab/auth`, `collab/clock`, `collab/ledger`, `collab/registry`). Each unit test builds the real `source.Source` or handler through `fx` (`buildWithFx` / `buildPolicyWithFx`), injects late-bound `fakesource.Producing` / `fakesource.ProducingEntries` / `fakesource.Ambient` doubles behind a `testController`, passes zero-valued opaque `scopeToken` doubles, and asserts full structures with `cmp.Diff`.
- **Polymorphic scope interfaces + concrete-type cache sharing (`AuthorScope`, `GateScope`)**: Handlers call `scope.Enter(ctx, s)` once (`DryRunScope`, `PromoteScope`, `CommitPromoteScope`)—all `AuthorScope`, `GateScope`, and concrete-scope sources share that singleflight cache automatically.
- **Lazy async boundary derivation (`fxscope.Dispatch` / `fxscope.ProvideCase`)**:
  - `AuthorHandle`: synchronous on `DryRunScope` / `PromoteScope` (`SyncAuthorScope`), lazily resolved via `CommitSHA -> CommitRecord -> AuthorEmail -> AuthorHandle` on `CommitPromoteScope`.
  - `Environment`: synchronous on `DryRunScope` / `CommitPromoteScope` (`SyncEnvironmentScope`), lazily resolved via explicit destination or release-ticket routing (`promoteEnvModule`) on `PromoteScope`.
- **Nested concrete sub-scopes (`ArtifactScope`)**: Fans out per-artifact evaluation via `scope.Map` while sharing request-level caches across the bundle.
- **MultiBinder policy plugins (`fx.Group`) + multi-instance parameterized modules**: Seven independent plugins (`signature`, `vulnerabilities`, `freshness`, `freeze-window`, `author-risk`, plus two distinct instances of `ProvideRegexPolicy`) coalesce diamond reads via singleflight and sort verdicts deterministically by policy name.
- **Write handlers returning receipts (`RecordPromotionFunc` -> `PromotionReceipt`)**: Reads live in the pure data graph; RPC handlers invoke writes explicitly (reading write metadata directly off the request) and surface post-write state via the returned receipt.
- **Mock-free stateful collaborator testing**: `collab/clock`, `collab/ledger`, and `collab/registry` have zero test hooks in production code; `clocktest`, `ledgertest`, and `registrytest` inject private controllable backends into real `*Clock` / `*Ledger` / `*Registry` instances behind behavioral `*Controller` APIs.

## Package layout (`gatekeeper/`)

Each module is paired with its own `<name>_test.go`:

- **Scopes & wiring**: `scopes.go`, `module.go`
- **Author subgraph**: `commit_record.go`, `author_by_email.go`, `author_profile.go`, `author_risk.go`, `author_trust.go`
- **Promote boundary**: `promote_env.go`
- **Artifact & gate evaluation**: `artifact_record.go`, `vuln_report.go`, `artifact_assessment.go`, `gate_decision.go`
- **Policy plugins**: `signature_policy.go`, `vuln_policy.go`, `freshness_policy.go`, `freeze_policy.go`, `risk_policy.go`, `regex_policy.go`
- **Write collaborator & RPC handlers**: `promotion_writer.go`, `dry_run_handler.go`, `promote_handler.go`, `commit_promote_handler.go`

## Run it

From the `demo/` directory:

```bash
cd demo
go run ./cmd/demo
go test -v -race -cover ./...
```
