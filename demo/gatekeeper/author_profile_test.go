package gatekeeper

import (
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"
	"go.uber.org/fx"

	"github.com/dustinheestand/godi/fakesource"
	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
	"github.com/dustinheestand/godi-demo/collab/registry"
	"github.com/dustinheestand/godi-demo/collab/registry/registrytest"
	"github.com/dustinheestand/godi-demo/domain"
)

type authorProfileController struct {
	author    domain.AuthorHandle
	authorErr error
	registry  *registrytest.Controller
}

func setUpAuthorProfile(t *testing.T, scopeToken AuthorScope) (
	source.Source[AuthorScope, domain.AuthorProfile],
	*authorProfileController,
) {
	t.Helper()
	reg, regCtrl := registrytest.New(t)
	ctrl := &authorProfileController{registry: regCtrl}
	sut := buildWithFx[source.Source[AuthorScope, domain.AuthorProfile]](t,
		provideAuthorProfile(),
		fx.Supply(reg, fakesource.Producing(t, scopeToken, &ctrl.author, &ctrl.authorErr)),
	)
	return sut, ctrl
}

func TestAuthorProfileSource_looksUpSeededProfile(t *testing.T) {
	scopeToken := opaqueAuthorScope{}
	sut, ctrl := setUpAuthorProfile(t, scopeToken)
	want := domain.AuthorProfile{Handle: "alice", TenureDays: 420, SecurityTrained: true, RecentIncidents: 0}
	ctrl.author = "alice"
	ctrl.registry.SeedAuthor(want)

	ctx := scope.Enter(t.Context(), scopeToken)
	got, err := sut(ctx, scopeToken)
	if err != nil {
		t.Fatalf("sut: %v", err)
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("AuthorProfile mismatch (-want +got):\n%s", diff)
	}
}

func TestAuthorProfileSource_notFoundWhenAuthorAbsent(t *testing.T) {
	scopeToken := opaqueAuthorScope{}
	sut, ctrl := setUpAuthorProfile(t, scopeToken)
	ctrl.author = "ghost"

	ctx := scope.Enter(t.Context(), scopeToken)
	if _, err := sut(ctx, scopeToken); !errors.Is(err, registry.ErrNotFound) {
		t.Fatalf("got err %v, want registry.ErrNotFound", err)
	}
}

func TestAuthorProfileSource_propagatesAuthorSourceErrorWithoutCallingRegistry(t *testing.T) {
	scopeToken := opaqueAuthorScope{}
	sut, ctrl := setUpAuthorProfile(t, scopeToken)
	boom := errors.New("author source failed")
	ctrl.author = "alice"
	ctrl.authorErr = boom

	ctx := scope.Enter(t.Context(), scopeToken)
	if _, err := sut(ctx, scopeToken); !errors.Is(err, boom) {
		t.Fatalf("got err %v, want %v", err, boom)
	}
	if ctrl.registry.AuthorLookupCount("alice") != 0 {
		t.Fatalf("expected 0 registry calls on upstream error, got %d", ctrl.registry.AuthorLookupCount("alice"))
	}
}

func TestAuthorProfileSource_propagatesRegistryBackendError(t *testing.T) {
	scopeToken := opaqueAuthorScope{}
	sut, ctrl := setUpAuthorProfile(t, scopeToken)
	backendErr := errors.New("storage timeout")
	ctrl.author = "alice"
	ctrl.registry.FailAuthorLookups(backendErr)

	ctx := scope.Enter(t.Context(), scopeToken)
	if _, err := sut(ctx, scopeToken); !errors.Is(err, backendErr) {
		t.Fatalf("got err %v, want %v", err, backendErr)
	}
}
