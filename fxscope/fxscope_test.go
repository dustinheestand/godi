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

type envScopeMarker struct{}

type envScope interface {
	source.Scope
	isEnvScope(envScopeMarker)
}

type simpleScope struct {
	author authorHandle
	env    envName
}

func (simpleScope) ThisIsAScope(source.ScopeMarker) {}
func (simpleScope) isAuthorScope(authorScopeMarker) {}
func (simpleScope) isEnvScope(envScopeMarker)       {}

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

func TestDispatchAndCaseWithProvide(t *testing.T) {
	var (
		authorSrc source.Source[authorScope, authorHandle]
		envSrc    source.Source[envScope, envName]
	)
	app := fxtest.New(t,
		fx.NopLogger,
		fx.Supply("author:"),
		// Two independent dispatch tables sharing the same internal group tag.
		fxscope.Dispatch[authorScope, authorHandle](),
		fxscope.Dispatch[envScope, envName](),
		fxscope.Case[authorScope](fxscope.Provide(asyncAuthorModule.produce, scope.WithName("asyncAuthor"))),
		fxscope.Case[envScope](fxscope.Provide(asyncEnvModule.produce, scope.WithName("asyncEnv"))),
		fx.Populate(&authorSrc, &envSrc),
	)
	app.RequireStart()
	defer app.RequireStop()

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

func TestCaseSupportsFxReplace(t *testing.T) {
	var authorSrc source.Source[authorScope, authorHandle]
	app := fxtest.New(t,
		fx.NopLogger,
		fx.Supply("author:"),
		fxscope.Dispatch[authorScope, authorHandle](),
		fxscope.Case[authorScope](fxscope.Provide(asyncAuthorModule.produce)),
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

func TestFromMapMapPureAndCase(t *testing.T) {
	var (
		envSrc   source.Source[envScope, envName]
		shoutSrc source.Source[envScope, string]
	)
	app := fxtest.New(t,
		fx.NopLogger,
		fxscope.Dispatch[envScope, envName](),
		fxscope.From(decodeRawTicket),
		fxscope.Case[envScope](fxscope.Map[asyncScope](parseTicketEnv, scope.WithName("parsedEnv"))),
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
		t.Fatalf("explicitly-named Case(Map) node stats = %+v, want computes=1 hits=1", st)
	}
	if st := nodes["fxscope_test.shoutEnv"]; st.Computes != 1 || st.CacheHits != 1 {
		t.Fatalf("default-named MapPure node stats = %+v, want computes=1 hits=1", st)
	}

	// Upstream error from From propagates through Map and MapPure cleanly.
	empty := asyncScope{}
	emptyCtx := scope.Enter(t.Context(), empty)
	if _, err := shoutSrc(emptyCtx, empty); err == nil || !strings.Contains(err.Error(), "missing ticket") {
		t.Fatalf("upstream From error = %v, want missing ticket", err)
	}

	// Error from Map propagates through MapPure cleanly.
	bad := asyncScope{ticket: "bad"}
	badCtx := scope.Enter(t.Context(), bad)
	if _, err := shoutSrc(badCtx, bad); err == nil || !strings.Contains(err.Error(), "invalid env") {
		t.Fatalf("Map error = %v, want invalid env", err)
	}
}

func TestCaseWithFromAndMapPure(t *testing.T) {
	var (
		envSrc    source.Source[envScope, envName]
		authorSrc source.Source[authorScope, authorHandle]
	)
	app := fxtest.New(t,
		fx.NopLogger,
		fxscope.Dispatch[envScope, envName](),
		fxscope.Dispatch[authorScope, authorHandle](),
		fxscope.Case[envScope](fxscope.From(func(s simpleScope) (envName, error) {
			return s.env, nil
		}, scope.WithName("simpleEnv"))),
		fxscope.From(func(s simpleScope) (string, error) {
			return string(s.author), nil
		}),
		fxscope.Case[authorScope](fxscope.MapPure[simpleScope](func(raw string) authorHandle {
			return authorHandle("pure:" + raw)
		}, scope.WithName("simpleAuthor"))),
		fx.Populate(&envSrc, &authorSrc),
	)
	app.RequireStart()
	defer app.RequireStop()

	s := simpleScope{author: "alice", env: "staging"}
	ctx := scope.Enter(t.Context(), s)
	gotEnv, err := envSrc(ctx, s)
	if err != nil || gotEnv != "staging" {
		t.Fatalf("env = (%q, %v), want (staging, nil)", gotEnv, err)
	}
	gotAuthor, err := authorSrc(ctx, s)
	if err != nil || gotAuthor != "pure:alice" {
		t.Fatalf("author = (%q, %v), want (pure:alice, nil)", gotAuthor, err)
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
			fxscope.Dispatch[commitScope, string](),
			fxscope.Case[commitScope](fxscope.From(func(s gitPushScope) (string, error) {
				return s.sha, nil
			}, scope.WithName("pushSHA"))),
			fxscope.Case[commitScope](fxscope.From(func(s gitTagScope) (string, error) {
				return s.sha, nil
			}, scope.WithName("tagSHA"))),
			fxscope.Provide(commitAuthorModule.produce, scope.WithName("commitAuthor")),
			fxscope.Dispatch[authorScope, authorHandle](),
			fxscope.ForwardCase[authorScope, authorHandle](func(s gitPushScope) commitScope { return s }),
			fxscope.ForwardCase[authorScope, authorHandle](func(s gitTagScope) commitScope { return s }),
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

	t.Run("forwards to an existing concrete-scope source", func(t *testing.T) {
		var authorSrc source.Source[authorScope, authorHandle]
		app := fxtest.New(t,
			fx.NopLogger,
			fxscope.From(func(s gitPushScope) (authorHandle, error) {
				return authorHandle("push:" + s.sha), nil
			}, scope.WithName("pushAuthor")),
			fxscope.Dispatch[authorScope, authorHandle](),
			fxscope.ForwardCase[authorScope, authorHandle](func(s gitPushScope) gitPushScope { return s }),
			fx.Populate(&authorSrc),
		)
		app.RequireStart()
		defer app.RequireStop()

		push := gitPushScope{sha: "ccc"}
		got, err := authorSrc(scope.Enter(t.Context(), push), push)
		if err != nil || got != "push:ccc" {
			t.Fatalf("got (%q, %v), want (push:ccc, nil)", got, err)
		}
	})

	t.Run("supports fx.Replace on shared interface source", func(t *testing.T) {
		var authorSrc source.Source[authorScope, authorHandle]
		app := fxtest.New(t,
			fx.NopLogger,
			fxscope.Dispatch[commitScope, string](),
			fxscope.Case[commitScope](fxscope.From(func(s gitPushScope) (string, error) {
				return s.sha, nil
			})),
			fxscope.Provide(commitAuthorModule.produce),
			fxscope.Dispatch[authorScope, authorHandle](),
			fxscope.ForwardCase[authorScope, authorHandle](func(s gitPushScope) commitScope { return s }),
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
			fxscope.Dispatch[authorScope, authorHandle](),
			fxscope.ForwardCase[authorScope, authorHandle](func(s gitPushScope) commitScope { return s }),
			fxscope.Dispatch[envScope, envName](),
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
			fxscope.Dispatch[authorScope, authorHandle](),
			fxscope.ForwardCase[authorScope, authorHandle](func(s gitPushScope) commitScope { return s }),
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
			fxscope.Dispatch[authorScope, authorHandle](),
			fxscope.ForwardCase[authorScope, authorHandle](func(s gitPushScope) commitScope { return s }),
			fxscope.Case[authorScope](fxscope.From(func(gitPushScope) (authorHandle, error) {
				return "dup", nil
			})),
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
			name:    "Dispatch non-interface Iface",
			opt:     fxscope.Dispatch[simpleScope, string](),
			wantSub: "must be an interface scope type",
		},
		{
			name:    "Provide nil fn",
			opt:     fxscope.Provide[asyncAuthorModule, asyncScope, authorHandle](nil),
			wantSub: "nil fn",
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
			name:    "Case zero Binding",
			opt:     fxscope.Case[authorScope](fxscope.Binding[asyncScope, authorHandle]{}),
			wantSub: "zero Binding",
		},
		{
			name:    "Case propagates inner Binding fx.Error",
			opt:     fxscope.Case[authorScope](fxscope.From[asyncScope, authorHandle](nil)),
			wantSub: "fxscope.From: nil fn",
		},
		{
			name:    "Case non-interface Iface",
			opt:     fxscope.Case[simpleScope](fxscope.Provide(asyncAuthorModule.produce)),
			wantSub: "must be an interface scope type",
		},
		{
			name:    "Case interface Concrete",
			opt:     fxscope.Case[envScope](fxscope.MapPure[envScope](shoutEnv)),
			wantSub: "must be a concrete scope type",
		},
		{
			name: "Case Concrete does not implement Iface",
			opt: func() fx.Option {
				type nonAuthor struct{ source.Scope }
				return fxscope.Case[authorScope](fxscope.From(func(nonAuthor) (authorHandle, error) {
					return "", nil
				}))
			}(),
			wantSub: "does not implement",
		},
		{
			name:    "RegisterScope interface type",
			opt:     fxscope.RegisterScope[authorScope](),
			wantSub: "must be a concrete scope type",
		},
		{
			name:    "ForwardCase nil asSource",
			opt:     fxscope.ForwardCase[authorScope, authorHandle, gitPushScope, commitScope](nil),
			wantSub: "nil asSource",
		},
		{
			name:    "ForwardCase non-interface TargetIface",
			opt:     fxscope.ForwardCase[gitPushScope, authorHandle](func(s gitPushScope) commitScope { return s }),
			wantSub: "must be an interface scope type",
		},
		{
			name:    "ForwardCase interface Concrete",
			opt:     fxscope.ForwardCase[authorScope, authorHandle](func(s authorScope) commitScope { return nil }),
			wantSub: "must be a concrete scope type",
		},
		{
			name:    "ForwardCase Concrete does not implement TargetIface",
			opt:     fxscope.ForwardCase[envScope, authorHandle](func(s gitTagScope) commitScope { return s }),
			wantSub: "does not implement",
		},
		{
			name:    "ForwardCase identical TargetIface and SourceScope",
			opt:     fxscope.ForwardCase[authorScope, authorHandle](func(s gitPushScope) authorScope { return s }),
			wantSub: "must differ from target interface",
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

func TestDispatch_startupExhaustiveness(t *testing.T) {
	t.Run("missing case for explicitly registered scope fails startup", func(t *testing.T) {
		var envSrc source.Source[envScope, envName]
		app := fx.New(
			fx.NopLogger,
			fxscope.Dispatch[envScope, envName](),
			fxscope.RegisterScope[unhandledScope](),
			fxscope.RegisterScope[unhandledScope](), // duplicate registration deduplicated
			fxscope.RegisterScope[unrelatedConcreteScope](),
			fx.Populate(&envSrc),
		)
		err := app.Err()
		if !errors.Is(err, fxscope.ErrMissingDispatchCase) {
			t.Fatalf("got err %v, want ErrMissingDispatchCase", err)
		}
		for _, want := range []string{"fxscope.Dispatch", "fxscope_test.unhandledScope", "fxscope_test.envScope"} {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("err %q missing substring %q", err.Error(), want)
			}
		}
	})

	t.Run("missing case for scope auto-registered via Provide fails startup", func(t *testing.T) {
		var envSrc source.Source[envScope, envName]
		app := fx.New(
			fx.NopLogger,
			fx.Supply("author:"),
			fxscope.Dispatch[envScope, envName](),
			fxscope.Provide(asyncAuthorModule.produce),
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
			fxscope.Dispatch[envScope, envName](),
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
			fxscope.Dispatch[envScope, envName](),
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
			fxscope.Dispatch[envScope, envName](),
			fxscope.RegisterScope[asyncScope](),
			fxscope.RegisterScope[unrelatedConcreteScope](),
			fxscope.Case[envScope](fxscope.Provide(asyncEnvModule.produce)),
			fx.Populate(&envSrc),
		)
		app.RequireStart()
		defer app.RequireStop()
	})
}

func TestDispatch_duplicateCaseFailsStartup(t *testing.T) {
	var envSrc source.Source[envScope, envName]
	dupCase := fx.Provide(fx.Annotate(
		func() (scope.Case[envScope, envName], error) {
			return scope.For[envScope](source.Const[asyncScope](envName("dup")))
		},
		fx.ResultTags(`group:"godi_scope_cases"`),
	))
	app := fx.New(
		fx.NopLogger,
		fxscope.Dispatch[envScope, envName](),
		fxscope.Case[envScope](fxscope.Provide(asyncEnvModule.produce)),
		dupCase,
		fx.Populate(&envSrc),
	)
	if err := app.Err(); err == nil || !strings.Contains(err.Error(), "duplicate Case") {
		t.Fatalf("got err %v, want duplicate Case", err)
	}
}
