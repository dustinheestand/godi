package fxscope_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"go.uber.org/fx"
	"go.uber.org/fx/fxtest"

	"github.com/dustinheestand/godi/fxscope"
	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
)

type authorHandle string
type envName string

type authorScopeMarker struct{}

type authorScope interface {
	source.Scope
	isAuthorScope(authorScopeMarker)
}

type syncAuthorScope interface {
	authorScope
	Author() authorHandle
}

type envScopeMarker struct{}

type envScope interface {
	source.Scope
	isEnvScope(envScopeMarker)
}

type syncEnvScope interface {
	envScope
	Env() envName
}

type unrelatedScope interface {
	source.Scope
	Other() string
}

type simpleScope struct {
	author authorHandle
	env    envName
}

func (simpleScope) ThisIsAScope(source.ScopeMarker) {}
func (simpleScope) isAuthorScope(authorScopeMarker) {}
func (simpleScope) isEnvScope(envScopeMarker)       {}
func (s simpleScope) Author() authorHandle          { return s.author }
func (s simpleScope) Env() envName                  { return s.env }

type asyncScope struct {
	sha    string
	ticket string
}

func (asyncScope) ThisIsAScope(source.ScopeMarker) {}
func (asyncScope) isAuthorScope(authorScopeMarker) {}
func (asyncScope) isEnvScope(envScopeMarker)       {}

type unhandledScope struct{}

func (unhandledScope) ThisIsAScope(source.ScopeMarker) {}
func (unhandledScope) isAuthorScope(authorScopeMarker) {}
func (unhandledScope) isEnvScope(envScopeMarker)       {}

type unrelatedConcreteScope struct{}

func (unrelatedConcreteScope) ThisIsAScope(source.ScopeMarker) {}

type commitScopeMarker struct{}

type commitScope interface {
	source.Scope
	isCommitScope(commitScopeMarker)
}

type gitPushScope struct {
	sha string
}

func (gitPushScope) ThisIsAScope(source.ScopeMarker) {}
func (gitPushScope) isAuthorScope(authorScopeMarker) {}
func (gitPushScope) isCommitScope(commitScopeMarker) {}
func (gitPushScope) isEnvScope(envScopeMarker)       {}

type gitTagScope struct {
	sha string
}

func (gitTagScope) ThisIsAScope(source.ScopeMarker) {}
func (gitTagScope) isAuthorScope(authorScopeMarker) {}
func (gitTagScope) isCommitScope(commitScopeMarker) {}

type commitAuthorModule struct {
	fx.In
	SHA source.Source[commitScope, string]
}

func (m commitAuthorModule) produce(ctx context.Context, s commitScope) (authorHandle, error) {
	sha, err := m.SHA(ctx, s)
	if err != nil {
		return "", err
	}
	return authorHandle("commit:" + sha), nil
}

type asyncAuthorModule struct {
	fx.In
	Prefix string
}

func (m asyncAuthorModule) produce(_ context.Context, s asyncScope) (authorHandle, error) {
	return authorHandle(m.Prefix + s.sha), nil
}

type asyncEnvModule struct {
	fx.In
}

func (asyncEnvModule) produce(_ context.Context, s asyncScope) (envName, error) {
	return envName("env:" + s.ticket), nil
}

func TestDispatchAndProvideCase(t *testing.T) {
	var (
		authorSrc source.Source[authorScope, authorHandle]
		envSrc    source.Source[envScope, envName]
	)
	app := fxtest.New(t,
		fx.NopLogger,
		fx.Supply("author:"),
		// Two independent dispatch tables sharing the same internal group tag.
		fxscope.Dispatch[authorScope](syncAuthorScope.Author),
		fxscope.Dispatch[envScope](syncEnvScope.Env),
		fxscope.ProvideCase[authorScope](asyncAuthorModule.produce, scope.WithName("asyncAuthor")),
		fxscope.ProvideCase[envScope](asyncEnvModule.produce, scope.WithName("asyncEnv")),
		fx.Populate(&authorSrc, &envSrc),
	)
	app.RequireStart()
	defer app.RequireStop()

	// Sync fallback scopes work without any registered case.
	gotAuthor, err := authorSrc(t.Context(), simpleScope{author: "alice", env: "prod"})
	if err != nil || gotAuthor != "alice" {
		t.Fatalf("sync author = (%q, %v), want (alice, nil)", gotAuthor, err)
	}
	gotEnv, err := envSrc(t.Context(), simpleScope{author: "alice", env: "prod"})
	if err != nil || gotEnv != "prod" {
		t.Fatalf("sync env = (%q, %v), want (prod, nil)", gotEnv, err)
	}

	// Async cases route independently and run inside the entered concrete scope.
	s := asyncScope{sha: "abc", ticket: "T-1"}
	ctx := scope.Enter(t.Context(), s)
	gotAsyncAuthor, err := authorSrc(ctx, s)
	if err != nil || gotAsyncAuthor != "author:abc" {
		t.Fatalf("async author = (%q, %v), want (author:abc, nil)", gotAsyncAuthor, err)
	}
	gotAsyncEnv, err := envSrc(ctx, s)
	if err != nil || gotAsyncEnv != "env:T-1" {
		t.Fatalf("async env = (%q, %v), want (env:T-1, nil)", gotAsyncEnv, err)
	}

	// Unhandled scopes return ErrUnhandledScope.
	if _, err := authorSrc(t.Context(), unhandledScope{}); !errors.Is(err, scope.ErrUnhandledScope) {
		t.Fatalf("unhandled author err = %v, want ErrUnhandledScope", err)
	}
	if _, err := envSrc(t.Context(), unhandledScope{}); !errors.Is(err, scope.ErrUnhandledScope) {
		t.Fatalf("unhandled env err = %v, want ErrUnhandledScope", err)
	}
}

func TestDispatchOnly(t *testing.T) {
	var envSrc source.Source[envScope, envName]
	app := fxtest.New(t,
		fx.NopLogger,
		fxscope.DispatchOnly[envScope, envName](),
		fxscope.ProvideCase[envScope](asyncEnvModule.produce),
		fx.Populate(&envSrc),
	)
	app.RequireStart()
	defer app.RequireStop()

	s := asyncScope{ticket: "REL-7"}
	ctx := scope.Enter(t.Context(), s)
	got, err := envSrc(ctx, s)
	if err != nil || got != "env:REL-7" {
		t.Fatalf("got (%q, %v), want (env:REL-7, nil)", got, err)
	}
	if _, err := envSrc(t.Context(), simpleScope{env: "prod"}); !errors.Is(err, scope.ErrUnhandledScope) {
		t.Fatalf("unregistered scope err = %v, want ErrUnhandledScope", err)
	}
}

func TestProvideCaseSupportsFxReplace(t *testing.T) {
	var authorSrc source.Source[authorScope, authorHandle]
	app := fxtest.New(t,
		fx.NopLogger,
		fx.Supply("author:"),
		fxscope.Dispatch[authorScope](syncAuthorScope.Author),
		fxscope.ProvideCase[authorScope](asyncAuthorModule.produce),
		fx.Replace(source.Const[asyncScope](authorHandle("overridden"))),
		fx.Populate(&authorSrc),
	)
	app.RequireStart()
	defer app.RequireStop()

	got, err := authorSrc(t.Context(), asyncScope{sha: "abc"})
	if err != nil || got != "overridden" {
		t.Fatalf("got (%q, %v), want (overridden, nil)", got, err)
	}
}

func decodeRawTicket(s asyncScope) (string, error) {
	if s.ticket == "" {
		return "", errors.New("missing ticket")
	}
	return "raw:" + s.ticket, nil
}

func parseTicketEnv(raw string) (envName, error) {
	if strings.Contains(raw, "bad") {
		return "", errors.New("invalid env")
	}
	return envName("parsed:" + raw), nil
}

func shoutEnv(e envName) string {
	return strings.ToUpper(string(e))
}

func TestFromMapMapPureAndMapCase(t *testing.T) {
	var (
		envSrc   source.Source[envScope, envName]
		shoutSrc source.Source[envScope, string]
	)
	app := fxtest.New(t,
		fx.NopLogger,
		fxscope.DispatchOnly[envScope, envName](),
		fxscope.From(decodeRawTicket),
		fxscope.MapCase[envScope, asyncScope](parseTicketEnv, scope.WithName("parsedEnv")),
		fxscope.MapPure[envScope](shoutEnv),
		fx.Populate(&envSrc, &shoutSrc),
	)
	app.RequireStart()
	defer app.RequireStop()

	// Happy path + memoization + default/explicit trace names.
	s := asyncScope{ticket: "REL-1"}
	rec := scope.NewRecorder()
	ctx := scope.WithTracer(scope.Enter(t.Context(), s), rec)

	gotEnv, err := envSrc(ctx, s)
	if err != nil || gotEnv != "parsed:raw:REL-1" {
		t.Fatalf("env = (%q, %v), want (parsed:raw:REL-1, nil)", gotEnv, err)
	}
	gotShout, err := shoutSrc(ctx, s)
	if err != nil || gotShout != "PARSED:RAW:REL-1" {
		t.Fatalf("shout = (%q, %v), want (PARSED:RAW:REL-1, nil)", gotShout, err)
	}
	// Second read hits memoized cache.
	if _, err := shoutSrc(ctx, s); err != nil {
		t.Fatalf("second shout: %v", err)
	}

	nodes := make(map[string]scope.NodeStats)
	for _, st := range rec.Stats() {
		nodes[st.Node] = st
	}
	if st := nodes["fxscope_test.decodeRawTicket"]; st.Computes != 1 {
		t.Fatalf("default-named From node stats = %+v, want computes=1", st)
	}
	if st := nodes["parsedEnv"]; st.Computes != 1 || st.CacheHits != 1 {
		t.Fatalf("explicitly-named MapCase node stats = %+v, want computes=1 hits=1", st)
	}
	if st := nodes["fxscope_test.shoutEnv"]; st.Computes != 1 || st.CacheHits != 1 {
		t.Fatalf("default-named MapPure node stats = %+v, want computes=1 hits=1", st)
	}

	// Upstream error from From propagates through MapCase and MapPure cleanly.
	empty := asyncScope{}
	emptyCtx := scope.Enter(t.Context(), empty)
	if _, err := shoutSrc(emptyCtx, empty); err == nil || !strings.Contains(err.Error(), "missing ticket") {
		t.Fatalf("upstream From error = %v, want missing ticket", err)
	}

	// Error from MapCase propagates through MapPure cleanly.
	bad := asyncScope{ticket: "bad"}
	badCtx := scope.Enter(t.Context(), bad)
	if _, err := shoutSrc(badCtx, bad); err == nil || !strings.Contains(err.Error(), "invalid env") {
		t.Fatalf("MapCase error = %v, want invalid env", err)
	}
}

func TestFromCase(t *testing.T) {
	var envSrc source.Source[envScope, envName]
	app := fxtest.New(t,
		fx.NopLogger,
		fxscope.DispatchOnly[envScope, envName](),
		fxscope.FromCase[envScope](func(s simpleScope) (envName, error) {
			return s.env, nil
		}, scope.WithName("simpleEnv")),
		fx.Populate(&envSrc),
	)
	app.RequireStart()
	defer app.RequireStop()

	s := simpleScope{env: "staging"}
	ctx := scope.Enter(t.Context(), s)
	got, err := envSrc(ctx, s)
	if err != nil || got != "staging" {
		t.Fatalf("got (%q, %v), want (staging, nil)", got, err)
	}
}

func TestForwardCase(t *testing.T) {
	t.Run("forwards multiple concrete scopes to shared interface source without double memoization", func(t *testing.T) {
		var (
			authorSrc       source.Source[authorScope, authorHandle]
			commitAuthorSrc source.Source[commitScope, authorHandle]
		)
		app := fxtest.New(t,
			fx.NopLogger,
			fxscope.DispatchOnly[commitScope, string](),
			fxscope.FromCase[commitScope](func(s gitPushScope) (string, error) {
				return s.sha, nil
			}, scope.WithName("pushSHA")),
			fxscope.FromCase[commitScope](func(s gitTagScope) (string, error) {
				return s.sha, nil
			}, scope.WithName("tagSHA")),
			fx.Provide(scope.Scoped(commitAuthorModule.produce, scope.WithName("commitAuthor"))),
			fxscope.DispatchOnly[authorScope, authorHandle](),
			fxscope.ForwardCase[authorScope, gitPushScope, commitScope, authorHandle](),
			fxscope.ForwardCase[authorScope, gitTagScope, commitScope, authorHandle](),
			fx.Populate(&authorSrc, &commitAuthorSrc),
		)
		app.RequireStart()
		defer app.RequireStop()

		push := gitPushScope{sha: "aaa"}
		rec := scope.NewRecorder()
		pushCtx := scope.WithTracer(scope.Enter(t.Context(), push), rec)

		got1, err := authorSrc(pushCtx, push)
		if err != nil || got1 != "commit:aaa" {
			t.Fatalf("authorSrc(push) = (%q, %v), want (commit:aaa, nil)", got1, err)
		}
		got2, err := authorSrc(pushCtx, push)
		if err != nil || got2 != "commit:aaa" {
			t.Fatalf("second authorSrc(push) = (%q, %v), want (commit:aaa, nil)", got2, err)
		}
		gotDirect, err := commitAuthorSrc(pushCtx, push)
		if err != nil || gotDirect != "commit:aaa" {
			t.Fatalf("commitAuthorSrc(push) = (%q, %v), want (commit:aaa, nil)", gotDirect, err)
		}

		nodes := make(map[string]scope.NodeStats)
		for _, st := range rec.Stats() {
			nodes[st.Node] = st
		}
		if st := nodes["commitAuthor"]; st.Computes != 1 || st.CacheHits != 2 {
			t.Fatalf("commitAuthor stats = %+v, want computes=1 cacheHits=2", st)
		}

		tag := gitTagScope{sha: "bbb"}
		tagCtx := scope.Enter(t.Context(), tag)
		gotTag, err := authorSrc(tagCtx, tag)
		if err != nil || gotTag != "commit:bbb" {
			t.Fatalf("authorSrc(tag) = (%q, %v), want (commit:bbb, nil)", gotTag, err)
		}
	})

	t.Run("supports fx.Replace on shared interface source", func(t *testing.T) {
		var authorSrc source.Source[authorScope, authorHandle]
		app := fxtest.New(t,
			fx.NopLogger,
			fxscope.DispatchOnly[commitScope, string](),
			fxscope.FromCase[commitScope](func(s gitPushScope) (string, error) {
				return s.sha, nil
			}),
			fx.Provide(scope.Scoped(commitAuthorModule.produce)),
			fxscope.DispatchOnly[authorScope, authorHandle](),
			fxscope.ForwardCase[authorScope, gitPushScope, commitScope, authorHandle](),
			fx.Replace(source.Const[commitScope](authorHandle("replaced"))),
			fx.Populate(&authorSrc),
		)
		app.RequireStart()
		defer app.RequireStop()

		got, err := authorSrc(t.Context(), gitPushScope{sha: "aaa"})
		if err != nil || got != "replaced" {
			t.Fatalf("got (%q, %v), want (replaced, nil)", got, err)
		}
	})

	t.Run("registers concrete scope for startup exhaustiveness", func(t *testing.T) {
		var envSrc source.Source[envScope, envName]
		app := fx.New(
			fx.NopLogger,
			fx.Supply(source.Const[commitScope](authorHandle("alice"))),
			fxscope.DispatchOnly[authorScope, authorHandle](),
			fxscope.ForwardCase[authorScope, gitPushScope, commitScope, authorHandle](),
			fxscope.DispatchOnly[envScope, envName](),
			fx.Populate(&envSrc),
		)
		err := app.Err()
		if !errors.Is(err, fxscope.ErrMissingDispatchCase) {
			t.Fatalf("got err %v, want ErrMissingDispatchCase", err)
		}
		for _, want := range []string{"fxscope_test.gitPushScope", "fxscope_test.envScope"} {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("err %q missing substring %q", err.Error(), want)
			}
		}
	})

	t.Run("nil injected source fails startup", func(t *testing.T) {
		var (
			nilSrc    source.Source[commitScope, authorHandle]
			authorSrc source.Source[authorScope, authorHandle]
		)
		app := fx.New(
			fx.NopLogger,
			fx.Supply(nilSrc),
			fxscope.DispatchOnly[authorScope, authorHandle](),
			fxscope.ForwardCase[authorScope, gitPushScope, commitScope, authorHandle](),
			fx.Populate(&authorSrc),
		)
		if err := app.Err(); err == nil || !strings.Contains(err.Error(), "fxscope.ForwardCase: nil source") {
			t.Fatalf("got err %v, want nil source error", err)
		}
	})

	t.Run("duplicate case with ForwardCase fails startup", func(t *testing.T) {
		var authorSrc source.Source[authorScope, authorHandle]
		app := fx.New(
			fx.NopLogger,
			fx.Supply(source.Const[commitScope](authorHandle("alice"))),
			fxscope.DispatchOnly[authorScope, authorHandle](),
			fxscope.ForwardCase[authorScope, gitPushScope, commitScope, authorHandle](),
			fxscope.FromCase[authorScope](func(gitPushScope) (authorHandle, error) {
				return "dup", nil
			}),
			fx.Populate(&authorSrc),
		)
		if err := app.Err(); err == nil || !strings.Contains(err.Error(), "duplicate Case") {
			t.Fatalf("got err %v, want duplicate Case", err)
		}
	})
}

func TestValidationReturnsFxError(t *testing.T) {
	cases := []struct {
		name    string
		opt     fx.Option
		wantSub string
	}{
		{
			name:    "Dispatch nil syncFn",
			opt:     fxscope.Dispatch[authorScope, syncAuthorScope, authorHandle](nil),
			wantSub: "nil syncFn",
		},
		{
			name:    "Dispatch non-interface Iface",
			opt:     fxscope.Dispatch[simpleScope](syncAuthorScope.Author),
			wantSub: "must be an interface scope type",
		},
		{
			name:    "Dispatch non-interface Sync",
			opt:     fxscope.Dispatch[authorScope](func(s simpleScope) authorHandle { return s.author }),
			wantSub: "must be an interface scope type",
		},
		{
			name:    "Dispatch Sync does not implement Iface",
			opt:     fxscope.Dispatch[authorScope](unrelatedScope.Other),
			wantSub: "does not implement",
		},
		{
			name:    "DispatchOnly non-interface Iface",
			opt:     fxscope.DispatchOnly[simpleScope, string](),
			wantSub: "must be an interface scope type",
		},
		{
			name:    "ProvideCase nil fn",
			opt:     fxscope.ProvideCase[authorScope, asyncAuthorModule, asyncScope, authorHandle](nil),
			wantSub: "nil fn",
		},
		{
			name:    "ProvideCase non-interface Iface",
			opt:     fxscope.ProvideCase[simpleScope](asyncAuthorModule.produce),
			wantSub: "must be an interface scope type",
		},
		{
			name: "ProvideCase interface Concrete",
			opt: fxscope.ProvideCase[authorScope](func(_ struct{}, _ context.Context, _ syncAuthorScope) (authorHandle, error) {
				return "", nil
			}),
			wantSub: "must be a concrete scope type",
		},
		{
			name: "ProvideCase Concrete does not implement Iface",
			opt: func() fx.Option {
				type nonAuthor struct{ source.Scope }
				return fxscope.ProvideCase[authorScope](func(_ struct{}, _ context.Context, _ nonAuthor) (authorHandle, error) {
					return "", nil
				})
			}(),
			wantSub: "does not implement",
		},
		{
			name:    "From nil fn",
			opt:     fxscope.From[asyncScope, string](nil),
			wantSub: "nil fn",
		},
		{
			name:    "Map nil fn",
			opt:     fxscope.Map[asyncScope, string, envName](nil),
			wantSub: "nil fn",
		},
		{
			name:    "MapPure nil fn",
			opt:     fxscope.MapPure[envScope, envName, string](nil),
			wantSub: "nil fn",
		},
		{
			name:    "MapCase nil fn",
			opt:     fxscope.MapCase[envScope, asyncScope, string, envName](nil),
			wantSub: "nil fn",
		},
		{
			name:    "MapCase non-interface Iface",
			opt:     fxscope.MapCase[simpleScope, asyncScope](parseTicketEnv),
			wantSub: "must be an interface scope type",
		},
		{
			name:    "MapCase interface Concrete",
			opt:     fxscope.MapCase[envScope, syncEnvScope](parseTicketEnv),
			wantSub: "must be a concrete scope type",
		},
		{
			name: "MapCase Concrete does not implement Iface",
			opt: func() fx.Option {
				type nonEnv struct{ source.Scope }
				return fxscope.MapCase[envScope, nonEnv](parseTicketEnv)
			}(),
			wantSub: "does not implement",
		},
		{
			name:    "FromCase nil fn",
			opt:     fxscope.FromCase[envScope, asyncScope, envName](nil),
			wantSub: "nil fn",
		},
		{
			name:    "FromCase non-interface Iface",
			opt:     fxscope.FromCase[simpleScope](func(s asyncScope) (envName, error) { return envName(s.ticket), nil }),
			wantSub: "must be an interface scope type",
		},
		{
			name:    "FromCase interface Concrete",
			opt:     fxscope.FromCase[envScope](func(s syncEnvScope) (envName, error) { return s.Env(), nil }),
			wantSub: "must be a concrete scope type",
		},
		{
			name: "FromCase Concrete does not implement Iface",
			opt: func() fx.Option {
				type nonEnv struct{ source.Scope }
				return fxscope.FromCase[envScope](func(nonEnv) (envName, error) { return "", nil })
			}(),
			wantSub: "does not implement",
		},
		{
			name:    "RegisterScope interface type",
			opt:     fxscope.RegisterScope[authorScope](),
			wantSub: "must be a concrete scope type",
		},
		{
			name:    "ForwardCase non-interface TargetIface",
			opt:     fxscope.ForwardCase[gitPushScope, gitPushScope, commitScope, authorHandle](),
			wantSub: "must be an interface scope type",
		},
		{
			name:    "ForwardCase interface Concrete",
			opt:     fxscope.ForwardCase[authorScope, syncAuthorScope, commitScope, authorHandle](),
			wantSub: "must be a concrete scope type",
		},
		{
			name:    "ForwardCase Concrete does not implement TargetIface",
			opt:     fxscope.ForwardCase[envScope, gitTagScope, commitScope, authorHandle](),
			wantSub: "does not implement",
		},
		{
			name:    "ForwardCase non-interface SourceIface",
			opt:     fxscope.ForwardCase[authorScope, gitPushScope, gitPushScope, authorHandle](),
			wantSub: "must be an interface scope type",
		},
		{
			name:    "ForwardCase identical TargetIface and SourceIface",
			opt:     fxscope.ForwardCase[authorScope, gitPushScope, authorScope, authorHandle](),
			wantSub: "must differ from target interface",
		},
		{
			name:    "ForwardCase Concrete does not implement SourceIface",
			opt:     fxscope.ForwardCase[authorScope, asyncScope, commitScope, authorHandle](),
			wantSub: "does not implement",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app := fx.New(fx.NopLogger, tc.opt)
			err := app.Err()
			if err == nil {
				t.Fatalf("expected fx error containing %q, got nil", tc.wantSub)
			}
			if !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("got err %q, want substring %q", err.Error(), tc.wantSub)
			}
		})
	}
}

func TestDispatchOnly_startupExhaustiveness(t *testing.T) {
	t.Run("missing case for explicitly registered scope fails startup", func(t *testing.T) {
		var envSrc source.Source[envScope, envName]
		app := fx.New(
			fx.NopLogger,
			fxscope.DispatchOnly[envScope, envName](),
			fxscope.RegisterScope[unhandledScope](),
			fxscope.RegisterScope[unhandledScope](), // duplicate registration deduplicated
			fxscope.RegisterScope[unrelatedConcreteScope](),
			fx.Populate(&envSrc),
		)
		err := app.Err()
		if !errors.Is(err, fxscope.ErrMissingDispatchCase) {
			t.Fatalf("got err %v, want ErrMissingDispatchCase", err)
		}
		for _, want := range []string{"fxscope.DispatchOnly", "fxscope_test.unhandledScope", "fxscope_test.envScope"} {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("err %q missing substring %q", err.Error(), want)
			}
		}
	})

	t.Run("missing case for scope auto-registered via ProvideCase on another interface fails startup", func(t *testing.T) {
		var envSrc source.Source[envScope, envName]
		app := fx.New(
			fx.NopLogger,
			fx.Supply("author:"),
			fxscope.DispatchOnly[envScope, envName](),
			fxscope.ProvideCase[authorScope](asyncAuthorModule.produce),
			fx.Populate(&envSrc),
		)
		err := app.Err()
		if !errors.Is(err, fxscope.ErrMissingDispatchCase) {
			t.Fatalf("got err %v, want ErrMissingDispatchCase", err)
		}
		if !strings.Contains(err.Error(), "fxscope_test.asyncScope") {
			t.Fatalf("err %q missing asyncScope", err.Error())
		}
	})

	t.Run("missing case for scope auto-registered via From fails startup", func(t *testing.T) {
		var envSrc source.Source[envScope, envName]
		app := fx.New(
			fx.NopLogger,
			fxscope.DispatchOnly[envScope, envName](),
			fxscope.From(decodeRawTicket),
			fx.Populate(&envSrc),
		)
		err := app.Err()
		if !errors.Is(err, fxscope.ErrMissingDispatchCase) {
			t.Fatalf("got err %v, want ErrMissingDispatchCase", err)
		}
	})

	t.Run("multiple missing scopes are sorted and deduplicated", func(t *testing.T) {
		var envSrc source.Source[envScope, envName]
		app := fx.New(
			fx.NopLogger,
			fxscope.DispatchOnly[envScope, envName](),
			fxscope.RegisterScope[unhandledScope](),
			fxscope.RegisterScope[simpleScope](),
			fxscope.RegisterScope[unhandledScope](),
			fx.Populate(&envSrc),
		)
		err := app.Err()
		if !errors.Is(err, fxscope.ErrMissingDispatchCase) {
			t.Fatalf("got err %v, want ErrMissingDispatchCase", err)
		}
		wantOrder := "fxscope_test.simpleScope, fxscope_test.unhandledScope"
		if !strings.Contains(err.Error(), wantOrder) {
			t.Fatalf("err %q missing sorted list %q", err.Error(), wantOrder)
		}
	})

	t.Run("fully covered scopes pass startup including unrelated scopes", func(t *testing.T) {
		var envSrc source.Source[envScope, envName]
		app := fxtest.New(t,
			fx.NopLogger,
			fxscope.DispatchOnly[envScope, envName](),
			fxscope.RegisterScope[asyncScope](),
			fxscope.RegisterScope[unrelatedConcreteScope](),
			fxscope.ProvideCase[envScope](asyncEnvModule.produce),
			fx.Populate(&envSrc),
		)
		app.RequireStart()
		defer app.RequireStop()
	})
}

func TestDispatch_startupExhaustiveness(t *testing.T) {
	t.Run("sync fallback satisfies registered concrete scope without explicit case", func(t *testing.T) {
		var authorSrc source.Source[authorScope, authorHandle]
		app := fxtest.New(t,
			fx.NopLogger,
			fx.Supply("author:"),
			fxscope.Dispatch[authorScope](syncAuthorScope.Author),
			fxscope.RegisterScope[simpleScope](),
			fxscope.RegisterScope[asyncScope](),
			fxscope.RegisterScope[unrelatedConcreteScope](),
			fxscope.ProvideCase[authorScope](asyncAuthorModule.produce),
			fx.Populate(&authorSrc),
		)
		app.RequireStart()
		defer app.RequireStop()
	})

	t.Run("non-sync registered scope without case fails startup", func(t *testing.T) {
		var authorSrc source.Source[authorScope, authorHandle]
		app := fx.New(
			fx.NopLogger,
			fxscope.Dispatch[authorScope](syncAuthorScope.Author),
			fxscope.RegisterScope[simpleScope](),
			fxscope.RegisterScope[unhandledScope](),
			fx.Populate(&authorSrc),
		)
		err := app.Err()
		if !errors.Is(err, fxscope.ErrMissingDispatchCase) {
			t.Fatalf("got err %v, want ErrMissingDispatchCase", err)
		}
		for _, want := range []string{"fxscope.Dispatch", "fxscope_test.unhandledScope", "fxscope_test.syncAuthorScope"} {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("err %q missing substring %q", err.Error(), want)
			}
		}
	})
}

func TestDispatchAndDispatchOnly_duplicateCaseFailsStartup(t *testing.T) {
	t.Run("Dispatch", func(t *testing.T) {
		var envSrc source.Source[envScope, envName]
		dupCase := fx.Provide(fx.Annotate(
			func() (scope.Case[envScope, envName], error) {
				return scope.For[envScope](source.Const[asyncScope](envName("dup")))
			},
			fx.ResultTags(`group:"godi_scope_cases"`),
		))
		app := fx.New(
			fx.NopLogger,
			fxscope.Dispatch[envScope](syncEnvScope.Env),
			fxscope.ProvideCase[envScope](asyncEnvModule.produce),
			dupCase,
			fx.Populate(&envSrc),
		)
		if err := app.Err(); err == nil || !strings.Contains(err.Error(), "duplicate Case") {
			t.Fatalf("got err %v, want duplicate Case", err)
		}
	})

	t.Run("DispatchOnly", func(t *testing.T) {
		var envSrc source.Source[envScope, envName]
		dupCase := fx.Provide(fx.Annotate(
			func() (scope.Case[envScope, envName], error) {
				return scope.For[envScope](source.Const[asyncScope](envName("dup")))
			},
			fx.ResultTags(`group:"godi_scope_cases"`),
		))
		app := fx.New(
			fx.NopLogger,
			fxscope.DispatchOnly[envScope, envName](),
			fxscope.ProvideCase[envScope](asyncEnvModule.produce),
			dupCase,
			fx.Populate(&envSrc),
		)
		if err := app.Err(); err == nil || !strings.Contains(err.Error(), "duplicate Case") {
			t.Fatalf("got err %v, want duplicate Case", err)
		}
	})
}
