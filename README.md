# godi

[![Go Reference](https://pkg.go.dev/badge/github.com/dustinheestand/godi.svg)](https://pkg.go.dev/github.com/dustinheestand/godi)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

Zero-dependency Go primitives for building programs as **scoped, one-way data graphs**, designed to pair naturally with [Uber `fx`](https://github.com/uber-go/fx) (or manual wiring).

```bash
go get github.com/dustinheestand/godi
```

Requires Go 1.25+. Uses only the Go standard library.

---

## Why `godi`?

In most services, very little is genuinely stateful—the bulk of the code derives data from requests and read-only lookups. Yet traditional DI containers (Guice, Wire, Fx) wire *behavior* rather than *data*.

Consider two RPCs that both need a derived value `Corge`, where one input comes from `reqA.Foo.Baz` in RPC A and from `reqB.Bar.Quux.Grault` in RPC B. Without scoped data bindings, you are forced to create a stateless `CorgeGetter` interface whose method accepts that input as an argument. Now data flows **both ways**:

- **Up** through the DI graph (*"get a `CorgeGetter` from the container"*), and
- **Down** through the call stack (*"pass `req.Foo.Baz` into `corgeGetter.GetCorge(...)`"*).

Before long you are defining nominal `*Getter` interfaces everywhere and mocking their behavior in tests—even though your code only ever wanted a `Corge`, and your tests only want to say *"assuming I have this `Corge`, what are my outputs?"*

`godi` keeps data flowing **one way** along a typed DAG:

- **Derived data** is modeled as `source.Source[S, T]` (`func(context.Context, S) (T, error)`) over an explicit scope token `S`.
- **Memoization** uses singleflight semantics stored per scope type on `context.Context` (`scope.Enter[S]`, `scope.Scoped`).
- **Stateful collaborators** remain real objects with deliberate behavioral APIs—never mocked, and configured for tests via a dedicated `(*Thing, *Controller)` test package.

---

## Packages

| Package | Responsibility |
|---|---|
| [`source`](https://pkg.go.dev/github.com/dustinheestand/godi/source) | Core types (`Scope`, `Source[S, T]`, `Ambient[T]`, `Const`, `ConstErr`) and concurrent execution helpers (`Group`, `NewGroup`, `Go`, `GoFunc`, `FanOut`). |
| [`scope`](https://pkg.go.dev/github.com/dustinheestand/godi/scope) | Scoped singleflight memoization (`Enter[S]`, `Scoped`, `Memoize`), configurable `ErrorCachePolicy`, and optional DAG tracing (`Tracer`, `Recorder`). |
| [`fakesource`](https://pkg.go.dev/github.com/dustinheestand/godi/fakesource) | Late-bound unit-test helpers (`Producing`, `Ambient`) with opaque scope-token mutation detection. |

---

## Quick Start

### 1. Define a scope and a configure-time `*Module` struct

By convention, configure-time structs end in `Module` (to distinguish them from runtime data types) and expose an unexported value-receiver `produce` method:

```go
type RequestScope struct {
	Req MyRequest
}

func (RequestScope) ThisIsAScope() {}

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
	// Boundary binding: extract AuthorHandle from RequestScope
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
ctx = scope.Enter[RequestScope](ctx)
trust, err := h.trust(ctx, RequestScope{Req: req})
```

---

## Patterns

### Sharing derived data across multiple RPCs

When two RPCs compute the same derived data from different request fields (`reqA.Foo.Baz` vs. `reqB.Bar.Quux.Grault`), two wiring styles work well with `fx`:

1. **Shared scope interface + `fx.Private` per RPC** *(zero generics on domain modules)*:
   Define a shared interface scope (e.g. `type GateScope interface { source.Scope; ... }`), wrap each RPC inside its own `fx.Module("rpcA", ...)` with `fx.Private` bindings for `GateScope` sources, and export only the RPC handler. Domain modules and plugins stay non-generic and pass around as plain `fx.Option` values.
2. **Generic `S source.Scope` modules** *(100% static scope types)*:
   Parameterize shared modules over `[S source.Scope]` and instantiate a reusable `GraphModule[ScopeA]()` and `GraphModule[ScopeB]()`. Because `source.Source[ScopeA, T]` and `source.Source[ScopeB, T]` are distinct Go types, they never collide in `fx` and support flat top-level `fx.Replace` overrides in tests.

### Nested scopes & concurrent evaluation

A child scope is just a struct holding its parent scope as a field—no adapter or lifting abstraction needed:

```go
type ArtifactScope struct {
	Parent     RequestScope
	ArtifactID ArtifactID
}

func (ArtifactScope) ThisIsAScope() {}
```

Child modules declare per-artifact and per-request dependencies directly and evaluate them concurrently with `source.Group` (which handles any arity, mixed scopes, and `source.Ambient[T]`):

```go
type freshnessPluginModule struct {
	fx.In

	Artifact source.Source[ArtifactScope, ArtifactRecord]
	Env      source.Source[RequestScope, Environment]
	Now      source.Ambient[time.Time]
	Config   FreshnessConfig
}

func (m freshnessPluginModule) produce(ctx context.Context, s ArtifactScope) (PolicyVerdict, error) {
	g := source.NewGroup(ctx)
	art := source.Go(g, s, m.Artifact)
	env := source.Go(g, s.Parent, m.Env)
	now := source.GoFunc(g, m.Now)
	if err := g.Wait(); err != nil {
		return PolicyVerdict{}, err
	}
	// *art, *env, *now are safe to read after g.Wait() returns nil.
	...
}
```

Because `scope.Enter[ArtifactScope](ctx)` keys its cache by scope type `ArtifactScope`, each item in a batch gets an isolated cache while `m.Env(ctx, s.Parent)` still hits `RequestScope`'s single shared cache across all items.

### Plugin architectures (MultiBinder / `fx.Group`)

Plugins register `source.Source` nodes into an `fx.Group`:

```go
fx.Provide(
	fx.Annotate(
		scope.Scoped(signaturePluginModule.produce),
		fx.ResultTags(`group:"artifact_policies"`),
	),
)
```

The orchestrator consumes `[]source.Source[ArtifactScope, PolicyVerdict]` via `group:"artifact_policies"` and evaluates them concurrently with `source.FanOut(ctx, s, m.Policies)`. It never needs to know what data any plugin requires, and diamond dependencies across plugins automatically coalesce onto a single in-flight call.

### Writes and receipts

Read-only derivation lives in the `source.Source` graph. Writes are owned explicitly by the RPC handler via injected write functions returning a receipt (`func(ctx, ...) (Receipt, error)`). Post-write state flows directly from the `Receipt` rather than re-querying memoized read sources.

### Memoization semantics, error caching & tracing

- **Singleflight & cancellation:** Concurrent callers coalesce onto a single execution. If one caller's local context times out, that caller stops waiting immediately without aborting the shared computation for other waiters; if *all* waiters cancel (or the root `ctx` passed to `scope.Enter` cancels), the computation is cancelled and evicted.
- **Error caching:** By default (`scope.DefaultErrorCachePolicy`), domain errors are cached for the scope while `context.Canceled` and `context.DeadlineExceeded` are evicted for retry. Customize per node with `scope.WithErrorCachePolicy(...)`, `scope.CacheNoErrors()`, `scope.CacheAllErrors()`, or `scope.WithoutMemoization()`.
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
- **Opaque scope enforcement:** `fakesource.Producing` snapshots `req` at setup time and fails the test if the module under test mutates or swaps the scope token.
- **Stateful collaborators:** Collaborator packages provide `New(t) (*Thing, *Controller)` returning a *real* test-configured instance alongside a behavioral controller (`SeedAuthor`, `FailAuthorLookups`, etc.) embedded in the local `testController`—so tests express how a collaborator should behave without ever knowing about its internals or its dependencies' dependencies.

## License

[MIT](LICENSE)
