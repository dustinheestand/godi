# Agent Guidelines for `godi`

**Guiding rule:** Go programs should be as simple as possible, but no simpler. Go has first-class functions and value structs—do not carry over Java object ceremony.

## 1. Depend on well-known abstractions (prefer bare functions for your own)

- **Always depend on well-known abstractions**—whether known at the language/stdlib level (`fs.FS`, `io.Reader`, `*http.Client`), at a library or shared-package level (`source.Source[S, T]`, `*artifacts.Client`, `*directory.Client`, `*ledger.Ledger`), or at the level of your specific program (`RecordPromotionFunc`, `dryRunFunc`). Avoid ad-hoc wrappers that aren't well-known at any level (bespoke `DoFunc`/`ReadFileFunc` shims around stdlib types, nominal `*Getter` mock interfaces, or single-method handler structs).
- **Your program's boundary → bare `func` / `source.Source`:** When your own module defines an operation in your application's vocabulary (e.g., `RecordPromotionFunc`, `dryRunFunc`, `source.Source[S, T]`), depend on a bare `func` rather than a single-method struct (`*FooHandler.Handle`) or single-method interface (`Runner`, `ClockSource`, `FooGetter`). Reserve structs with methods for components that genuinely own state or a cohesive multi-method behavioral API (e.g., `*artifacts.Client`, `*directory.Client`, `*ledger.Ledger`).
- **External/library clients → depend on the client directly:** Never construct an external or stdlib object (`*http.Client`, `fs.FS`, `*sql.DB`, an SDK client) and strip its methods (`httpClient.Do`, `fs.ReadFile`, `db.QueryContext`) into wrapper `func` types in the DI bag. Any consumer taking that signature is still coupled to the external client's API and shouldn't hide that fact; dissecting the client adds ceremony without creating a real abstraction and tempts tests into faking the *library* instead of the *stateful collaborator* (`httptest.NewServer`, `os.DirFS(t.TempDir())`). Instead, inject the external client directly into collaborator/adapter modules that project it into program-defined bare functions or `source.Source` nodes.
- **Configure-time structs eliminate defensive encapsulation:** Making an object that closes over dependencies/config a *runtime* concept forces defensive ceremony (unexported fields, separate `fx.In` param structs, constructors, getters) so consumers cannot mutate it. When that struct exists only at *configure time*—a bare `fx.In` `*Module` struct whose value-receiver method is returned as a `source.Source` or bare `func`—nothing outside DI ever sees it, so no defensive wrapper is needed.
- When a node has zero DI dependencies, skip the empty `struct{ fx.In }` and use `scope.Memoize` or a bare function directly.

## 2. Prefer bare struct literals over constructors and reflexive DTO clones

- Construct plain value structs directly (`wire.PromoteResponse{Decision: d, Receipt: r}`). Write a `New*` constructor only when initialization enforces invariants, acquires resources, or allocates hidden state (e.g., `ledger.Open`).
- **No secret nil/zero defaults or `optional:"true"` fallbacks:** Having a DI framework means a module must never be opinionated about its own collaborators or silently fall back to real I/O (`time.Now`, `http.DefaultClient`, `os/exec`, `os.ReadFile`, `AppendLine`), silent no-ops, or default config values. Every module asks the DI machinery (`fx`) for all of its collaborators and config explicitly; production wiring (`demo/main.go`) supplies real leaf implementations (`*http.Client`, `gitrepo.ExecGit`, `os.ReadFile`, `ledger.AppendLine`, `time.Now`, `os.DirFS`) and explicit config, while `*test` packages expose `Module(t)` wiring the real collaborator `Module()` with fake leaf seams (for HTTP clients, `*http.Client` is just a shared library and the stateful collaborator is a real loopback `httptest.NewServer`).
- Do not clone domain structs into parallel `*JSON` / `*DTO` types with field-by-field mappers unless the wire schema genuinely diverges or is untrusted. Keep untrusted, endpoint-specific *inbound* payloads separate from `domain`, but let matching outbound responses and JSON records marshal domain structs directly via `json:` tags and `encoding.TextMarshaler`.
- Do not introduce duplicate intermediate types that mirror another struct's exact fields.

## 3. Keep control flow explicit and scannable

- Keep HTTP routing tables flat and explicit in one place ([`demo/gatekeeper/http.go`](demo/gatekeeper/http.go)) so the full API surface and route order are immediately auditable. Factor repeated request/response framing into a small generic helper (`jsonRoute`) rather than duplicating closures or scattering routes into unordered `fx` value groups.
- Use `fx` MultiBinder groups (`group:"..."`) for genuinely unordered, composable plugin sets (such as policy rules), and sort aggregated outputs deterministically.

## 4. `godi` architecture invariants

- **Inbound requests are untrusted I/O:** Concrete RPC scopes wrap raw `wire.InboundRequest` snapshots directly; decoding, validation, and async boundary resolution happen lazily inside memoized `source.Source` nodes returning `(T, error)`.
- **Pure marker scope interfaces:** Polymorphic scopes (`AuthorScope`, `GateScope`) expose zero data getters so downstream modules cannot bypass injected `source.Source` dependencies.
- **One-way reads, explicit writes:** Read-only derivation lives in `source.Source` nodes; writes are owned by RPC handlers via injected write functions returning receipts.

## 5. Strictly two testing tiers: unit tests and integration tests

Use **unit tests** and **integration tests** (do not introduce "E2E" as a separate tier):

- **Unit tests:** Exercise real `fx` wiring (`buildWithFx`). Wire real collaborators *only* where the module under test directly interacts with stateful/external dependencies (via their behavioral `*test.Module(t)`); supply plain data via `fakesource` for everything else. Never define mock interfaces. Follow [`demo/TESTING.md`](demo/TESTING.md): one behavioral axis per top-level test, explicit table fields (no `setup func` closures), zero hidden domain defaults in `setUp*`, opaque `scopeToken`, and `t.Context()`.
- **Integration tests:** Live in an external test package (`package <pkg>_test`), exercise the service strictly through its external boundary (`http.Handler`), run the full unmodified `ServiceModule()` via a shared `setUpIntegration` helper, and reuse the behavioral `*test.Module(t)` fakes owned by each outside-world collaborator package. Never leak internal scopes or handler types into integration tests, and never prune internal edges with `fx.Replace`.

## 6. Repository verification invariants

- Keep **100.0% statement coverage** across every production package in `demo/` under `go test -count=1 -race -cover ./...`.
- When changing `demo/gatekeeper/`, `demo/conventional/`, or shared `demo/` packages, rebuild and verify both 5-step evolution branches (`evolution/godi` and `evolution/conventional`) and regenerate `docs/data.js` with `cd demo && go run ./tools/gencompare`.
