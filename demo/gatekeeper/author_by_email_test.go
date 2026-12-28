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

type authorByEmailController struct {
	commit    domain.CommitRecord
	commitErr error
	directory *directorytest.Controller
}

func setUpAuthorByEmail(t *testing.T, scopeToken CommitPromoteScope) (
	source.Source[CommitPromoteScope, domain.AuthorHandle],
	*authorByEmailController,
) {
	t.Helper()
	dirMod, dirCtrl := directorytest.Module(t)
	ctrl := &authorByEmailController{directory: dirCtrl}
	sut := buildWithFx[source.Source[CommitPromoteScope, domain.AuthorHandle]](t,
		provideAuthorByEmail(),
		dirMod,
		fx.Supply(&http.Client{}, fakesource.Producing(t, scopeToken, &ctrl.commit, &ctrl.commitErr)),
	)
	return sut, ctrl
}

func TestAuthorByEmailSource_resolvesHandleFromCommitEmail(t *testing.T) {
	scopeToken := CommitPromoteScope{}
	sut, ctrl := setUpAuthorByEmail(t, scopeToken)
	ctrl.commit = domain.CommitRecord{SHA: "abc", AuthorEmail: "alice@example.com"}
	ctrl.directory.SeedEmail("alice@example.com", "alice")

	ctx := scope.Enter(t.Context(), scopeToken)
	got, err := sut(ctx, scopeToken)
	if err != nil {
		t.Fatalf("sut: %v", err)
	}
	if diff := cmp.Diff(domain.AuthorHandle("alice"), got); diff != "" {
		t.Fatalf("AuthorHandle mismatch (-want +got):\n%s", diff)
	}
}

func TestAuthorByEmailSource_notFoundForUnknownEmail(t *testing.T) {
	scopeToken := CommitPromoteScope{}
	sut, ctrl := setUpAuthorByEmail(t, scopeToken)
	ctrl.commit = domain.CommitRecord{SHA: "abc", AuthorEmail: "unknown@example.com"}

	ctx := scope.Enter(t.Context(), scopeToken)
	if _, err := sut(ctx, scopeToken); !errors.Is(err, directory.ErrNotFound) {
		t.Fatalf("got err %v, want directory.ErrNotFound", err)
	}
}

func TestAuthorByEmailSource_propagatesCommitErrorWithoutCallingDirectory(t *testing.T) {
	scopeToken := CommitPromoteScope{}
	sut, ctrl := setUpAuthorByEmail(t, scopeToken)
	boom := errors.New("commit err")
	ctrl.commit = domain.CommitRecord{AuthorEmail: "alice@example.com"}
	ctrl.commitErr = boom

	ctx := scope.Enter(t.Context(), scopeToken)
	if _, err := sut(ctx, scopeToken); !errors.Is(err, boom) {
		t.Fatalf("got err %v, want %v", err, boom)
	}
	if ctrl.directory.EmailLookupCount("alice@example.com") != 0 {
		t.Fatalf("expected 0 lookups, got %d", ctrl.directory.EmailLookupCount("alice@example.com"))
	}
}

func TestAuthorByEmailSource_propagatesDirectoryBackendError(t *testing.T) {
	scopeToken := CommitPromoteScope{}
	sut, ctrl := setUpAuthorByEmail(t, scopeToken)
	ctrl.commit = domain.CommitRecord{AuthorEmail: "alice@example.com"}
	ctrl.directory.FailEmailLookups(http.StatusServiceUnavailable)

	ctx := scope.Enter(t.Context(), scopeToken)
	if _, err := sut(ctx, scopeToken); err == nil || !strings.Contains(err.Error(), "HTTP 503") {
		t.Fatalf("got err %v, want HTTP 503 error", err)
	}
}
