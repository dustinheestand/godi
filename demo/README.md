# Release Gatekeeper Demo (`godi/demo`)

A working Release Gatekeeper HTTP+JSON server (nested Go module `github.com/dustinheestand/godi/demo`) demonstrating [github.com/dustinheestand/godi](https://github.com/dustinheestand/godi) with [Uber `fx`](https://github.com/uber-go/fx) and **real inbound and outbound I/O** using only the Go standard library.

> **Looking for why this architecture pays off (and when it doesn't)?**
> - Explore the **[Interactive Comparison App](https://dustinheestand.github.io/godi/)** ([`../docs/index.html`](../docs/index.html), works via `file://` too) for a 9-step comparison (`Step 0` &rarr; `Step 6` &rarr; clean-room `Step 6.5` modularization &rarr; `Step 7`) against conventional Go ([`conventional/`](conventional/service.go)) with real unified diffs, side-by-side unit &amp; integration test comparisons, and live `scope.Recorder` singleflight traces.
> - Read **[`EVOLUTION.md`](EVOLUTION.md)** for a commit-by-commit walkthrough of adding cross-cutting policy plugins, prefactoring intermediate nodes, switching sync fields to lazy async lookups, replacing bare Go structs with real HTTP+JSON inbound I/O, and splitting fake in-memory storage into real domain outbound collaborators.
> - Read **[`TESTING.md`](TESTING.md)** for the Go testing philosophy used throughout this demo: focused behavioral tests, `fx`-wired unit tests, zero-default `setUp*` helpers, opaque `scopeToken` doubles, and mock-free real collaborator testing.

## Inbound HTTP + JSON Endpoints

A core thesis of `godi` is that **inbound requests are untrusted I/O on the exact same footing as outbound lookups**. Each endpoint snapshots raw wire data (`wire.InboundRequest`: unparsed JSON bytes, route path params, and cloned headers) directly into its concrete scope and lets memoized, fallible boundary `Source` modules decode, validate, or asynchronously resolve typed domain values lazily:

| Endpoint | Scope | Wire Inputs | Boundary Derivation & Failure Modes |
|---|---|---|---|
| `POST /v1/dry-run` | `DryRunScope` | Strict JSON body (`change.author`, `change.artifacts`, `target_track`) + `X-Caller-*` headers | Singleflight strict JSON decode (`DisallowUnknownFields`); validates author, artifacts, and `Environment` enum (`400` on malformed JSON, unknown fields, or invalid env). |
| `POST /v1/releases/{ticket_id}/promote` | `PromoteScope` &rarr; `PromotedScope` | URL path `{ticket_id}` + strict JSON body (`release.initiator`, `release.bundle.refs`, optional `destination.env`) + `X-Caller-*` headers | Combines path param + JSON body; if `destination.env` is omitted/empty, lazily calls the Directory service's HTTP+JSON ticket-routing API using `{ticket_id}`. On commit, enters `PromotedScope{Pre, Receipt}` to derive `PromotionAudit` reusing pre-write caches. |
| `POST /webhooks/git-tag` | `CommitPromoteScope` &rarr; `PromotedScope` | Permissive third-party webhook JSON (`ref`, `head_commit.id`, `artifacts`, extra ignored fields) + `X-Webhook-Delivery` & `X-Caller-*` headers | Ignores unknown third-party webhook fields; parses `Environment` from `refs/tags/<env>/<tag>`; derives `AuthorHandle` lazily via `git show` subprocess -> Directory email lookup. On commit, enters `PromotedScope{Pre, Receipt}` to derive `PromotionAudit`. |
| `POST /v1/deployments/batch-check` | `BatchCheckScope` &rarr; `DeploymentScope` &rarr; `ArtifactScope` + keyed `ArtifactEntityScope` | Strict JSON body (`author`, `deployments[{env, artifacts}]`) + `X-Caller-*` headers | 3-lifetime nested fan-out + value-keyed entity dedup (`scope.EnterKeyed`): resolves `AuthorProfile`/`AuthorTrust` **once** at request lifetime (`BatchCheckScope`), fans out per-deployment `EnvScope` (`DeploymentScope`), and deduplicates repeated artifacts (`artifactRecord`, `signatureCheck`, `vulnReport`) by `ArtifactID` across deployments without reading `freeze.json` or writing to the ledger. |

HTTP status mapping in [`gatekeeper/http.go`](gatekeeper/http.go): `200 OK`, `400 Bad Request` (`domain.ErrInvalidRequest`), `401 Unauthorized` (`auth.ErrUnauthenticated`), `404 Not Found` (`domain.ErrNotFound`), `409 Conflict` (`ledger.ErrAlreadyPromoted`), `413 Request Entity Too Large` (`wire.ErrBodyTooLarge`), `500 Internal Server Error`.

## Real Outbound I/O (Four Distinct Modalities)

Instead of one monolithic in-memory fake, outbound dependencies are split into focused domain collaborators exercising genuine I/O—all unified behind the same lazy, singleflight-memoized `(T, error)` DAG:

| Collaborator | I/O Modality | What it does | Mock-free test package |
|---|---|---|---|
| [`collab/artifacts`](collab/artifacts/artifacts.go) | **Outbound HTTP + JSON RPC** (`*http.Client`) | Calls `GET /v1/artifacts/{id}` and `GET /v1/scans/{digest}` and decodes external JSON schemas via `artifacts.Module()`. | `artifactstest.Module(t)` (real `artifacts.Module()` talking over loopback `httptest.NewServer`) |
| [`collab/directory`](collab/directory/directory.go) | **Outbound HTTP + JSON RPC** (`*http.Client`) | Calls `GET /v1/authors/{handle}`, `GET /v1/users?email=...`, and `GET /v1/tickets/{id}/route` via `directory.Module()`. | `directorytest.Module(t)` (real `directory.Module()` talking over loopback `httptest.NewServer`) |
| [`collab/gitrepo`](collab/gitrepo/gitrepo.go) | **Subprocess I/O** (`os/exec` `git show`) | Runs `git show -s --format=%ae <sha>` against a local git repository via `gitrepo.Module()`. | `gitrepotest.Module(t)` (real `gitrepo.Module()` against a temporary `git init` repo in `t.TempDir()`) |
| [`collab/policyfile`](collab/policyfile/policyfile.go) | **Filesystem Read** (`fs.FS` / `os.DirFS`) | Reads live `freeze.json` from disk once per request via `policyfile.Module()` (editable while running). | `policyfiletest.Module(t)` (real `policyfile.Module()` over `os.DirFS(t.TempDir())`) |
| [`collab/keystore`](collab/keystore/keystore.go) | **Filesystem Read + Crypto** (`fs.FS` + `crypto/ed25519`) | Reads `<key_id>.pub` PKIX PEM files and verifies Ed25519 signatures over artifact digests via `keystore.Module()`. | `keystoretest.Module(t)` (real `keystore.Module()` with generated Ed25519 keypairs in `t.TempDir()`) |
| [`collab/ledger`](collab/ledger/ledger.go) | **Durable Disk Write** (`os.ReadFile` / `os.OpenFile` + `fsync`) | Appends and `fsync`s JSONL receipts to `promotions.jsonl` via `ledger.Module()`, replaying on startup to preserve conflict detection across restarts. | `ledgertest.Module(t)` (real `ledger.Module()` in `t.TempDir()`) |
| [`collab/auth`](collab/auth/auth.go) & [`collab/clock`](collab/clock/clock.go) | **Ambient HTTP Headers & Wall Clock** | Extracts `X-Caller-*` headers via `auth.HTTPMiddleware`; reads injected `clock.NowFunc` (`time.Now` in prod) via `clock.Module()`. | `clocktest.Module(t, now)` |

## Package layout

- **`main.go`**: The runnable Release Gatekeeper HTTP server (`fx.Lifecycle` + `http.Server`, `-addr`, `-trace`, `-state-dir`, `-artifacts-url`, `-directory-url`).
- **`internal/devfixture/`**: Local-dev fixture bootstrap (seeded `freeze.json`, Ed25519 keypair, local git repo, and localhost upstream HTTP+JSON server).
- **`cmd/client/`**: Pure `net/http.Client` walkthrough binary that sends sample HTTP+JSON requests to a running server (`-url`).
- **`domain/`**: Pure validated domain value types and sentinels (`ErrInvalidRequest`, `ErrNotFound`, `ParseEnvironment`).
- **`wire/`**: Immutable `InboundRequest` snapshot, strict/permissive JSON decoders, and snake_case JSON response DTOs.
- **`collab/`**: Domain-specific real I/O collaborators (`artifacts`, `directory`, `gitrepo`, `policyfile`, `keystore`, `ledger`, `auth`, `clock`) and their `*test` controller packages.
- **`gatekeeper/`**: Scopes (`scopes.go`, including keyed `ArtifactEntityScope`, keyed `AuthorEntityScope`, and post-write `PromotedScope`), wiring (`module.go`), HTTP router (`http.go`), per-RPC wire parsers (`*_wire.go`), pure derived DAG nodes (including `signature_check.go`, `freeze_window.go`, parallel `artifact_assessments.go`, and post-write `promotion_audit.go`), two scoped MultiBinder policy groups (`gate_policies` at `GateScope`: `freeze-window`, `author-risk`, `author-trust`; `artifact_policies` at `ArtifactScope`: `signature`, `vulnerabilities`, `freshness`, `no-wip-commits`, `no-dev-artifacts`, `artifact-builder-risk`), and RPC handlers.
- **`conventional/`**: Starts as a steel-manned idiomatic conventional Go monolith (`Service`, `GateEvalInput`/`ArtifactEvalInput`, stdlib `errGroup`, lazy resolver closures) through Step 6, then incorporates verbatim clean-room LLM commits for Step 6.5 (modularizing into 10 files with 9 collaborator interfaces in `deps.go` for unit testability) and Step 7 (`artifact-builder-risk` across all 4 endpoints), sharing `domain/`, `wire/`, and `collab/*` alongside its own integration harness ([`conventional/integration_test.go`](conventional/integration_test.go)).
- **`contracttest/`**: Shared black-box HTTP contract suite verifying both `gatekeeper/` and `conventional/` produce identical outputs, deduplication counts, post-write audit cache reuse, builder-risk enforcement, parallel branch timing, live `freeze.json` reloads, and Ed25519 verification—with **100.0% statement coverage** across all **12** production packages in `demo/`.
- **`tools/gencompare/`**: Extracts real Step 0 &rarr; Step 7 (9-step) diffs from `evolution/godi` & `evolution/conventional` and captures live unmodified `ServiceModule()` `scope.Recorder` traces into `../docs/data.js`.

## Run it

Start the Release Gatekeeper HTTP server from `demo/` (auto-bootstraps a local upstream HTTP+JSON server, seeded git repo, Ed25519 signing key, live `freeze.json`, and `promotions.jsonl`, printing all paths on startup):

```bash
cd demo
go run .
```

In another terminal, send real HTTP+JSON requests against the running server (the server logs each request's status and live `godi` DAG trace):

```bash
cd demo
go run ./cmd/client
```

Try editing the printed `freeze.json` path while the server is running—or restarting with `-state-dir ./my-state` to see `promotions.jsonl` persist `409 Conflict` duplicate checks across restarts.

Run the full test suite (100.0% statement coverage across every production package):

```bash
cd demo
go test -v -race -cover ./...
```
