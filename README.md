# godi

[![Go Reference](https://pkg.go.dev/badge/github.com/dustinheestand/godi.svg)](https://pkg.go.dev/github.com/dustinheestand/godi)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

Go primitives for building services as **scoped, one-way data graphs**, designed to pair naturally with [Uber `fx`](https://github.com/uber-go/fx) (or manual wiring).

> **See the trade-offs in real diffs before reading a line of API docs:**
> Explore the **[Interactive Comparison App](https://dustinheestand.github.io/godi/)** ([`docs/index.html`](docs/index.html))—a 9-step parallel evolution (`Step 0 → Step 6 → Step 6.5 → Step 7`) comparing `godi` against conventional Go (including a verbatim clean-room LLM modularization refactor at Step 6.5 and cross-endpoint feature at Step 7) on the exact same HTTP contract suite, with real `git diff`s, side-by-side unit tests, and live singleflight DAG traces.

```bash
go get github.com/dustinheestand/godi
```

Requires Go 1.26+. Core packages (`source`, `scope`, `fakesource`) use only the Go standard library; `fxscope` adds optional Uber `fx` wiring.

---

## Why `godi`?

Most service code isn't stateful—it derives data from inbound requests and read-only lookups, checks policies, and occasionally commits a write. Yet conventional Go services (and traditional DI containers) wire **behavior** instead of **data**:

- A shared helper takes arguments threaded down from every endpoint (`evaluateGate(ctx, author, env, ...)`), so adding one async lookup or cross-cutting check forces edits across unrelated handlers and orchestrators.
- To unit-test anything in isolation, teams either spin up the whole service or invent nominal `*Getter` interfaces and mock them—creating fragile, tautological tests that pass even when real wiring is broken.

`godi` flips data flow **one way** along a typed, singleflight-memoized DAG—and treats **untrusted inbound requests on the exact same footing as outbound I/O**.

### The honest trade-off (and why it matters even more with coding agents)

`godi` writes more files and more lines of wiring up front than a plain Go monolith (in [`demo/`](demo/), **2,251 vs. 1,069 prod LOC** at Step 6). For a tiny 2-endpoint CRUD service that can stay a monolith, don't use it.

The hidden catch shows up in **Step 6.5** and **Step 7**: when a clean-room coding agent (with zero `godi` or DI context) is asked to refactor that Step 6 monolith into modular, unit-testable components, conventional Go pays a brutal Java-in-Go tax all at once—jumping to **10 files / 1,495 prod LOC and 3,093 test LOC** with **10 nominal mock interfaces**, 3 useless pass-through `New*` constructors (`NewPromoter`, `NewAuthorResolver`, `NewArtifactLoader`), 4 mirror request DTOs, dead private aliases, and 9 hand-written mock/stub structs bypassing every real client—while `godi` changes **0 lines**. On the very next cross-cutting feature (Step 7, `artifact-builder-risk`), conventional Go re-invents a worse, single-entity copy of `godi/scope` by hand (a 70-line `AuthorScope` mutex/channel singleflight cache that never evicts canceled calls, an 11th interface immediately broken by `l.authors.(*AuthorResolver)`, a `.withAuthors()` clone hack, and eager wasted `Directory` RPCs even in `dev`/`staging`)—while `godi` actually writes **less** code (**+119/−11 vs. +193/−41 prod LOC**, **+334/−51 vs. +698/−30 test LOC**; steady state **2,359 vs. 1,647 prod LOC**), touches 0 RPC handlers, and lazily skips non-prod lookups.

Where those explicit boundaries pay off—for human reviewers and bounded-context coding agents alike—is **safe, verifiable evolution**:

- **Tiny blast radius & untouched proofs:** Adding a cross-cutting policy, an async fallback, a webhook, or a post-write audit leaves unrelated endpoints and existing unit tests untouched (`0` lines modified).
- **Capability manifests, not global bags:** Each node's `fx.In` struct declares the exact inputs it can read; opaque scope interfaces prevent downstream code from peeking at raw HTTP requests or sneaking in hidden side effects.
- **No mock interfaces to lie with:** Unit tests feed plain data (`fakesource`) into real `fx` wiring and wire real collaborators *only* where a node directly touches outside-world I/O. Integration tests run the entire unmodified production graph reusing those exact outside-world `*test` fakes.
- **Structural deduplication & concurrency:** Singleflight coalescing, parallel fan-out, multi-lifetime caching, and post-write causal ordering are enforced by the graph rather than manual `errGroup` discipline.

---

## The Mental Model (4 Concepts)

You don't need to internalize `fxscope`'s generics to read or review a `godi` service. The entire architecture is four ideas:

1. **Scope (`source.Scope`):** A lightweight lifetime token—an RPC request (`PromoteScope`), a per-item sub-scope (`DeploymentScope`), a value-keyed entity (`ArtifactEntityScope`), or a post-write receipt (`PromotedScope`).
2. **Source (`source.Source[S, T]`):** A lazy, singleflight-memoized read `func(context.Context, S) (T, error)`. Inbound JSON decoding, validation, async routing, and outbound RPCs all have the exact same type.
3. **Collaborator:** A real stateful outside-world boundary (`*http.Client` client, `fs.FS`, `git`, durable ledger) paired with a reusable `*test` behavioral fake—never hidden behind a mock interface.
4. **Explicit write → receipt scope:** Writes happen explicitly in RPC handlers and return a `Receipt`. Any post-write derivation enters a receipt-carrying scope (`PromotedScope{Pre, Receipt}`), reusing pre-write caches while guaranteeing post-write ordering at compile time.

> **How to read any `godi` repo in 30 seconds:** Open one feature file (e.g., [`freeze_policy.go`](demo/gatekeeper/freeze_policy.go) or [`promotion_audit.go`](demo/gatekeeper/promotion_audit.go)). Read its `fx.In` struct for its exact inputs, `produce` for its local logic, and `*_test.go` for its spec. Ignore `scopes.go` and `module.go` unless you are adding an RPC or changing lifetimes.

---

## Packages

| Package | Responsibility |
|---|---|
| [`source`](https://pkg.go.dev/github.com/dustinheestand/godi/source) | Core types (`Scope`, `ScopeMarker`, `Source[S, T]`, `Sources[S, T]`, `Ambient[T]`, `Const`, `ConstErr`) and concurrent fetch helpers (`Group`, `NewGroup`, `Source.Fetch`, `Sources.Fetch`, `Sources.FanOut`, `Ambient.Fetch`, `FetchFunc`). |
| [`scope`](https://pkg.go.dev/github.com/dustinheestand/godi/scope) | Concrete-type and value-keyed singleflight memoization (`Enter`, `EnterKeyed`, `EnteredCache`, `Scoped`, `Memoize`, `Map`), polymorphic dispatch (`For`, `Dispatch`), `ErrorCachePolicy`, active-scope introspection (`ActiveScopes`), and DAG tracing (`Tracer`, `Recorder`). |
| [`fxscope`](https://pkg.go.dev/github.com/dustinheestand/godi/fxscope) | Optional Uber `fx` wiring DSL with composable typed `Binding[S, T]` constructors (`Provide`, `From`, `Map`, `MapPure`), scope registration (`RegisterScope`), and startup-exhaustiveness dispatch (`Dispatch`, `Case`, `ForwardCase`, `ErrMissingDispatchCase`). |
| [`fakesource`](https://pkg.go.dev/github.com/dustinheestand/godi/fakesource) | Late-bound unit-test helpers (`Producing`, `Entry`, `ProducingEntries`, `Ambient`) with opaque scope-token mutation detection and entered-subscope verification. |

---

## Quick Start

### 1. Define a scope and a configure-time `*Module` struct

Configure-time structs exist only inside DI (never escaped to callers), end in `Module`, and expose a value-receiver `produce` method:

```go
type RequestScope struct {
	Req MyRequest
}

func (RequestScope) ThisIsAScope(source.ScopeMarker) {}

type authorTrustModule struct {
	fx.In

	Author   source.Source[RequestScope, AuthorHandle]
	Registry *registry.Registry
}

func (m authorTrustModule) produce(ctx context.Context, s RequestScope) (TrustLevel, error) {
	handle, err := m.Author(ctx, s)
	if err != nil {
		return TrustUntrusted, err
	}
	return m.Registry.LookupTrust(ctx, handle)
}
```

### 2. Wire with singleflight memoization and enter the scope

With `fxscope` (or plain `fx.Provide(scope.Scoped(authorTrustModule.produce))` / manual wiring):

```go
fx.Options(
	// Boundary extractor: memoized per RequestScope (real HTTP/JSON nodes decode & validate here).
	fxscope.From(func(s RequestScope) (AuthorHandle, error) {
		return s.Req.Author, nil
	}, scope.WithName("authorHandle")),

	// Derived node: singleflight-memoized per RequestScope.
	fxscope.Provide(authorTrustModule.produce, scope.WithName("authorTrust")),
)
```

At the RPC entry point, attach the scope cache to `ctx`:

```go
s := RequestScope{Req: req}
ctx = scope.Enter(ctx, s)
trust, err := h.trust(ctx, s)
```

---

## Core Patterns

### Polymorphic scope interfaces & startup exhaustiveness

Different endpoints deliver wildly different wire shapes (strict JSON, path params + optional JSON with async fallback, permissive third-party webhooks). Instead of eagerly mapping every endpoint into one unified request struct upfront, wrap each endpoint's raw wire snapshot in its own concrete scope and connect shared downstream modules through **pure marker interfaces**:

```go
type AuthorScopeMarker struct{}

type AuthorScope interface {
	source.Scope
	IsAuthorScope(AuthorScopeMarker)
}

type GateScopeMarker struct{}

type GateScope interface {
	AuthorScope
	IsGateScope(GateScopeMarker)
}
```

- **Collision-proof markers:** Each boundary capability takes its own package-qualified empty `struct{}` (`AuthorScopeMarker`, `GateScopeMarker`) with a distinct method name (`IsAuthorScope`, `IsGateScope`), preventing silent cross-package interface collisions while letting one concrete scope implement many capabilities.
- **Composable `fxscope` dispatch:** Concrete RPC scopes register boundary nodes into `fxscope.Dispatch[AuthorScope, AuthorHandle]()` via `fxscope.Case[AuthorScope](binding)` (composing orthogonally with `Provide`, `From`, `Map`, and `MapPure`).
- **Startup exhaustiveness (`fxscope.RegisterScope`):** Concrete scopes are registered automatically by `Binding` constructors and explicitly alongside RPC handlers via `fxscope.RegisterScope[Concrete]()`. At `fx` startup, every `Dispatch` table verifies that every concrete scope implementing its interface has a matching case—returning `fxscope.ErrMissingDispatchCase` instead of failing on cold branches at runtime.
- **Concrete-type cache sharing:** `scope.Enter(ctx, PromoteScope{...})` attaches one cache keyed by `reflect.TypeOf(s)`. Every `AuthorScope`, `GateScope`, and `PromoteScope` node shares that cache automatically—so decoding JSON once and fetching a remote record once use the exact same singleflight mechanism.
- **Compositional derived scopes at scale:** Purely compositional scopes that add *no* new boundary inputs simply embed existing interfaces with **no** marker method of their own (`type BazScope interface { AuthorScope; FooScope; BarScope }`), so existing concrete RPC scopes satisfy them automatically. When an existing node widens across domains (`AuthorScope` → `BazScope`), `fx` graph validation catches every consumer `fx.In` key that needs updating—declarative type wiring rather than threading parameters down call stacks.
- **Shared sub-capabilities (`fxscope.ForwardCase`):** When multiple concrete scopes share a sub-capability (`GitPushScope` and `GitTagScope` both implement `CommitScope`) whose derived `Source[CommitScope, AuthorHandle]` feeds a wider dispatch table (`AuthorScope`), bridge each concrete scope explicitly with `fxscope.ForwardCase[AuthorScope, AuthorHandle](func(s GitTagScope) CommitScope { return s })`—O(1), exhaustiveness-checked, and sharing one cache entry without double-memoization.

### Multi-lifetime scopes, keyed entity pools (`EnterKeyed`), `source.Group`, and `scope.Map`

Marker-interface composition applies to capabilities sharing **one cache lifetime**. When a child scope spans multiple lifetimes (for example, `POST /v1/deployments/batch-check`, where `AuthorScope` lives at the request lifetime while `EnvScope` lives per deployment), hold each parent lifetime as a field on the child struct—and use `scope.EnterKeyed[K](ctx)` for request-scoped, value-keyed entity deduplication:

```go
// Pure comparable value key entered once per request: ctx = scope.EnterKeyed[ArtifactEntityScope](ctx)
type ArtifactEntityScope struct{ ID ArtifactID }

func (ArtifactEntityScope) ThisIsAScope(source.ScopeMarker) {}

type ArtifactScope struct {
	Author AuthorScope         // request lifetime (BatchCheckScope or GateScope)
	Env    EnvScope            // deployment lifetime (DeploymentScope or GateScope)
	Entity ArtifactEntityScope // keyed request pool: equal IDs coalesce across deployments
}

func (ArtifactScope) ThisIsAScope(source.ScopeMarker) {}
```

- **`scope.EnterKeyed[K]`** coalesces concurrent or repeated calls with equal `K` values (e.g. `"api@v1"` checked in both `staging` and `prod`) onto one singleflight cache while isolating distinct keys. `EnterKeyed` validates at entry that `K` is a comparable value type with no interface fields; all entries are GC'd when `ctx` ends.
- **`source.Group`** fetches dependencies concurrently into plain locals (`Source.Fetch`, `Sources.Fetch`, `Ambient.Fetch`):
  ```go
  var (
  	art      ArtifactRecord
  	verdicts []PolicyVerdict
  )
  g := source.NewGroup(ctx)
  m.Artifact.Fetch(g, s, &art)
  m.Policies.Fetch(g, s, &verdicts)
  if err := g.Wait(); err != nil {
  	return ArtifactAssessment{}, err
  }
  ```
- **`scope.Map`** fans out a child-scope `Source` across a slice in parallel, entering each child scope automatically while inheriting parent caches:
  ```go
  assessments, err := scope.Map(ctx, artifacts, func(id ArtifactID) ArtifactScope {
  	return ArtifactScope{Author: s, Env: s, Entity: ArtifactEntityScope{ID: id}}
  }, m.Assess)
  ```

### Plugin groups (`fx.Group`)

Register independent plugins into an `fx` MultiBinder value group:

```go
fx.Provide(
	fx.Annotate(
		scope.Scoped(signaturePluginModule.produce),
		fx.ResultTags(`group:"artifact_policies"`),
	),
)
```

Orchestrators consume `source.Sources[ArtifactScope, PolicyVerdict]` (or `source.Sources[GateScope, PolicyVerdict]`) and evaluate them concurrently via `.Fetch(g, s, &verdicts)` or `.FanOut(ctx, s)`. The orchestrator never knows what inputs any plugin requires, and diamond dependencies across plugins coalesce automatically.

### Writes and post-write receipt scopes

Read-only derivation lives in `source.Source` nodes; writes are owned explicitly by RPC handlers via injected write functions returning a receipt (`func(ctx, RecordRequest) (Receipt, error)`).

When post-write work (audit payloads, response enrichment, post-commit notifications, or reads that must observe committed state) needs **both** the `Receipt` and pre-write derived values, enter a distinct receipt-carrying scope **after** the write succeeds:

```go
type PromotedScope struct {
	Pre     GateScope
	Receipt domain.PromotionReceipt
}

func (PromotedScope) ThisIsAScope(source.ScopeMarker) {}

// Inside the RPC handler, only after Record succeeds:
receipt, err := m.Record(ctx, recordReq)
if err != nil {
	return wire.PromoteResponse{}, err
}
post := PromotedScope{Pre: s, Receipt: receipt}
postCtx := scope.Enter(ctx, post)
audit, err := m.Audit(postCtx, post)
```

- **Compile-time causal ordering:** No `Source[PromotedScope, T]` can run before a `Receipt` exists.
- **Zero-cost pre-write cache reuse:** Post-write modules read `m.Risk(ctx, s.Pre)`, `m.Freeze(ctx, s.Pre)`, and `m.Artifact(ctx, ArtifactEntityScope{ID: id})` straight from pre-write caches with **0 redundant outbound RPCs**.
- **Post-write cache isolation:** Post-commit reads memoized on `PromotedScope` never collide with pre-write caches.

### Memoization, error caching, `ActiveScopes` & tracing

- **Singleflight & cancellation:** Concurrent waiters coalesce onto one execution. One waiter's timeout cancels only its own wait; cancelling *all* waiters (or the root `ctx` passed to `scope.Enter`) cancels and evicts the computation.
- **Error caching:** `scope.DefaultErrorCachePolicy` caches domain errors for the scope while evicting `context.Canceled` and `context.DeadlineExceeded`. Override per node with `scope.WithErrorCachePolicy(...)`, `scope.CacheNoErrors()`, `scope.CacheAllErrors()`, or `scope.WithoutMemoization()`.
- **Active-scope introspection:** `scope.ActiveScopes(ctx)` returns entered scopes from outermost to innermost (e.g. `["gatekeeper.PromoteScope", "gatekeeper.ArtifactEntityScope (keyed)", "gatekeeper.PromotedScope"]`). `scope.ErrScopeNotEntered` automatically embeds this stack for immediate diagnosis.
- **Tracing:** Attach `scope.NewRecorder()` via `scope.WithTracer(ctx, rec)` to measure per-node computes, cache hits, coalescing, and errors.

---

## Testing Without Mocks

Two clean tiers—no mock interfaces, no internal edge cutoffs:

1. **Unit tests (`fakesource` + `testController`):** Wire the real module through `fx`, inject plain data via `fakesource.Producing` / `fakesource.ProducingEntries` (which detect scope mutation and verify `scope.Enter` / `scope.Map` isolation), and wire a real collaborator's `*test` fake *only* where the module directly calls outside-world I/O:
   ```go
   type testController struct {
   	author    AuthorHandle
   	authorErr error
   	registry  *registrytest.Controller
   }

   func setUp(t *testing.T, req testScope) (authorTrustModule, *testController) {
   	t.Helper()
   	reg, regCtrl := registrytest.New(t)
   	ctrl := &testController{registry: regCtrl}
   	sut := authorTrustModule{
   		Author:   fakesource.Producing(t, req, &ctrl.author, &ctrl.authorErr),
   		Registry: reg,
   	}
   	return sut, ctrl
   }

   func TestAuthorTrust(t *testing.T) {
   	req := testScope{token: "opaque"}
   	sut, ctrl := setUp(t, req)
   	ctrl.author = "alice"
   	ctrl.registry.SeedAuthor(...)

   	got, err := sut.produce(t.Context(), req)
   	...
   }
   ```
2. **Integration tests:** Live in an external `package <pkg>_test`, exercise the unmodified `ServiceModule()` strictly over `http.Handler`, and reuse the exact same outside-world `*test.Module(t)` fakes (loopback `httptest.NewServer`, `os.DirFS(t.TempDir())`, real `git init`, real Ed25519 keys, real JSONL ledger).

Using a coding agent with `godi`? See [`AGENTS.md`](AGENTS.md) and [`demo/TESTING.md`](demo/TESTING.md) for the exact architectural and testing invariants used across this repository.

---

## Sample App (`demo/`) & Interactive Comparison (`docs/`)

- **[Interactive Comparison App (Live)](https://dustinheestand.github.io/godi/)** ([`docs/index.html`](docs/index.html)) — Step through `Step 0 → Step 7` (9 steps, including clean-room Step 6.5) with real `git diff`s, blast-radius maps, side-by-side unit/integration tests, and live `scope.Recorder` traces.
- **`demo/gatekeeper/` vs. `demo/conventional/`** — Both share `demo/domain`, `demo/wire`, and `demo/collab/*`, and pass the identical black-box HTTP contract suite ([`demo/contracttest/`](demo/contracttest/contract.go)) at **100.0% statement coverage** across all 12 production packages.
- **`evolution/godi` & `evolution/conventional`** — Parallel 9-commit branches (`Step 0` baseline → `Step 1` live `freeze.json` → `Step 2` `AuthorRiskScore` diamond → `Step 3` lazy ticket routing → `Step 4` git-tag webhook → `Step 5` 3-lifetime batch check + keyed dedup → `Step 6` post-write `PromotedScope` audit → `Step 6.5` clean-room modularization refactor [0 changes in `godi`] → `Step 7` keyed `AuthorEntityScope` + `artifact-builder-risk`), each verified passing `go vet` and `-race` at 100.0% coverage. Regenerate `docs/data.js` anytime with `cd demo && go run ./tools/gencompare`.
- **[`demo/README.md`](demo/README.md)**, **[`demo/EVOLUTION.md`](demo/EVOLUTION.md)**, **[`demo/TESTING.md`](demo/TESTING.md)** — endpoint reference, evolution notes, and testing guide.

```bash
cd demo
go run .              # start the Release Gatekeeper HTTP server on 127.0.0.1:8080
go run ./cmd/client   # (in another terminal) send sample HTTP+JSON requests to it
go test -v -race -cover ./...
```

## License

[MIT](LICENSE)
