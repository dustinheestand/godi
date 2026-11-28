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

type authorProfileController struct {
	author    domain.AuthorHandle
	authorErr error
	directory *directorytest.Controller
}

func setUpAuthorProfile(t *testing.T, scopeToken AuthorScope) (
	source.Source[AuthorScope, domain.AuthorProfile],
	*authorProfileController,
) {
	t.Helper()
	dirMod, dirCtrl := directorytest.Module(t)
	ctrl := &authorProfileController{directory: dirCtrl}
	sut := buildWithFx[source.Source[AuthorScope, domain.AuthorProfile]](t,
		provideAuthorProfile(),
		dirMod,
		fx.Supply(&http.Client{}, fakesource.Producing(t, scopeToken, &ctrl.author, &ctrl.authorErr)),
	)
	return sut, ctrl
}

func TestAuthorProfileSource_looksUpSeededProfile(t *testing.T) {
	scopeToken := opaqueAuthorScope{}
	sut, ctrl := setUpAuthorProfile(t, scopeToken)
	want := domain.AuthorProfile{Handle: "alice", TenureDays: 420, SecurityTrained: true, RecentIncidents: 0}
	ctrl.author = "alice"
	ctrl.directory.SeedAuthor(want)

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
	if _, err := sut(ctx, scopeToken); !errors.Is(err, directory.ErrNotFound) {
		t.Fatalf("got err %v, want directory.ErrNotFound", err)
	}
}

func TestAuthorProfileSource_propagatesAuthorSourceErrorWithoutCallingDirectory(t *testing.T) {
	scopeToken := opaqueAuthorScope{}
	sut, ctrl := setUpAuthorProfile(t, scopeToken)
	boom := errors.New("author source failed")
	ctrl.author = "alice"
	ctrl.authorErr = boom

	ctx := scope.Enter(t.Context(), scopeToken)
	if _, err := sut(ctx, scopeToken); !errors.Is(err, boom) {
		t.Fatalf("got err %v, want %v", err, boom)
	}
	if ctrl.directory.AuthorLookupCount("alice") != 0 {
		t.Fatalf("expected 0 directory calls on upstream error, got %d", ctrl.directory.AuthorLookupCount("alice"))
	}
}

func TestAuthorProfileSource_propagatesDirectoryBackendError(t *testing.T) {
	scopeToken := opaqueAuthorScope{}
	sut, ctrl := setUpAuthorProfile(t, scopeToken)
	ctrl.author = "alice"
	ctrl.directory.FailAuthorLookups(http.StatusServiceUnavailable)

	ctx := scope.Enter(t.Context(), scopeToken)
	if _, err := sut(ctx, scopeToken); err == nil || !strings.Contains(err.Error(), "HTTP 503") {
		t.Fatalf("got err %v, want HTTP 503 error", err)
	}
}
