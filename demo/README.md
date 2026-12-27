# Release Gatekeeper Demo (`godi/demo`)

A Release Gatekeeper HTTP+JSON reference service (nested Go module `github.com/dustinheestand/godi/demo`) demonstrating [github.com/dustinheestand/godi](https://github.com/dustinheestand/godi) with [Uber `fx`](https://github.com/uber-go/fx) and Go's standard `net/http` + `encoding/json`.

> **Looking for why this architecture pays off in real codebases?**
> - Read **[`EVOLUTION.md`](EVOLUTION.md)** for a commit-by-commit walkthrough showing the exact diff and test blast radius of realistic changes—adding a cross-cutting policy plugin, splitting an intermediate node via a single prefactor, sharing that node across a diamond, converting a synchronous field into a lazy async lookup, and replacing bare Go request structs with real HTTP+JSON inbound I/O across three heterogeneous endpoints with zero downstream business-logic changes.
> - Read **[`TESTING.md`](TESTING.md)** for the Go testing philosophy used throughout this demo: why kitchen-sink table-driven tests hurt modifiability, how `fx`-wired unit tests + zero-default `setUp*` helpers + scoped `cmp.Diff` assertions keep tests focused, and the real `fx.Group` randomization bug that discipline caught.

## HTTP + JSON Endpoints (Inbound Requests as Untrusted I/O)

A core thesis of `godi` is that **inbound requests are untrusted I/O just like outbound service/database calls**—they can be malformed, split across HTTP channels, missing fields, or shaped by third-party schemas you don't control. Each endpoint snapshots raw wire data (`wire.InboundRequest`: unparsed JSON bytes, route path params, and cloned headers) directly into its concrete scope and lets memoized, fallible boundary `Source` modules decode, validate, or asynchronously resolve typed domain values lazily:

| Endpoint | Scope | Wire Inputs | Boundary Derivation & Failure Modes |
|---|---|---|---|
| `POST /v1/dry-run` | `DryRunScope` | Strict JSON body (`change.author`, `change.artifacts`, `target_track`) + `X-Caller-*` headers | Singleflight strict JSON decode (`DisallowUnknownFields`); validates author, artifacts, and `Environment` enum (`400` on malformed JSON, unknown fields, or invalid env). |
| `POST /v1/releases/{ticket_id}/promote` | `PromoteScope` | URL path `{ticket_id}` + strict JSON body (`release.initiator`, `release.bundle.refs`, optional `destination.env`) + `X-Caller-*` headers | Combines path param + JSON body; if `destination.env` is omitted/empty, lazily queries `Registry.LookupTicketEnv` using `{ticket_id}`. |
| `POST /webhooks/git-tag` | `CommitPromoteScope` | Permissive third-party webhook JSON (`ref`, `head_commit.id`, `artifacts`, extra ignored fields) + `X-Webhook-Delivery` & `X-Caller-*` headers | Ignores unknown third-party webhook fields; parses `Environment` from `refs/tags/<env>/<tag>`; derives `AuthorHandle` lazily via `CommitSHA -> CommitRecord -> AuthorEmail -> AuthorHandle`. |

HTTP status mapping in [`gatekeeper/http.go`](gatekeeper/http.go): `200 OK`, `400 Bad Request` (`domain.ErrInvalidRequest`), `401 Unauthorized` (`auth.ErrUnauthenticated`), `404 Not Found` (`registry.ErrNotFound`), `409 Conflict` (`ledger.ErrAlreadyPromoted`), `413 Request Entity Too Large` (`wire.ErrBodyTooLarge`), `500 Internal Server Error`.

## What it demonstrates

- **Inbound parsing & outbound lookups unified in one DAG**: Decoding raw JSON (`dryRunPayload`, `promotePayload`, `commitPromotePayload`), validating wire fields, and calling external collaborators all produce memoized `(T, error)` `source.Source` nodes. Downstream modules cannot tell—and never care—whether an error came from bad JSON, an unparseable webhook ref, or an outbound registry failure.
- **One module per file, `fx`-wired unit tests, 100.0% coverage**: Every `*Module` and handler lives alongside focused unit tests, achieving **100.0% statement coverage** across all seven production packages (`domain`, `wire`, `gatekeeper`, `collab/auth`, `collab/clock`, `collab/ledger`, `collab/registry`).
- **Polymorphic marker scopes (`AuthorScope`, `GateScope`) + concrete-type cache sharing**: `AuthorScope` and `GateScope` expose no getter methods at all, so the Go compiler prevents downstream modules from bypassing injected `source.Source` dependencies. Handlers call `scope.Enter(ctx, s)` once—all boundary, `AuthorScope`, `GateScope`, and concrete-scope sources share that singleflight cache automatically.
- **Extensible dispatch (`fxscope.DispatchOnly` / `fxscope.ProvideCase`)**: Each RPC registers its own fallible, memoized boundary modules without modifying shared wiring.
- **Nested concrete sub-scopes (`ArtifactScope`)**: Fans out per-artifact evaluation via `scope.Map` while sharing request-level caches across the bundle.
- **MultiBinder policy plugins (`fx.Group`) + multi-instance parameterized modules**: Seven independent plugins (`signature`, `vulnerabilities`, `freshness`, `freeze-window`, `author-risk`, plus two distinct instances of `ProvideRegexPolicy`) coalesce diamond reads via singleflight and sort verdicts deterministically by policy name.
- **Write handlers returning receipts (`RecordPromotionFunc` -> `PromotionReceipt`)**: Reads live in the pure data graph; RPC handlers invoke writes explicitly (reusing memoized `Artifacts` and `Ticket` sources rather than re-parsing wire bytes) and surface post-write state via the returned receipt.
- **Mock-free stateful collaborator testing**: `collab/clock`, `collab/ledger`, and `collab/registry` have zero test hooks in production code; `clocktest`, `ledgertest`, and `registrytest` inject private controllable backends into real `*Clock` / `*Ledger` / `*Registry` instances behind behavioral `*Controller` APIs.

## Package layout

- **`main.go`**: The runnable Release Gatekeeper HTTP server (`fx.Lifecycle` + `http.Server`, `-addr`, `-trace`).
- **`cmd/client/`**: Sample HTTP client binary that sends real HTTP+JSON requests to a running server (`-url`).
- **`domain/`**: Pure validated domain value types and `ErrInvalidRequest` / `ParseEnvironment` (zero wire schemas or DI imports).
- **`wire/`**: Immutable `InboundRequest` snapshot, strict/permissive JSON decoders, and snake_case JSON response DTOs.
- **`collab/`**: Real stateful/ambient collaborators (`auth` + HTTP caller middleware, `clock`, `ledger`, `registry`) and their `*test` controller packages.
- **`gatekeeper/`**:
  - **Scopes, wiring & HTTP transport**: `scopes.go`, `module.go`, `http.go`
  - **Per-RPC HTTP+JSON boundary parsers**: `dry_run_inputs.go`, `promote_inputs.go`, `commit_promote_inputs.go`, `promote_env.go`, `commit_record.go`, `author_by_email.go`
  - **Author subgraph**: `author_profile.go`, `author_risk.go`, `author_trust.go`
  - **Artifact & gate evaluation**: `artifact_record.go`, `vuln_report.go`, `artifact_assessment.go`, `gate_decision.go`
  - **Policy plugins**: `signature_policy.go`, `vuln_policy.go`, `freshness_policy.go`, `freeze_policy.go`, `risk_policy.go`, `regex_policy.go`
  - **Write collaborator & RPC handlers**: `promotion_writer.go`, `dry_run_handler.go`, `promote_handler.go`, `commit_promote_handler.go`

## Run it

Start the Release Gatekeeper HTTP server from the `demo/` directory:

```bash
cd demo
go run .
```

In another terminal, send sample HTTP+JSON requests against the running server (the server logs each request's live `godi` DAG trace):

```bash
cd demo
go run ./cmd/client
```

Or run the full test suite:

```bash
cd demo
go test -v -race -cover ./...
```
