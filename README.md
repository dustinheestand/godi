# godi

Zero-dependency Go primitives for building programs as **scoped, one-way data graphs** (designed to pair naturally with [Uber `fx`](https://github.com/uber-go/fx) or manual wiring).

Instead of injecting stateless `*Getter` collaborator interfaces and passing request data back down through explicit call stacks, `godi` models derived data as typed functions (`source.Source[S, T]`) over explicit scope tokens (`source.Scope`), with singleflight memoization stored per scope on `context.Context`.

## Packages

- **`source`** — Core types (`Scope`, `Source[S, T]`, `Ambient[T]`, `Const`, `ConstErr`) and parallel execution helpers (`Group`, `NewGroup`, `Go`, `GoFunc`, `FanOut`).
- **`scope`** — Scoped singleflight memoization on `context.Context` (`Enter[S]`, `Scoped`, `Memoize`), configurable error-caching policies (default: cache every error except `context.Canceled` and `context.DeadlineExceeded`), and optional DAG execution tracing (`Tracer`, `Recorder`).
- **`fakesource`** — Late-bound test helpers (`Producing`, `Ambient`) designed for `testController`-style unit tests; verifies that scope tokens are treated as opaque, unmutated values.

All three packages use only the Go standard library.

## Quick Example

### 1. Define a scope and a configure-time `*Module` struct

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

### 2. Wire into `fx` with singleflight memoization

```go
fx.Provide(scope.Scoped(authorTrustModule.produce))
```

At the RPC entry point, enter the scope on `ctx`:

```go
ctx = scope.Enter[RequestScope](ctx)
trust, err := h.trust(ctx, RequestScope{Req: req})
```

### 3. Evaluate dependencies concurrently (including across parent/child scopes)

```go
g := source.NewGroup(ctx)
art   := source.Go(g, s, m.Artifact)
env   := source.Go(g, s.Parent, m.Env)
now   := source.GoFunc(g, m.Now)
if err := g.Wait(); err != nil {
    return PolicyVerdict{}, err
}
```

### 4. Unit test with `fakesource.Producing` + `testController`

```go
type testController struct {
    author    AuthorHandle
    authorErr error
    registry  *registrytest.Controller
}

func setUp(t *testing.T, req RequestScope) (authorTrustModule, *testController) {
    reg, regCtrl := registrytest.New(t)
    ctrl := &testController{registry: regCtrl}
    sut := authorTrustModule{
        Author:   fakesource.Producing(t, req, &ctrl.author, &ctrl.authorErr),
        Registry: reg,
    }
    return sut, ctrl
}
```

Each test sets only the fields it cares about (`ctrl.author = "alice"`) after `setUp`, with zero mocks and automatic verification that `req` was not mutated.

## License

MIT
