package fxscope_test

import (
	"context"
	"errors"
	"testing"

	"go.uber.org/fx"
	"go.uber.org/fx/fxtest"

	"github.com/dustinheestand/godi/fxscope"
	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
)

type authorHandle string
type envName string

type authorScope interface {
	source.Scope
	isAuthorScope()
}

type syncAuthorScope interface {
	authorScope
	Author() authorHandle
}

type envScope interface {
	source.Scope
	isEnvScope()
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

func (simpleScope) ThisIsAScope()          {}
func (simpleScope) isAuthorScope()         {}
func (simpleScope) isEnvScope()            {}
func (s simpleScope) Author() authorHandle { return s.author }
func (s simpleScope) Env() envName         { return s.env }

type asyncScope struct {
	sha    string
	ticket string
}

func (asyncScope) ThisIsAScope()  {}
func (asyncScope) isAuthorScope() {}
func (asyncScope) isEnvScope()    {}

type unhandledScope struct{}

func (unhandledScope) ThisIsAScope()  {}
func (unhandledScope) isAuthorScope() {}
func (unhandledScope) isEnvScope()    {}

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
	ctx := scope.Enter[asyncScope](t.Context())
	gotAsyncAuthor, err := authorSrc(ctx, asyncScope{sha: "abc", ticket: "T-1"})
	if err != nil || gotAsyncAuthor != "author:abc" {
		t.Fatalf("async author = (%q, %v), want (author:abc, nil)", gotAsyncAuthor, err)
	}
	gotAsyncEnv, err := envSrc(ctx, asyncScope{sha: "abc", ticket: "T-1"})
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

	ctx := scope.Enter[asyncScope](t.Context())
	got, err := envSrc(ctx, asyncScope{ticket: "REL-7"})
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

func TestValidationPanics(t *testing.T) {
	cases := []struct {
		name string
		fn   func()
	}{
		{
			name: "Dispatch nil syncFn",
			fn:   func() { fxscope.Dispatch[authorScope, syncAuthorScope, authorHandle](nil) },
		},
		{
			name: "Dispatch non-interface Iface",
			fn:   func() { fxscope.Dispatch[simpleScope](syncAuthorScope.Author) },
		},
		{
			name: "Dispatch non-interface Sync",
			fn:   func() { fxscope.Dispatch[authorScope](func(s simpleScope) authorHandle { return s.author }) },
		},
		{
			name: "Dispatch Sync does not implement Iface",
			fn:   func() { fxscope.Dispatch[authorScope](unrelatedScope.Other) },
		},
		{
			name: "DispatchOnly non-interface Iface",
			fn:   func() { fxscope.DispatchOnly[simpleScope, string]() },
		},
		{
			name: "ProvideCase nil fn",
			fn:   func() { fxscope.ProvideCase[authorScope, asyncAuthorModule, asyncScope, authorHandle](nil) },
		},
		{
			name: "ProvideCase non-interface Iface",
			fn:   func() { fxscope.ProvideCase[simpleScope](asyncAuthorModule.produce) },
		},
		{
			name: "ProvideCase interface Concrete",
			fn: func() {
				fxscope.ProvideCase[authorScope](func(_ struct{}, _ context.Context, _ syncAuthorScope) (authorHandle, error) {
					return "", nil
				})
			},
		},
		{
			name: "ProvideCase Concrete does not implement Iface",
			fn: func() {
				type nonAuthor struct{ source.Scope }
				fxscope.ProvideCase[authorScope](func(_ struct{}, _ context.Context, _ nonAuthor) (authorHandle, error) {
					return "", nil
				})
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			defer func() {
				if r := recover(); r == nil {
					t.Fatalf("expected panic for %s", tc.name)
				}
			}()
			tc.fn()
		})
	}
}
