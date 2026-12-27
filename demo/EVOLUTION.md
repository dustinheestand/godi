# Evolution Walkthrough: Why Scoped Data-Graph DI Pays Off

In a static snapshot, a scoped functional data-graph architecture can look like YAGNI—extra types, `source.Source[S, T]` functions, and `fx` wiring compared to passing structs and services around by hand.

Where the architecture actually earns its keep is **when requirements change**.

This repository's git history is structured as a realistic sequence of four follow-up changes on top of a baseline Release Gatekeeper ([`c70898e`](https://github.com/dustinheestand/godi/commit/c70898e0b94838aa729f3c9db87ffa7e33bb82f2)) where **every module lives in its own file with `fx`-wired unit tests and 100.0% statement coverage** across all five production packages (`gatekeeper`, `collab/auth`, `collab/clock`, `collab/ledger`, and `collab/registry`; see [`TESTING.md`](TESTING.md) for the test design principles that keep this suite modifiable alongside the production graph). Inspect any commit directly to see the exact blast radius of each change.

## Summary

| Step | Commit | Change | Existing prod files touched | Existing tests touched |
|---|---|---|---|---|
| **Baseline** | [`c70898e`](https://github.com/dustinheestand/godi/commit/c70898e0b94838aa729f3c9db87ffa7e33bb82f2) | Release Gatekeeper (1 module per file, `fx`-wired unit tests, 100% coverage) | — | — |
| **Change 1** | [`435b743`](https://github.com/dustinheestand/godi/commit/435b743881620ab0c74e23c239dec11d122b932c) | Add a production freeze-window policy plugin | **1** (`module.go`: +1 line) | **0** |
| **Change 2a** | [`f2c751d`](https://github.com/dustinheestand/godi/commit/f2c751d0323f8833a4d4c82f7235f4be6a62350f) | Prefactor: split `authorRiskScoreModule` out of `authorTrustModule` | **3** (`domain/types.go`, `author_trust.go`, `module.go`: +1 line) | **1** (`author_trust_test.go`) |
| **Change 2b** | [`adeb833`](https://github.com/dustinheestand/godi/commit/adeb8334df05584295b3de1ea86ca2905c4ce830) | Add an author-risk policy plugin consuming `AuthorRiskScore` | **1** (`module.go`: +1 line) | **2** (1-line `fx.Replace` cutoff move each) |
| **Change 3** | [`7118ccd`](https://github.com/dustinheestand/godi/commit/7118ccd79a5c71773f42bee890126f30cb79756d) | Make `PromoteScope`'s `Environment` lazily async via ticket routing | **3** (`registry.go`, `scopes.go`, `module.go`: +1 line) | **3** (`registry_test.go`, `registrytest.go`, `scopes_test.go`) — **0** policy or evaluator tests |
| **Change 4** | [`04b4877`](https://github.com/dustinheestand/godi/commit/04b4877) | Replace bare Go request structs with real HTTP+JSON server (`main.go`), client (`cmd/client`), and boundary parsers | Boundary + handlers + `wire/` + `auth` HTTP middleware — **0** downstream business modules | **0** downstream business-module unit tests |
| **Change 5** | [`3a6dba5`](https://github.com/dustinheestand/godi/commit/3a6dba5) | Replace monolithic in-memory `registry` & `ledger` with domain HTTP+JSON clients (`artifacts`, `directory`), `git` subprocess (`gitrepo`), live `fs.FS` `freeze.json` (`policyfile`), Ed25519 `.pub` verification (`keystore`), and durable JSONL `ledger` | Only collaborator wrappers + `signature_policy` + `freeze_policy` — **0** pure domain logic modules (`author_risk`, `author_trust`, `vuln_policy`, `freshness_policy`, `risk_policy`, `regex_policy`, `artifact_assessment`, `gate_decision`) | **0** untouched module unit tests |
| **Change 6** | *(scope & I/O purity polish)* | Extract pure `signatureCheck` I/O node, split request-level `gate_policies` (`GateScope`) from `artifact_policies` (`ArtifactScope`), parallelize `artifactAssessments` in `gateDecision`, and move dev fixtures out of `main.go` | Pure plugin & scope refinement — **0** changes to boundary parsers, handlers, or collaborators | **0** boundary, handler, or collaborator tests |

At every commit in this history, `go vet ./...` and `go test -count=1 -race -cover ./...` pass with **100.0% statement coverage** across all five production packages (`gatekeeper`, `collab/auth`, `collab/clock`, `collab/ledger`, `collab/registry`).

---

## Change 1: Add a cross-cutting policy plugin ([`435b743`](https://github.com/dustinheestand/godi/commit/435b743881620ab0c74e23c239dec11d122b932c))

### The requirement
During a configured production deployment freeze window (`FreezeWindowConfig`), block all `prod` promotions across every RPC (`DryRunEvaluate`, `PromoteRelease`, `CommitPromote`) unless the release initiator has `TrustMaintainer` **and** the authenticated caller belongs to team `"oncall"`.

### What changed

```text
 gatekeeper/freeze_policy.go      |  81 ++++++++
 gatekeeper/freeze_policy_test.go | 392 +++++++++++++++++++++++++++++++++++++++
 gatekeeper/module.go             |   1 +
 3 files changed, 474 insertions(+)
```

- **New module:** [`gatekeeper/freeze_policy.go`](gatekeeper/freeze_policy.go) declares only the inputs it needs (`Env`, `Trust`, ambient `Caller`, ambient `Now`, plus optional `FreezeWindowConfig`) along with `provideFreezeWindowPolicy()`.
- **Registration:** A single line in [`gatekeeper/module.go`](gatekeeper/module.go) adds `provideFreezeWindowPolicy()` to `DefaultPolicyPlugins()`.
- **Tests:** [`gatekeeper/freeze_policy_test.go`](gatekeeper/freeze_policy_test.go) builds the plugin through `fx` (`buildPolicyWithFx`), verifies the `optional:"true"` config tag when `FreezeWindowConfig` is omitted, checks every behavioral axis with focused tables and full-struct `cmp.Diff`, and verifies end-to-end prod freeze blocking + oncall override. **Zero existing tests were touched.**

### Why this matters
Notice the four inputs `freezeWindowPluginModule` pulls together: a `GateScope` value (`Environment`), an `AuthorScope` derived value (`TrustLevel`), an auth ambient (`Caller`), and a clock ambient (`time.Time`).

In a conventional layered service, introducing a check that needs `Caller` and `Clock` inside artifact evaluation forces you to thread those dependencies down through every handler, orchestrator, and evaluator signature—and update every mock/constructor along the path. Here, the plugin declares its exact dependencies on its `fx.In` struct, gets memoized `TrustLevel` for free via `AuthorScope`'s singleflight cache, and plugs straight into the `artifact_policies` MultiBinder group.

---

## Change 2a & 2b: Prefactor a node, then share the new intermediate value

Sometimes a new requirement needs an intermediate value that is currently buried inside an existing module. With scoped functional modules, that becomes a clean two-commit maneuver:

1. **Prefactor commit** (behavior-preserving): split the existing module into two nodes and verify every existing test stays green.
2. **Feature commit**: add the new consumer pointing at the newly exposed `source.Source`.

### Change 2a — Prefactor: split `authorRiskScoreModule` out of `authorTrustModule` ([`f2c751d`](https://github.com/dustinheestand/godi/commit/f2c751d0323f8833a4d4c82f7235f4be6a62350f))

#### The requirement
`authorTrustModule` currently maps `AuthorProfile -> TrustLevel` directly, mixing numeric risk heuristics with trust-tier bucketing. Extract an explicit `AuthorRiskScore` (0–100) node so both `authorTrustModule` and future policies can consume the score directly.

#### What changed

```text
 domain/types.go                 |  6 +++-
 gatekeeper/author_risk.go       | 47 ++++++++++++++++++++++++
 gatekeeper/author_risk_test.go  | 79 +++++++++++++++++++++++++++++++++++++++++
 gatekeeper/author_trust.go      | 20 +++++------
 gatekeeper/author_trust_test.go | 62 +++++++++-----------------------
 gatekeeper/module.go            |  1 +
 6 files changed, 159 insertions(+), 56 deletions(-)
```

- `authorRiskScoreModule` ([`gatekeeper/author_risk.go`](gatekeeper/author_risk.go)) now owns `AuthorProfile -> AuthorRiskScore`.
- `authorTrustModule` ([`gatekeeper/author_trust.go`](gatekeeper/author_trust.go)) now depends on `source.Source[AuthorScope, domain.AuthorRiskScore]` instead of `AuthorProfile`—shrinking its unit test ([`gatekeeper/author_trust_test.go`](gatekeeper/author_trust_test.go)) because it only tests risk-threshold bucketing.
- **Zero downstream callers changed**: `gateDecisionModule`, `vulnPolicyPluginModule`, `freshnessPluginModule`, `freezeWindowPluginModule`, all three RPC handlers, and all integration tests were completely untouched.

### Change 2b — Add `author-risk` policy plugin consuming `AuthorRiskScore` ([`adeb833`](https://github.com/dustinheestand/godi/commit/adeb8334df05584295b3de1ea86ca2905c4ce830))

#### The requirement
Block `prod` promotions whenever the initiator's `AuthorRiskScore >= 50`, even before trust-tier rules run, without fetching `AuthorProfile` or recomputing the risk score more than once per request.

#### What changed

```text
 gatekeeper/freeze_policy_test.go |   2 +-
 gatekeeper/integration_test.go   |   4 +-
 gatekeeper/module.go             |   1 +
 gatekeeper/risk_policy.go        |  53 ++++++++++
 gatekeeper/risk_policy_test.go   | 211 +++++++++++++++++++++++++++++++++++++++
 5 files changed, 268 insertions(+), 3 deletions(-)
```

- **New module:** [`gatekeeper/risk_policy.go`](gatekeeper/risk_policy.go) consumes `source.Source[AuthorScope, domain.AuthorRiskScore]` and `source.Source[GateScope, domain.Environment]`.
- **Automatic diamond coalescing:** During a 3-artifact `DryRunEvaluate` or `CommitPromote` request, `authorRiskScore` computes **once** and serves **3** cache hits to `plugin.author-risk` plus `authorTrust`—verified in both [`gatekeeper/risk_policy_test.go`](gatekeeper/risk_policy_test.go) and the CLI DAG trace (`go run ./cmd/demo`).
- **Why 2 lines changed in existing integration tests (and why that's informative):**
  Before this commit, the author branch of the graph was a straight line (`AuthorProfile -> AuthorRiskScore -> TrustLevel`), so two integration tests that did not want to seed an author profile cut off the graph at `TrustLevel` using `fx.Replace(source.Const[AuthorScope](domain.TrustMaintainer))`.
  Once `highRiskPolicyPluginModule` forked off `AuthorRiskScore`, the graph became a diamond above `TrustLevel`:

  ```text
  AuthorProfile -> AuthorRiskScore ──┬──> authorTrust ──> TrustLevel
                                     └──> plugin.author-risk
  ```

  Moving that single `fx.Replace` line one node upstream—to `fx.Replace(source.Const[AuthorScope](domain.AuthorRiskScore(0)))`—cuts off **both** branches of the diamond at once, while `authorTrustModule` deterministically derives `TrustMaintainer` from risk score `0`. Every unit test across the entire repository remained untouched.

---

## Change 3: Turn a synchronous request field into a lazy async lookup ([`7118ccd`](https://github.com/dustinheestand/godi/commit/7118ccd79a5c71773f42bee890126f30cb79756d))

### The requirement
Callers of `PromoteRelease` can now omit `Destination.Env`. When `Destination.Env` is empty, `PromoteScope` must asynchronously resolve the target `Environment` from a release-ticket routing table in `Registry` using `Release.Metadata.TicketID`—while `DryRunScope` and `CommitPromoteScope` keep resolving `Environment` synchronously from their request structs with zero extra wiring.

### What changed

```text
 collab/registry/registry.go                  |  48 +++--
 collab/registry/registry_test.go             |  15 ++
 collab/registry/registrytest/registrytest.go |  51 +++---
 gatekeeper/module.go                         |   1 +
 gatekeeper/promote_env.go                    |  52 ++++++
 gatekeeper/promote_env_test.go               | 258 +++++++++++++++++++++++++++
 gatekeeper/scopes.go                         |  44 +++--
 gatekeeper/scopes_test.go                    |  76 +++++++-
 8 files changed, 497 insertions(+), 48 deletions(-)
```

- **Collaborator:** Added `LookupTicketEnv(ctx, ticketID)` to `registry.Store` / `registry.Registry` and corresponding `SeedTicketRoute` / `FailTicketRouteLookups` controls to `registrytest.Controller`.
- **Boundary split:** Moved `Environment() domain.Environment` off `GateScope` onto an optional `SyncEnvironmentScope` interface, replaced the sync provider in [`gatekeeper/scopes.go`](gatekeeper/scopes.go) with `fxscope.Dispatch[GateScope](SyncEnvironmentScope.Environment)`, and added boundary extractors for `PromoteScope`'s `RequestedEnv` and `domain.TicketID`.
- **New async boundary module:** [`gatekeeper/promote_env.go`](gatekeeper/promote_env.go) reads `RequestedEnv` via an injected source (fast path with zero registry I/O when populated) and otherwise reads `Ticket` and calls `Registry.LookupTicketEnv`. Its `providePromoteEnv()` helper uses `fxscope.ProvideCase[GateScope](promoteEnvModule.produce, ...)` to both bind the scoped source and register into `GateScope`'s dispatch table.
- **Wiring:** A single line in [`gatekeeper/module.go`](gatekeeper/module.go): `providePromoteEnv()`.

### What did NOT change
Because every downstream consumer already depended on `source.Source[GateScope, domain.Environment]` (returning `(domain.Environment, error)` and accepting `ctx`):

- **0 changes** to `gate_decision.go` or `gate_decision_test.go`
- **0 changes** to any policy plugin (`signature`, `vulnerabilities`, `freshness`, `freeze-window`, `author-risk`, `regex`) or any of their tests
- **0 changes** to `promote_handler.go`, `dry_run_handler.go`, `commit_promote_handler.go`, or `integration_test.go`
- **0 changes** to `DryRunScope` or `CommitPromoteScope` (both still satisfy `SyncEnvironmentScope` automatically)

And because resolution happens inside `scope.Scoped(promoteEnvModule.produce)` keyed on `PromoteScope`'s singleflight cache, a ticket-routed `PromoteRelease` request with 3 artifacts and 7 policy plugins calls `Registry.LookupTicketEnv` **exactly once**—and **zero times** if `Environment` is overridden or unused.

In a traditional codebase where `GateScope.Environment()` was called directly as a synchronous getter across handlers and plugins, making `Environment` fallible and async for one RPC would ripple `(Environment, error)` + `context.Context` + caching logic through every caller and test double.

---

## Change 4: Replace bare Go request structs with real HTTP + JSON inbound I/O

### The requirement
Real services do not receive pre-validated bare Go structs over the wire—inbound requests are untrusted I/O just like outbound database/RPC calls. Replace the mock request structs in `domain/types.go` with three real `net/http` + `encoding/json` endpoints:

- `POST /v1/dry-run` (strict JSON body)
- `POST /v1/releases/{ticket_id}/promote` (URL path parameter + strict JSON body + optional `destination.env` + `X-Caller-*` auth headers)
- `POST /webhooks/git-tag` (permissive third-party webhook JSON with `"ref": "refs/tags/<env>/<tag>"`, extra ignored fields, and `X-Webhook-Delivery` header)

### What changed
- **Removed all RPC request/response structs from `domain/types.go`** and added a dedicated [`wire/`](wire/http.go) package for immutable `InboundRequest` snapshots, strict/permissive JSON decoding, and JSON response DTOs.
- **Added `auth.HTTPMiddleware`** in [`collab/auth/auth.go`](collab/auth/auth.go) to read `X-Caller-*` headers at the HTTP edge.
- **Turned `AuthorScope` and `GateScope` into pure marker interfaces** ([`gatekeeper/scopes.go`](gatekeeper/scopes.go)) backed by `fxscope.DispatchOnly`, with memoized per-RPC JSON decode + validation modules ([`dry_run_inputs.go`](gatekeeper/dry_run_inputs.go), [`promote_inputs.go`](gatekeeper/promote_inputs.go), [`commit_promote_inputs.go`](gatekeeper/commit_promote_inputs.go)).
- **Added [`gatekeeper/http.go`](gatekeeper/http.go)** mapping `domain.ErrInvalidRequest` (`400`), `auth.ErrUnauthenticated` (`401`), `registry.ErrNotFound` (`404`), `ledger.ErrAlreadyPromoted` (`409`), and `wire.ErrBodyTooLarge` (`413`) cleanly onto HTTP status codes.

### What did NOT change
Because every business module already depended solely on `source.Source[AuthorScope|GateScope|ArtifactScope, T]` returning `(T, error)`:

- **0 changes** to `author_profile`, `author_risk`, `author_trust`, `commit_record`, `author_by_email`, `promote_env`, `artifact_record`, `vuln_report`, `artifact_assessment`, `gate_decision`, `promotion_writer`, or any of their unit tests.
- **0 changes** to any of the 7 policy plugins (`signature`, `vulnerabilities`, `freshness`, `freeze-window`, `author-risk`, `regex` × 2) or their unit tests.
- **Singleflight JSON decoding for free:** Running the server (`go run .`) and hitting it with `go run ./cmd/client` logs `commitPromotePayload` (`COMPUTES=1, HITS=2`) alongside outbound collaborator calls in the exact same DAG trace.

---

## Change 5: Replace in-memory fakes with real heterogeneous outbound I/O

### The requirement
Replace the monolithic in-memory `collab/registry` and `collab/ledger` fakes with real domain collaborators spanning four distinct I/O modalities—while keeping 100.0% statement coverage, zero mocks, and zero external dependencies:

- **Outbound HTTP+JSON RPCs** (`collab/artifacts`, `collab/directory`) using real `net/http.Client` decoding external JSON schemas.
- **Subprocess I/O** (`collab/gitrepo`) running real `git show -s --format=%ae <sha>` via `os/exec.CommandContext`.
- **Filesystem reads + real crypto** (`collab/policyfile` reading live `freeze.json` once per request via `fs.FS`, and `collab/keystore` reading `<key_id>.pub` PKIX PEM keys to verify real `crypto/ed25519` signatures over artifact digests).
- **Durable disk writes** (`collab/ledger`) appending and `fsync`ing receipts to `promotions.jsonl` with restart replay.

### What did NOT change
Because `godi` isolates outbound I/O cleanly behind focused collaborator clients and memoized `source.Source` nodes, every pure derivation module (`author_risk`, `author_trust`, `vuln_policy`, `freshness_policy`, `risk_policy`, `regex_policy`, `artifact_assessment`, `gate_decision`), every HTTP+JSON inbound boundary module, and every RPC handler remained completely untouched.

---

## Change 6: Scope granularity, pure plugins, and parallel fan-out

A follow-up architectural pass tightened four subtleties:

- **Pure policy plugins:** Extracted [`gatekeeper/signature_check.go`](gatekeeper/signature_check.go) (`signatureCheck`) so `*keystore.Store` I/O sits in its own memoized data node—leaving all 8 policy plugins 100% pure data functions with zero I/O collaborators.
- **Right-sized MultiBinder scopes:** Split request-level policies (`freeze-window`, `author-risk`, and the newly extracted `author-trust`) into `group:"gate_policies"` at `GateScope` while keeping per-artifact policies in `group:"artifact_policies"` at `ArtifactScope`. Request-level blockers now evaluate once per request instead of duplicating once per artifact.
- **Parallel author + artifact subgraphs:** Extracted [`gatekeeper/artifact_assessments.go`](gatekeeper/artifact_assessments.go) so `gateDecisionModule` launches `scope.Map` over artifacts in the same `source.Group` as `Author`/`Trust`/`GatePolicies`—running `git show` + `directory` RPCs concurrently with `artifacts` + `scanner` RPCs.
- **Clean production entrypoint:** Moved local-dev bootstrap scaffolding into `internal/devfixture` so [`main.go`](main.go) reads purely as `fx.New(...)` + `http.Server` wiring.

---

## Inspecting the history yourself

The original commit sequence from `godi-demo` is preserved in this repository's git history:

```bash
# View the demo commit sequence
git log --oneline --reverse 5cab8d8

# Inspect any individual change
git show --stat 435b743
git show --stat f2c751d
git show --stat adeb833
git show --stat 7118ccd

# Run the full test suite with race detection and coverage
cd demo
go test -count=1 -race -cover ./...

# Start the Release Gatekeeper HTTP server (with live DAG traces)
go run .

# In another terminal, send sample HTTP+JSON requests against the running server
go run ./cmd/client
```
