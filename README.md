# godi

[![Go Reference](https://pkg.go.dev/badge/github.com/dustinheestand/godi.svg)](https://pkg.go.dev/github.com/dustinheestand/godi)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

Go primitives for building programs as **scoped, one-way data graphs**, designed to pair naturally with [Uber `fx`](https://github.com/uber-go/fx) (or manual wiring).

```bash
go get github.com/dustinheestand/godi
```

Requires Go 1.25+. Core packages (`source`, `scope`, `fakesource`) use only the Go standard library; `fxscope` adds optional Uber `fx` integration.

---

## Why `godi`?

In most services, very little is genuinely stateful—the bulk of the code derives data from requests and read-only lookups. Yet traditional DI containers (Guice, Wire, Fx) wire *behavior* rather than *data*.

Consider two RPCs that both need a derived value `Corge`, where one input comes from `reqA.Foo.Baz` in RPC A and from `reqB.Bar.Quux.Grault` in RPC B. Without scoped data bindings, you are forced to create a stateless `CorgeGetter` interface whose method accepts that input as an argument. Now data flows **both ways**:

- **Up** through the DI graph (*"get a `CorgeGetter` from the container"*), and
- **Down** through the call stack (*"pass `req.Foo.Baz` into `corgeGetter.GetCorge(...)`"*).

Before long you are defining nominal `*Getter` interfaces everywhere and mocking their behavior in tests—even though your code only ever wanted a `Corge`, and your tests only want to say *"assuming I have this `Corge`, what are my outputs?"*

`godi` keeps data flowing **one way** along a typed DAG, treating **inbound requests as untrusted I/O on the same footing as outbound lookups**:

- **Raw wire inputs at the boundary:** Concrete request scopes wrap raw wire requests directly (e.g., an immutable HTTP request snapshot with unparsed JSON bytes, path params, and headers—not a pre-mapped domain request struct). Parsing, validation, and async resolution all happen lazily inside memoized boundary `source.Source[S, T]` nodes returning `(T, error)`.
- **Derived data** is modeled as `source.Source[S, T]` (`func(context.Context, S) (T, error)`) over an explicit scope token `S`. Downstream modules never see wire formats and cannot distinguish an inbound validation failure from an outbound lookup failure.
- **Memoization** uses singleflight semantics stored per scope type on `context.Context` (`scope.Enter`, `scope.Scoped`)—so decoding a JSON body once and fetching a remote record once share the exact same mechanism.
- **Stateful collaborators** remain real objects with deliberate behavioral APIs—never mocked, and configured for tests via a dedicated `(*Thing, *Controller)` test package.

---

## Packages

| Package | Responsibility |
|---|---|
| [`source`](https://pkg.go.dev/github.com/dustinheestand/godi/source) | Core types (`Scope`, `ScopeMarker`, `Source[S, T]`, `Sources[S, T]`, `Ambient[T]`, `Const`, `ConstErr`) and concurrent fetch helpers (`Group`, `NewGroup`, `Source.Fetch`, `Sources.Fetch`, `Sources.FanOut`, `Ambient.Fetch`, `FetchFunc`). |
| [`scope`](https://pkg.go.dev/github.com/dustinheestand/godi/scope) | Concrete-type and value-keyed singleflight memoization (`Enter`, `EnterKeyed`, `EnteredCache`, `Scoped`, `Memoize`, `Map`), extensible polymorphic dispatch (`For`, `Dispatch`), configurable `ErrorCachePolicy`, active-scope introspection (`ActiveScopes`), and optional DAG tracing (`Tracer`, `Recorder`). |
| [`fxscope`](https://pkg.go.dev/github.com/dustinheestand/godi/fxscope) | Optional Uber `fx` wiring DSL with composable typed `Binding[S, T]` constructors (`Provide`, `From`, `Map`, `MapPure`), concrete scope registration (`RegisterScope`), and exhaustiveness-checked polymorphic dispatch tables (`Dispatch`, `Case`, `ForwardCase`, `ErrMissingDispatchCase`). |
| [`fakesource`](https://pkg.go.dev/github.com/dustinheestand/godi/fakesource) | Late-bound unit-test helpers (`Producing`, `Entry`, `ProducingEntries`, `Ambient`) with opaque scope-token mutation detection and entered-subscope verification. |

---

## Quick Start

### 1. Define a scope and a configure-time `*Module` struct

By convention, configure-time structs end in `Module` (to distinguish them from runtime data types) and expose an unexported value-receiver `produce` method:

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

### 2. Bind into `fx` with singleflight memoization

Go's method expression `authorTrustModule.produce` matches `scope.Scoped` with zero reflection and full type inference:

```go
fx.Provide(
	// Boundary binding: extract & validate AuthorHandle from RequestScope
	// (in real HTTP/JSON or protobuf services, boundary nodes decode and validate
	// raw wire inputs and return errors; see demo/).
	func() source.Source[RequestScope, AuthorHandle] {
		return func(_ context.Context, s RequestScope) (AuthorHandle, error) {
			return s.Req.Author, nil
		}
	},
	// Derived node: memoized per RequestScope with singleflight
	scope.Scoped(authorTrustModule.produce),
)
```

At the RPC entry point, enter the scope on `ctx`:

```go
s := RequestScope{Req: req}
ctx = scope.Enter(ctx, s)
trust, err := h.trust(ctx, s)
```

---

## Patterns

### Sharing derived data across multiple RPCs (Polymorphic Scope Interfaces)

Inbound requests across different RPCs are rarely uniform—one endpoint sends a strict JSON body (`POST /v1/dry-run`), another splits inputs across a URL path parameter, HTTP headers, and optional JSON (`POST /v1/releases/{ticket_id}/promote`), and a third delivers an ugly third-party webhook payload (`POST /webhooks/git-tag`).

Rather than eagerly mapping wire payloads into a unified domain request struct before entering the graph, define narrow **polymorphic scope marker interfaces** and wrap each endpoint's raw wire request directly in its concrete scope:

```go
// Boundary capability scopes: each owns fxscope.Dispatch inputs and defines an
// exported empty marker struct + uniquely named marker method.
type AuthorScopeMarker struct{}

type AuthorScope interface {
	source.Scope
	IsAuthorScope(AuthorScopeMarker)
}

type GateScopeMarker struct{}

// Composed boundary scope: embeds AuthorScope and adds GateScope's own boundary inputs.
type GateScope interface {
	AuthorScope
	IsGateScope(GateScopeMarker)
}
```

Each RPC wraps its raw inbound wire snapshot in a concrete scope struct (`DryRunScope`, `PromoteScope`, `CommitPromoteScope`) and registers memoized, fallible boundary `Source` providers into `fxscope.Dispatch` tables via `fxscope.Case[Iface](binding)` (composing orthogonally with `fxscope.Provide`, `fxscope.From`, `fxscope.Map`, and `fxscope.MapPure`). Because `AuthorScope` and `GateScope` expose no data getters, downstream modules are forced at compile time to consume typed `source.Source[AuthorScope, ...]` / `source.Source[GateScope, ...]` values:

- **Collision-proof marker methods:** Passing a package-qualified empty `struct{}` (`source.ScopeMarker`, `AuthorScopeMarker`, `GateScopeMarker`) makes silent cross-package interface collisions impossible—even if two packages pick the same method name, their signatures differ, and combining them on one concrete scope is a compile error rather than silent aliasing. Because Go has no method overloading, each boundary scope still uses a distinct method name (`IsAuthorScope`, `IsGateScope`) so one concrete RPC scope can implement multiple capabilities.
- **Startup exhaustiveness verification (`fxscope.RegisterScope` / `fxscope.ErrMissingDispatchCase`):** `Provide`, `From`, `Map`, `MapPure`, `Case`, and `ForwardCase` register concrete scopes automatically, and RPC handlers declare their concrete scope explicitly via `fxscope.RegisterScope[Concrete]()`. At `fx` startup, every wired `Dispatch` table verifies that every registered concrete scope implementing its interface has a matching case, turning forgotten cases into startup errors instead of runtime `scope.ErrUnhandledScope` failures on cold branches.
- The entire shared data graph is wired **once** in `fx` (no generics, no `fx.Private`, no type assertions).
- **Concrete-type cache sharing:** `scope.Enter(ctx, PromoteScope{Req: rawReq})` attaches a single cache keyed by concrete type `PromoteScope`. Every source defined over `AuthorScope`, `GateScope`, or `PromoteScope`—including singleflight JSON body decoding—automatically shares that cache.
- **Inbound parsing = outbound I/O (`fxscope.Dispatch` / `fxscope.Case`):** Decoding JSON once (`commitPromotePayload`), validating a webhook tag ref (`refs/tags/<env>/<tag>`), falling back to an async ticket-routing lookup when `destination.env` is omitted, or resolving `CommitSHA -> CommitRecord -> AuthorEmail -> AuthorHandle` are all lazy, memoized `(T, error)` nodes—none of them run eagerly if unused or overridden.
- Adding a new RPC scope requires **zero rewiring** of downstream modules, plugins are plain `fx.Option` values, and unmodified `ServiceModule()` integration tests reuse the behavioral `*test` fakes from each outside-world collaborator directly.

### Composing and evolving polymorphic scopes at scale

In a larger program, distinguish **boundary capability scopes** (which own `fxscope.Dispatch` inputs and carry a nominal marker method taking a named `struct{}` argument) from **purely compositional derived scopes** (which introduce *no* new boundary inputs and only combine existing capabilities):

```go
// Purely compositional scope: embeds AuthorScope, FooScope, and BarScope
// with NO IsBazScope(...) marker method of its own.
type BazScope interface {
	AuthorScope
	FooScope
	BarScope
}
```

Omitting a nominal marker method on purely compositional scopes leverages Go's structural typing:

- **Zero concrete-scope boilerplate:** Every concrete RPC scope that already implements `AuthorScope`, `FooScope`, and `BarScope` satisfies `BazScope` automatically—introducing a new derived `Baz` node requires zero edits to existing RPC scopes.
- **Automatic call-site contravariance and cache sharing:** Inside `bazModule`, passing `s` (`BazScope`) to `m.Author(ctx, s)`, `m.Foo(ctx, s)`, and `m.Bar(ctx, s)` compiles directly, and any wider downstream scope embedding those capabilities can pass its scope directly to `m.Baz(ctx, s)`. Because memoization keys on the underlying concrete type (`reflect.TypeOf(s)`), overlapping capability intersections automatically share one request cache and coalesce diamond dependencies.

**How scope widening evolves over time:** Even though call sites are contravariant in `S`, `source.Source[S, T]` is **invariant** in `S` as an `fx` DI key (`source.Source[AuthorScope, Baz]` and `source.Source[BazScope, Baz]` are distinct bindings):

- **Shared domain scopes (`AuthorScope` → `BazScope`):** If a node starts on `AuthorScope` and later grows a dependency on `FooScope`, moving it to `BazScope` requires updating consumers' `fx.In` field types (`source.Source[AuthorScope, Baz]` → `source.Source[BazScope, Baz]`) and unit-test `fakesource.Producing[...]` type parameters. Because `fx` resolves by `reflect.Type` at graph validation, an `fx.ValidateApp` / integration test catches every consumer that still references the old key immediately. While mechanical, this is strictly declarative type wiring—unlike conventional Go, where adding a dependency forces threading new data arguments down every intermediate helper signature and call stack.
- **Owned compositional scopes (`BazScope` upfront):** When a cross-domain aggregator already owns a dedicated compositional `BazScope`, later adding `QuxScope` to `BazScope` requires **zero** `fx.In` changes in downstream consumers that embed `BazScope`—missing capabilities surface directly as **compile errors** on any concrete RPC scope that lacks `QuxScope`. Keep cohesive domain scopes for closely related nodes rather than minting a scope per node, and reach for a dedicated compositional scope when bridging independent capability domains.
- **MultiBinder groups (`source.Sources[S, T]`):** Every plugin in a group shares the same `S` (e.g., `GateScope`). Adding a capability requirement to one plugin widens the group's shared scope to every concrete RPC entering that group.
- **Unit-test double composition:** Embed upstream opaque test doubles (`type opaqueGateScope struct { opaqueAuthorScope }`) so adding a capability to an upstream scope updates one test helper rather than rippling across downstream test files.
- **Concrete-only dispatch & shared sub-capabilities (`fxscope.ForwardCase`):** `scope.Dispatch` intentionally keys strictly on concrete scope types—avoiding ambiguous multi-interface dispatch when one concrete RPC scope implements two overlapping sub-capabilities. When multiple concrete RPC scopes share a sub-capability (e.g., `GitPushScope` and `GitTagScope` both implement `CommitScope`) whose derived `source.Source[CommitScope, AuthorHandle]` satisfies a wider dispatch table (`AuthorScope`), bridge each concrete scope explicitly with `fxscope.ForwardCase`:
  ```go
  fxscope.Dispatch[AuthorScope, AuthorHandle]()
  fxscope.ForwardCase[AuthorScope, AuthorHandle](func(s GitPushScope) CommitScope { return s })
  fxscope.ForwardCase[AuthorScope, AuthorHandle](func(s GitTagScope) CommitScope { return s })
  ```
  Each forwarding entry stays O(1), catches duplicate or missing cases at `fx` startup, and shares one concrete-type memoization cache entry across `AuthorScope` and `CommitScope` without double-memoization.

### Nested scopes, `source.Group`, and `scope.Map`

Marker-interface composition only applies to capabilities sharing the **same cache lifetime** (because `scope.Enter` keys memoization by `reflect.TypeOf(s)`). When a child scope spans multiple parent lifetimes—for example, `POST /v1/deployments/batch-check` where `AuthorScope` lives at the request lifetime (`BatchCheckScope`) while `EnvScope` lives at a per-deployment sub-scope (`DeploymentScope`)—hold each parent lifetime as an explicit field on the child struct rather than flattening parent markers onto the child:

```go
// Pure comparable entity scope keyed by ArtifactID (entered once per HTTP
// request via scope.EnterKeyed[ArtifactEntityScope](ctx)).
type ArtifactEntityScope struct {
	ID ArtifactID
}

func (ArtifactEntityScope) ThisIsAScope(source.ScopeMarker) {}

type ArtifactScope struct {
	Author AuthorScope
	Env    EnvScope
	Entity ArtifactEntityScope
}

func (ArtifactScope) ThisIsAScope(source.ScopeMarker) {}
```

For release-gate RPCs (`GateScope` embeds both `AuthorScope` and `EnvScope`), both parent handles point to the same request scope (`ArtifactScope{Author: s, Env: s, Entity: ArtifactEntityScope{ID: id}}`). For 3-lifetime batch checks, `Author` points to `BatchCheckScope` while `Env` points to `DeploymentScope`—guaranteeing `AuthorProfile` and `AuthorTrust` compute once across all deployments and artifacts—while `Entity` hits the request-scoped `scope.EnterKeyed[ArtifactEntityScope](ctx)` pool so repeated artifacts (such as `"api@v1"` checked in both `staging` and `prod`) are fetched, scanned, and Ed25519-verified **once** per request.

### Request-scoped value-keyed entity pools (`scope.EnterKeyed`)

Marker interfaces on a request scope model a *single* role per concrete scope (`PromoteScope` can only hold one `AuthorScope` cache). When one request evaluates the same subgraph for **multiple instances of an entity**—such as two roles (`Initiator` + `Reviewer`), repeated `ArtifactRecord.BuiltBy` authors across a bundle, or `"api@v1"` appearing in both `staging` and `prod` deployments—attach a request-scoped, value-keyed pool via `scope.EnterKeyed[K](ctx)`:

```go
ctx = scope.EnterKeyed[ArtifactEntityScope](ctx)
```

- **Value-keyed singleflight:** Concurrent or repeated calls with equal `K` values coalesce onto one singleflight cache; distinct `K` values get isolated caches and run concurrently.
- **Zero changes to `source`, `fxscope`, or `fakesource`:** Polymorphic sources defined over any interface `K` implements share the per-key cache automatically, and `fakesource.ProducingEntries` works unchanged.
- **Pure value keys only:** `EnterKeyed[K]` validates at entry that `K` is a concrete comparable type containing no interface fields (avoiding Go's runtime map-key panic on interfaces holding non-comparable structs). All per-key caches inherit `ctx`'s lifetime and are garbage-collected when the request finishes.

Child modules declare per-artifact and parent-scope dependencies directly and fetch them concurrently into plain local values with `source.Group` (`Source.Fetch`, `Sources.Fetch`, `Ambient.Fetch`):

```go
func (m artifactAssessmentModule) produce(ctx context.Context, s ArtifactScope) (ArtifactAssessment, error) {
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
	return buildArtifactAssessment(art, verdicts), nil
}
```

To fan out a child-scope `Source` across a slice (automatically calling `scope.Enter` per item while sharing parent scope caches), use `scope.Map`:

```go
assessments, err := scope.Map(ctx, artifacts, func(id ArtifactID) ArtifactScope {
	return ArtifactScope{Author: s, Env: s, Entity: ArtifactEntityScope{ID: id}}
}, m.Assess)
```

### Plugin architectures (MultiBinder / `fx.Group`)

Plugins register `source.Source` nodes into an `fx` value group:

```go
fx.Provide(
	fx.Annotate(
		scope.Scoped(signaturePluginModule.produce),
		fx.ResultTags(`group:"artifact_policies"`),
	),
)
```

The orchestrator consumes `source.Sources[ArtifactScope, PolicyVerdict]` via `group:"artifact_policies"` (and request-level policies via `source.Sources[GateScope, PolicyVerdict]` in `group:"gate_policies"`) and evaluates them concurrently with `.Fetch(g, s, &verdicts)` or `.FanOut(ctx, s)`. It never needs to know what data any plugin requires, and diamond dependencies across plugins automatically coalesce onto a single in-flight call.

### Writes and post-write receipt scopes

Read-only derivation lives in the `source.Source` graph. Writes are owned explicitly by the RPC handler via injected write functions accepting a request struct and returning a receipt (`func(ctx, RecordRequest) (Receipt, error)`).

When post-write work (audit payloads, response enrichment, post-commit notifications, or reads that must observe committed state) depends on **both** the write's `Receipt` and pre-write derived values, model the post-write phase as a distinct scope carrying the `Receipt` alongside the pre-write scope handle:

```go
type PromotedScope struct {
	Pre     GateScope
	Receipt domain.PromotionReceipt
}

func (PromotedScope) ThisIsAScope(source.ScopeMarker) {}
```

Inside the RPC handler, enter `PromotedScope` only **after** the write succeeds:

```go
receipt, err := m.Record(ctx, recordReq)
if err != nil {
	return wire.PromoteResponse{}, err
}
post := PromotedScope{Pre: s, Receipt: receipt}
postCtx := scope.Enter(ctx, post)
audit, err := m.Audit(postCtx, post)
```

This provides three structural guarantees without widening pre-write orchestrators into multi-field return bags:

- **Compile-time causal ordering:** Because `PromotedScope` cannot be constructed until `Receipt` exists, no post-write `Source[PromotedScope, T]` can accidentally execute before the write succeeds.
- **Zero-cost pre-write cache reuse:** Post-write nodes read `m.Risk(ctx, s.Pre)`, `m.Freeze(ctx, s.Pre)`, and `m.Artifact(ctx, ArtifactEntityScope{ID: id})`—hitting the exact singleflight caches already populated on `ctx` before the write with **0 redundant outbound RPCs**.
- **Post-write cache isolation:** Any new post-commit reads memoized on `PromotedScope` live in their own cache and never collide with pre-write caches—preventing stale pre-write reads from leaking into post-write derivations.

### Memoization semantics, error caching & tracing

- **Singleflight & cancellation:** Concurrent callers coalesce onto a single execution. If one caller's local context times out, that caller stops waiting immediately without aborting the shared computation for other waiters; if *all* waiters cancel (or the root `ctx` passed to `scope.Enter` cancels), the computation is cancelled and evicted.
- **Error caching:** By default (`scope.DefaultErrorCachePolicy`), domain errors are cached for the scope while `context.Canceled` and `context.DeadlineExceeded` are evicted for retry. Customize per node with `scope.WithErrorCachePolicy(...)`, `scope.CacheNoErrors()`, `scope.CacheAllErrors()`, or `scope.WithoutMemoization()`.
- **Active-scope introspection:** Call `scope.ActiveScopes(ctx)` to inspect the stack of entered scopes on `ctx` from outermost to innermost (e.g. `["gatekeeper.PromoteScope", "gatekeeper.ArtifactEntityScope (keyed)", "gatekeeper.PromotedScope"]`) for logging, assertions, or debugging. Missing-scope errors (`scope.ErrScopeNotEntered`) automatically include the active scope stack so miswired scope hierarchies diagnose themselves immediately.
- **Tracing:** Attach a `scope.NewRecorder()` with `scope.WithTracer(ctx, rec)` to inspect per-node compute counts, cache hits, and singleflight coalescing across a request.

---

## Testing Without Mocks

### Pure data modules: `fakesource` + `testController`

In unit tests, `setUp(t, req)` wires the bare `*Module` struct using `fakesource.Producing(t, req, &ctrl.field, &ctrl.fieldErr)` and returns `(sut, *testController)`:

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

	got, err := sut.produce(context.Background(), req)
	...
}
```

- **Late binding:** Each test sets only the controller fields relevant to that scenario.
- **Opaque scope enforcement:** `fakesource.Producing` snapshots `req` at setup time and fails the test if the module under test mutates or swaps the scope token (without requiring tests to enter ancestor scopes back to the root).
- **Subscope entry & fan-out verification:** For code that actually constructs and enters a scope (RPC handlers calling `scope.Enter` or parent modules fanning out via `scope.Map`), `fakesource.ProducingEntries(t, &ctrl.entries)` matches each constructed scope against a late-bound `[]fakesource.Entry[S, T]`, verifies `scope.Enter` was called on `ctx`, and fails if two distinct child scopes accidentally share one entered cache.
- **Stateful collaborators:** Collaborator packages provide `New(t) (*Thing, *Controller)` returning a *real* test-configured instance alongside a behavioral controller (`SeedAuthor`, `FailAuthorLookups`, etc.) embedded in the local `testController`—so tests express how a collaborator should behave without ever knowing about its internals or its dependencies' dependencies.

---

## Sample App (`demo/`) & Interactive Comparison (`docs/`)

In steady state, a scoped data graph can look like YAGNI compared to conventional Go. To evaluate the trade-offs honestly—including where conventional Go wins—the repository ships **both** implementations side by side against the same black-box HTTP contract test suite and a verified 7-step parallel evolution history (`Step 0 → Step 6`):

- **[Interactive Comparison App (Live)](https://dustinheestand.github.io/godi/)** ([`docs/index.html`](docs/index.html)) — Zero-install web app (works online or locally via `file://`): step through `Step 0 → Step 6` with real side-by-side `git diff`s and blast-radius maps, compare real side-by-side unit tests and integration test outside-world fake reuse, and inspect live `scope.Recorder` singleflight traces from the unmodified `ServiceModule()`.
- **`demo/gatekeeper/` vs. `demo/conventional/`** — Both implementations share `demo/domain`, `demo/wire`, `demo/collab/*`, and pass the exact same black-box HTTP contract suite ([`demo/contracttest/`](demo/contracttest/contract.go)) at **100.0% statement coverage** (checking HTTP outputs, singleflight lookup counts, 3-lifetime batch author deduplication, post-write `PromotionAudit` cache reuse, parallel branch latency, live `freeze.json` reloads, real Ed25519 verification, and error status mapping).
- **`evolution/godi` & `evolution/conventional`** — Parallel 7-commit branches implementing the exact same incremental requirements (`Step 0` baseline → `Step 1` live freeze policy → `Step 2` `AuthorRiskScore` diamond → `Step 3` lazy ticket routing → `Step 4` git-tag webhook → `Step 5` 3-lifetime batch deployment check → `Step 6` post-write `PromotedScope` audit), verified compiling and passing `-race` at 100.0% coverage at every commit. Regenerate `docs/data.js` anytime with `cd demo && go run ./tools/gencompare`.
- **[`demo/README.md`](demo/README.md)** — inbound HTTP+JSON endpoints (`POST /v1/dry-run`, `POST /v1/releases/{ticket_id}/promote`, `POST /webhooks/git-tag`, `POST /v1/deployments/batch-check`), outbound I/O collaborators, and how to run the server & client.
- **[`demo/EVOLUTION.md`](demo/EVOLUTION.md)** — commit-by-commit walkthrough of adding plugins, splitting nodes, converting sync fields to lazy async lookups, adopting real HTTP+JSON inbound I/O, and replacing in-memory fakes with real domain outbound collaborators.
- **[`demo/TESTING.md`](demo/TESTING.md)** — `fx`-wired unit testing philosophy, opaque `scopeToken` doubles, and mock-free real collaborator testing.

```bash
cd demo
go run .              # start the Release Gatekeeper HTTP server on 127.0.0.1:8080
go run ./cmd/client   # (in another terminal) send sample HTTP+JSON requests to it
go test -v -race -cover ./...
```

## License

[MIT](LICENSE)
