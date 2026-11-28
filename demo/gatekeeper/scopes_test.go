package gatekeeper

import (
	"context"
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"
	"go.uber.org/fx"

	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/fxscope"
	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
)

type unhandledAuthorScope struct{}

func (unhandledAuthorScope) ThisIsAScope(source.ScopeMarker) {}
func (unhandledAuthorScope) IsAuthorScope(AuthorScopeMarker) {}

type unhandledEnvScope struct{}

func (unhandledEnvScope) ThisIsAScope(source.ScopeMarker) {}
func (unhandledEnvScope) IsEnvScope(EnvScopeMarker)       {}

type unhandledGateScope struct {
	unhandledAuthorScope
	unhandledEnvScope
}

func (unhandledGateScope) ThisIsAScope(source.ScopeMarker) {}
func (unhandledGateScope) IsGateScope(GateScopeMarker)     {}

type stubAuthorCaseModule struct{ fx.In }

func (stubAuthorCaseModule) produce(_ context.Context, _ CommitPromoteScope) (domain.AuthorHandle, error) {
	return "carol", nil
}

type stubEnvCaseModule struct{ fx.In }

func (stubEnvCaseModule) produce(_ context.Context, _ PromoteScope) (domain.Environment, error) {
	return domain.EnvProd, nil
}

type stubArtifactsCaseModule struct{ fx.In }

func (stubArtifactsCaseModule) produce(_ context.Context, _ DryRunScope) ([]domain.ArtifactID, error) {
	return []domain.ArtifactID{"api@v1"}, nil
}

func TestBoundaryAuthorHandle_routesRegisteredCase(t *testing.T) {
	sut := buildWithFx[source.Source[AuthorScope, domain.AuthorHandle]](t,
		boundaryInputsModule(),
		fxscope.Case[AuthorScope](fxscope.Provide(stubAuthorCaseModule.produce)),
	)

	scopeToken := CommitPromoteScope{}
	ctx := scope.Enter(t.Context(), scopeToken)
	got, err := sut(ctx, scopeToken)
	if err != nil {
		t.Fatalf("sut: %v", err)
	}
	if diff := cmp.Diff(domain.AuthorHandle("carol"), got); diff != "" {
		t.Fatalf("AuthorHandle mismatch (-want +got):\n%s", diff)
	}
}

func TestBoundaryAuthorHandle_unhandledScopeReturnsError(t *testing.T) {
	sut := buildWithFx[source.Source[AuthorScope, domain.AuthorHandle]](t, boundaryInputsModule())

	if _, err := sut(t.Context(), unhandledAuthorScope{}); !errors.Is(err, scope.ErrUnhandledScope) {
		t.Fatalf("got err %v, want ErrUnhandledScope", err)
	}
}

func TestBoundaryEnvironment_routesRegisteredCase(t *testing.T) {
	sut := buildWithFx[source.Source[EnvScope, domain.Environment]](t,
		boundaryInputsModule(),
		fxscope.Case[EnvScope](fxscope.Provide(stubEnvCaseModule.produce)),
	)

	scopeToken := PromoteScope{}
	ctx := scope.Enter(t.Context(), scopeToken)
	got, err := sut(ctx, scopeToken)
	if err != nil {
		t.Fatalf("sut: %v", err)
	}
	if diff := cmp.Diff(domain.EnvProd, got); diff != "" {
		t.Fatalf("Environment mismatch (-want +got):\n%s", diff)
	}
}

func TestBoundaryEnvironment_unhandledScopeReturnsError(t *testing.T) {
	sut := buildWithFx[source.Source[EnvScope, domain.Environment]](t, boundaryInputsModule())

	if _, err := sut(t.Context(), unhandledEnvScope{}); !errors.Is(err, scope.ErrUnhandledScope) {
		t.Fatalf("got err %v, want ErrUnhandledScope", err)
	}
}

func TestBoundaryArtifactIDs_routesRegisteredCase(t *testing.T) {
	sut := buildWithFx[source.Source[GateScope, []domain.ArtifactID]](t,
		boundaryInputsModule(),
		fxscope.Case[GateScope](fxscope.Provide(stubArtifactsCaseModule.produce)),
	)

	scopeToken := DryRunScope{}
	ctx := scope.Enter(t.Context(), scopeToken)
	got, err := sut(ctx, scopeToken)
	if err != nil {
		t.Fatalf("sut: %v", err)
	}
	if diff := cmp.Diff([]domain.ArtifactID{"api@v1"}, got); diff != "" {
		t.Fatalf("ArtifactIDs mismatch (-want +got):\n%s", diff)
	}
}

func TestBoundaryArtifactIDs_unhandledScopeReturnsError(t *testing.T) {
	sut := buildWithFx[source.Source[GateScope, []domain.ArtifactID]](t, boundaryInputsModule())

	if _, err := sut(t.Context(), unhandledGateScope{}); !errors.Is(err, scope.ErrUnhandledScope) {
		t.Fatalf("got err %v, want ErrUnhandledScope", err)
	}
}

func TestBoundaryArtifactID_extractsFromArtifactEntityScope(t *testing.T) {
	sut := buildWithFx[source.Source[ArtifactEntityScope, domain.ArtifactID]](t, boundaryInputsModule())

	got, err := sut(t.Context(), ArtifactEntityScope{ID: "api@v1"})
	if err != nil {
		t.Fatalf("sut: %v", err)
	}
	if diff := cmp.Diff(domain.ArtifactID("api@v1"), got); diff != "" {
		t.Fatalf("ArtifactID mismatch (-want +got):\n%s", diff)
	}
}

func TestBoundaryAuthorHandle_failsStartupWhenRegisteredScopeMissingCase(t *testing.T) {
	var dst source.Source[AuthorScope, domain.AuthorHandle]
	app := fx.New(
		fx.NopLogger,
		boundaryInputsModule(),
		fxscope.RegisterScope[unhandledAuthorScope](),
		fx.Populate(&dst),
	)
	if !errors.Is(app.Err(), fxscope.ErrMissingDispatchCase) {
		t.Fatalf("got err %v, want ErrMissingDispatchCase", app.Err())
	}
}

func TestBoundaryEnvironment_failsStartupWhenRegisteredScopeMissingCase(t *testing.T) {
	var dst source.Source[EnvScope, domain.Environment]
	app := fx.New(
		fx.NopLogger,
		boundaryInputsModule(),
		fxscope.RegisterScope[unhandledEnvScope](),
		fx.Populate(&dst),
	)
	if !errors.Is(app.Err(), fxscope.ErrMissingDispatchCase) {
		t.Fatalf("got err %v, want ErrMissingDispatchCase", app.Err())
	}
}

func TestBoundaryArtifactIDs_failsStartupWhenRegisteredScopeMissingCase(t *testing.T) {
	var dst source.Source[GateScope, []domain.ArtifactID]
	app := fx.New(
		fx.NopLogger,
		boundaryInputsModule(),
		fxscope.RegisterScope[unhandledGateScope](),
		fx.Populate(&dst),
	)
	if !errors.Is(app.Err(), fxscope.ErrMissingDispatchCase) {
		t.Fatalf("got err %v, want ErrMissingDispatchCase", app.Err())
	}
}
