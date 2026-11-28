package gatekeeper

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"go.uber.org/fx"

	"github.com/dustinheestand/godi/demo/collab/directory"
	"github.com/dustinheestand/godi/demo/collab/directory/directorytest"
	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/fakesource"
	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
)

type promoteEnvController struct {
	requestedEnv    RequestedEnv
	requestedEnvErr error
	ticket          domain.TicketID
	ticketErr       error
	directory       *directorytest.Controller
}

func setUpPromoteEnv(t *testing.T, scopeToken PromoteScope) (
	source.Source[PromoteScope, domain.Environment],
	*promoteEnvController,
) {
	t.Helper()
	dirMod, dirCtrl := directorytest.Module(t)
	ctrl := &promoteEnvController{directory: dirCtrl}
	sut := buildWithFx[source.Source[PromoteScope, domain.Environment]](t,
		providePromoteEnv(),
		dirMod,
		fx.Supply(
			&http.Client{},
			fakesource.Producing(t, scopeToken, &ctrl.requestedEnv, &ctrl.requestedEnvErr),
			fakesource.Producing(t, scopeToken, &ctrl.ticket, &ctrl.ticketErr),
		),
	)
	return sut, ctrl
}

func TestPromoteEnvSource_returnsExplicitRequestedEnvWithoutDirectoryLookup(t *testing.T) {
	scopeToken := PromoteScope{}
	sut, ctrl := setUpPromoteEnv(t, scopeToken)
	ctrl.requestedEnv = RequestedEnv(domain.EnvStaging)
	ctrl.ticket = "REL-1"

	ctx := scope.Enter(t.Context(), scopeToken)
	got, err := sut(ctx, scopeToken)
	if err != nil {
		t.Fatalf("sut: %v", err)
	}
	if diff := cmp.Diff(domain.EnvStaging, got); diff != "" {
		t.Fatalf("Environment mismatch (-want +got):\n%s", diff)
	}
	if ctrl.directory.TicketRouteLookupCount("REL-1") != 0 {
		t.Fatalf("expected 0 lookups, got %d", ctrl.directory.TicketRouteLookupCount("REL-1"))
	}
}

func TestPromoteEnvSource_resolvesEmptyRequestedEnvFromTicketRoute(t *testing.T) {
	scopeToken := PromoteScope{}
	sut, ctrl := setUpPromoteEnv(t, scopeToken)
	ctrl.ticket = "REL-99"
	ctrl.directory.SeedTicketRoute("REL-99", domain.EnvProd)

	ctx := scope.Enter(t.Context(), scopeToken)
	got, err := sut(ctx, scopeToken)
	if err != nil {
		t.Fatalf("sut: %v", err)
	}
	if diff := cmp.Diff(domain.EnvProd, got); diff != "" {
		t.Fatalf("Environment mismatch (-want +got):\n%s", diff)
	}
}

func TestPromoteEnvSource_notFoundWhenTicketHasNoRoute(t *testing.T) {
	scopeToken := PromoteScope{}
	sut, ctrl := setUpPromoteEnv(t, scopeToken)
	ctrl.ticket = "REL-MISSING"

	ctx := scope.Enter(t.Context(), scopeToken)
	if _, err := sut(ctx, scopeToken); !errors.Is(err, directory.ErrNotFound) {
		t.Fatalf("got err %v, want directory.ErrNotFound", err)
	}
}

func TestPromoteEnvSource_propagatesRequestedEnvErrorWithoutCallingDirectory(t *testing.T) {
	scopeToken := PromoteScope{}
	sut, ctrl := setUpPromoteEnv(t, scopeToken)
	boom := errors.New("requested env err")
	ctrl.requestedEnvErr = boom
	ctrl.ticket = "REL-1"

	ctx := scope.Enter(t.Context(), scopeToken)
	if _, err := sut(ctx, scopeToken); !errors.Is(err, boom) {
		t.Fatalf("got err %v, want %v", err, boom)
	}
	if ctrl.directory.TicketRouteLookupCount("REL-1") != 0 {
		t.Fatalf("expected 0 lookups on requested env error, got %d", ctrl.directory.TicketRouteLookupCount("REL-1"))
	}
}

func TestPromoteEnvSource_propagatesTicketSourceErrorWithoutCallingDirectory(t *testing.T) {
	scopeToken := PromoteScope{}
	sut, ctrl := setUpPromoteEnv(t, scopeToken)
	boom := errors.New("ticket err")
	ctrl.ticket = "REL-1"
	ctrl.ticketErr = boom

	ctx := scope.Enter(t.Context(), scopeToken)
	if _, err := sut(ctx, scopeToken); !errors.Is(err, boom) {
		t.Fatalf("got err %v, want %v", err, boom)
	}
	if ctrl.directory.TicketRouteLookupCount("REL-1") != 0 {
		t.Fatalf("expected 0 lookups on ticket error, got %d", ctrl.directory.TicketRouteLookupCount("REL-1"))
	}
}

func TestPromoteEnvSource_propagatesDirectoryBackendError(t *testing.T) {
	scopeToken := PromoteScope{}
	sut, ctrl := setUpPromoteEnv(t, scopeToken)
	ctrl.ticket = "REL-1"
	ctrl.directory.FailTicketRouteLookups(http.StatusServiceUnavailable)

	ctx := scope.Enter(t.Context(), scopeToken)
	if _, err := sut(ctx, scopeToken); err == nil || !strings.Contains(err.Error(), "HTTP 503") {
		t.Fatalf("got err %v, want HTTP 503 error", err)
	}
}
