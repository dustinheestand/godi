# Testing Philosophy: Keeping Go Tests Modifiable

The core argument of [`EVOLUTION.md`](EVOLUTION.md) is that scoped functional data-graph DI pays off when requirements change. But clean production architecture only stays easy to modify if the **test suite** is designed with the same discipline.

In Go, one of the most common ways test suites become hostile to change is the **kitchen-sink table-driven test**.

---

## The problem with kitchen-sink table-driven tests

Go culture strongly encourages table-driven tests. Left unchecked, that advice routinely produces tests like this:

- One giant `TestMyService` function whose table mixes happy paths, edge cases, config permutations, and error injection.
- A catch-all `setup func(*controller)` closure (or a 12-field case struct where every row populates a different random subset).
- Branching logic inside the loop (`if tc.wantErr != nil { ... }`, `if tc.expectWrite { ... }`, `if tc.reasonSubstr != "" { ... }`).
- Hidden domain defaults pre-filled in a shared `setUp` helper that silently leak into every row's full-struct `want` assertion.

This creates two immediate failure modes:

1. **You cannot tell what any test is actually testing.** When every row can vary any combination of inputs via arbitrary setup hooks, readers have to diff rows mentally to figure out which rule or interaction is under test.
2. **Every small change breaks a mountain of unrelated cases.** Add one field to a domain struct or tweak one default in `setUp`, and suddenly 30 rows across unrelated behavioral tests fail because they all asserted on fields they never cared about.

The tests in this repository follow six concrete rules to avoid that trap.

---

## 1. One behavioral axis per top-level test function

Promote each distinct behavior or interaction to its own top-level `Test<SUT>_<behavior>` function rather than nesting unrelated `t.Run` blocks inside a wrapper `TestFooModule`.

Use a table **only when every row shares genuinely identical test logic with zero branching in the test body**, and restrict each table to a single coherent axis of variation (one input domain, or one explicit interaction between two inputs).

For example, [`gatekeeper/freeze_policy_test.go`](gatekeeper/freeze_policy_test.go) splits its tests into focused functions instead of one monolithic table:

- `TestFreezeWindowPolicy_windowBoundariesAndReason` — varies only the freeze window and reason fallback.
- `TestFreezeWindowPolicy_timeWindowAndEnvironment` — varies only `env` and `now` against a fixed window.
- `TestFreezeWindowPolicy_overrideRequiresMaintainerAndOncall` — varies only `trust` and `team` during an active prod freeze.
- `TestFreezeWindowPolicy_propagatesUpstreamErrors` — varies only upstream error injection.

Every `t.Run(tc.name, ...)` in this repository lives directly inside a table loop. Running a single behavioral axis is just `go test -run TestFreezeWindowPolicy_timeWindowAndEnvironment ./gatekeeper`.

## 2. Explicit table fields — never `setup func(*controller)` closures

A table's case struct should declare **explicitly** every input it varies:

```go
cases := []struct {
	name         string
	verdict1     domain.PolicyVerdict
	verdict2     domain.PolicyVerdict
	wantAllowed  bool
	wantVerdicts []domain.PolicyVerdict
}{ ... }
```

This applies to error-propagation tables too — list the explicit error fields (`artifactErr`, `envErr`, `trustErr`, `wantErr`) and assign them directly to the controller with zero closures and zero `if` branches:

```go
cases := []struct {
	name        string
	artifactErr error
	envErr      error
	trustErr    error
	wantErr     error
}{
	{name: "artifact", artifactErr: boom, wantErr: boom},
	{name: "env", envErr: boom, wantErr: boom},
	{name: "trust", trustErr: boom, wantErr: boom},
}
```

If two error cases genuinely require different setup steps (e.g. leaving a registry unseeded for `ErrNotFound` vs. injecting a backend failure via `FailAuthorLookups`), make them two separate top-level tests rather than inventing a `setup func` closure just to force them into a 2-row table.

## 3. Zero hidden domain defaults in `setUp*`; one full-struct test + scoped assertions on focused tables

`setUp*` helpers exist solely to wire `fx`, late-bound fakes, and structural collaborators (`registry`, `ledger`, empty maps). They **never** pre-populate domain values (`artifact`, `author`, `env`, `now`, `decision`, `receipt`).

Every test specifies the exact inputs that matter to it, paired with two complementary assertion styles using `github.com/google/go-cmp/cmp`:

1. **One dedicated full-output test per Source** (e.g. `TestArtifactAssessmentSource_buildsAssessment` in [`gatekeeper/artifact_assessment_test.go`](gatekeeper/artifact_assessment_test.go) and `TestGateDecisionSource_buildsDecision` in [`gatekeeper/gate_decision_test.go`](gatekeeper/gate_decision_test.go)): sets **every** input explicitly inside the test and compares the **entire** output struct with `cmp.Diff(want, got)`.
2. **Focused behavioral tables assert only on the full output member(s) they actually test**:
   - `TestArtifactAssessmentSource_aggregatesPolicyVerdicts` varies `verdict1` and `verdict2`, leaves `ctrl.artifact` untouched, and asserts `got.Allowed` plus the **full** `got.Verdicts` slice with `cmp.Diff(tc.wantVerdicts, got.Verdicts)` — never asserting on `ArtifactID` or `Digest`, and never writing partial checks like `len(got.Verdicts) == 2`.
   - `TestGateDecisionSource_authorTrustAndEnvironment` varies `trust` and `env` and asserts only `got.Allowed` and full `got.BlockingReasons` — never coupling to unrelated fields like `RequestedBy` or `Assessments`.

When you later add a new field to `ArtifactRecord` or `GateDecision`, you update the one `builds*` test — not every behavioral table in the file.

## 4. Exercise real `fx` wiring in every unit test

Constructing module structs by hand (`artifactAssessmentModule{Artifact: ...}`) leaves your DI configuration completely untested: `fx.In` struct tags, `group:"..."` MultiBinder result tags, and `scope.Scoped` memoization wrappers are all bypassed.

Instead, each module file owns its own `provide<Name>() fx.Option` (composed by `ServiceModule()` and `DefaultPolicyPlugins()` in [`gatekeeper/module.go`](gatekeeper/module.go)), and every unit test builds the real `source.Source` or handler through `fx` using `buildWithFx` / `buildPolicyWithFx` in [`gatekeeper/testhelpers_test.go`](gatekeeper/testhelpers_test.go).

**Real bug caught by this rule:** As soon as `artifact_assessment_test.go` switched from manual struct construction to `buildWithFx` + full `cmp.Diff`, it immediately failed—exposing that Uber `fx`/`dig` intentionally randomizes `group:"artifact_policies"` slice order, which made production `ArtifactAssessment.Verdicts` and `BlockingReasons` non-deterministic across runs. Sorting verdicts by policy name inside `buildArtifactAssessment` fixed a genuine production bug that manual-struct unit tests could never catch.

## 5. Treat scopes as opaque tokens (`scopeToken`)

Only per-RPC wire modules (`dry_run_wire.go`, `promote_wire.go`, `commit_promote_wire.go`) read raw wire data off `wire.InboundRequest`; every downstream module—and even the RPC handlers' write paths—reads strictly through injected `source.Source` functions. Both the compiler and unit tests enforce this structurally:

- `AuthorScope`, `EnvScope`, and `GateScope` are **pure marker interfaces** (`ThisIsAScope(source.ScopeMarker)`, `IsAuthorScope(AuthorScopeMarker)`, `IsEnvScope(EnvScopeMarker)`, `IsGateScope(GateScopeMarker)`) with zero data getters, making it compile-time impossible for downstream modules to bypass `source.Source` and read wire fields directly. Taking a package-qualified empty `struct{}` marker prevents silent cross-package interface collisions while keeping method names distinct so one concrete scope can implement multiple boundary capabilities. Purely compositional derived scopes embed boundary scopes without adding a marker method of their own.
- Name the scope variable `scopeToken` and leave all its fields zero-valued unless the module under test traverses parent scope handles:
  - `ArtifactEntityScope{}` for request-keyed entity modules (`artifact_record`, `signature_check`, `vuln_report`).
  - `ArtifactScope{}` for per-artifact evaluation modules that only read `s.Entity` and per-artifact plugins (`artifact_assessment`, `regex_policy`).
  - `ArtifactScope{Author: opaqueAuthorScope{}, Env: opaqueEnvScope{}}` (or `ArtifactScope{Env: opaqueEnvScope{}}`) only for per-artifact modules that forward `s.Author` / `s.Env` to parent-lifetime sources (`signature_policy`, `vuln_policy`, `freshness_policy`).
  - `DeploymentScope{Parent: opaqueAuthorScope{}}` for per-deployment fan-out (`deployment_check`), keeping request-level `AuthorScope` separate from per-deployment `EnvScope`.
  - `opaqueGateScope{}` for request-level `GateScope` modules and `gate_policies` plugins (`freeze_window`, `freeze_policy`, `risk_policy`, `author_trust_policy`, `artifact_assessments`, `gate_decision`).
  - `DryRunScope{}`, `PromoteScope{}`, `CommitPromoteScope{}`, and `BatchCheckScope{}` (completely zero-valued) in boundary field-validator tests, `promote_env_test.go`, `commit_author_test.go`, and `batch_check_test.go`.
- `opaqueAuthorScope{}`, `opaqueEnvScope{}`, and `opaqueGateScope{}` are zero-sized marker doubles carrying no data at all. Compose test doubles by embedding upstream doubles (`type opaqueGateScope struct { opaqueAuthorScope; opaqueEnvScope }`), so widening an upstream scope's capabilities only updates one test helper rather than rippling across downstream test files.

## 6. Two `fakesource` variants (inherited vs. entered scopes), behavioral `*test` controllers, and `t.Context()`

- **Inherited scopes (`fakesource.Producing`)**: For dependencies in the module's own scope or an ancestor scope (`s.Parent`), use `fakesource.Producing(t, scopeToken, &ctrl.val, &ctrl.err)`. It verifies `scopeToken` wasn't substituted or mutated via `canonicalSnapshot`, without requiring unit tests to enter every ancestor scope back to the root.
- **Entered subscopes & fan-out (`fakesource.ProducingEntries`)**: For code that actually constructs and enters a scope—such as `gateDecisionModule` fanning out across `ArtifactScope` via `scope.Map` ([`gatekeeper/gate_decision_test.go`](gatekeeper/gate_decision_test.go)) or RPC handlers calling `scope.Enter(ctx, s)` ([`gatekeeper/promote_handler_test.go`](gatekeeper/promote_handler_test.go))—use `fakesource.ProducingEntries(t, &ctrl.entries)` with a late-bound `[]fakesource.Entry[S, T]{Scope, Value, Err}`. It automatically checks `scope.EnteredCache(ctx, got)`, catches fan-out loops that accidentally share one `scope.Enter` cache across distinct child scopes, matches the full constructed child scope via `canonicalSnapshot`, and fails on unexpected or duplicate scopes—without wrapping fakes in `scope.Memoize`.
- **Ambient dependencies (`fakesource.Ambient`)**: Late-bound `fakesource.Ambient(t, &ctrl.val, &ctrl.err)` for context-only values like `Caller` and `time.Time`.
- **Stateful collaborators** (`collab/artifacts`, `collab/directory`, `collab/gitrepo`, `collab/policyfile`, `collab/keystore`, `collab/ledger`, `collab/clock`): Zero test hooks, zero artificial fault-injection seams, and zero secret nil/zero defaults in production code (and 100.0% statement coverage in every collaborator package). Each collaborator exposes a `Module()` that asks DI for its own well-known dependencies and config (`*http.Client`, `fs.FS`, `NowFunc`, config); each `*test` package exposes `Module(t)` wiring the **real** collaborator `Module()` against a controllable external boundary—real loopback `httptest.NewServer` servers (`artifactstest`, `directorytest`, exercising real HTTP/TCP machinery via a shared `*http.Client`), real `os.DirFS(t.TempDir())` files with generated Ed25519 PEM keys (`keystoretest`, `policyfiletest`), real JSONL `Ledger` files in `t.TempDir()` (`ledgertest`), and real `git init` repositories in `t.TempDir()` (`gitrepotest`).
- **Context lifecycle:** Every test uses `t.Context()` (never `context.Background()`), entering only the scope owned by the SUT (`scope.Enter(t.Context(), scopeToken)`).
