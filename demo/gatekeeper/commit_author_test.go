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
	"github.com/dustinheestand/godi/demo/collab/gitrepo"
	"github.com/dustinheestand/godi/demo/collab/gitrepo/gitrepotest"
	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/fakesource"
	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
)

type commitAuthorController struct {
	sha       domain.CommitSHA
	shaErr    error
	gitRepo   *gitrepotest.Controller
	directory *directorytest.Controller
}

func setUpCommitAuthor(t *testing.T, scopeToken CommitPromoteScope) (
	source.Source[CommitPromoteScope, domain.AuthorHandle],
	*commitAuthorController,
) {
	t.Helper()
	repoMod, repoCtrl := gitrepotest.Module(t)
	dirMod, dirCtrl := directorytest.Module(t)
	ctrl := &commitAuthorController{gitRepo: repoCtrl, directory: dirCtrl}
	sut := buildWithFx[source.Source[CommitPromoteScope, domain.AuthorHandle]](t,
		provideCommitAuthor(),
		repoMod,
		dirMod,
		fx.Supply(&http.Client{}, fakesource.Producing(t, scopeToken, &ctrl.sha, &ctrl.shaErr)),
	)
	return sut, ctrl
}

func TestCommitAuthorSource_resolvesAuthorHandleFromCommitSHA(t *testing.T) {
	scopeToken := CommitPromoteScope{}
	sut, ctrl := setUpCommitAuthor(t, scopeToken)
	ctrl.sha = ctrl.gitRepo.SeedCommit("alice@example.com")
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

func TestCommitAuthorSource_propagatesSHAErrorWithoutCallingCollaborators(t *testing.T) {
	scopeToken := CommitPromoteScope{}
	sut, ctrl := setUpCommitAuthor(t, scopeToken)
	boom := errors.New("sha err")
	ctrl.sha = ctrl.gitRepo.SeedCommit("alice@example.com")
	ctrl.shaErr = boom
	ctrl.gitRepo.FailLookups()

	ctx := scope.Enter(t.Context(), scopeToken)
	if _, err := sut(ctx, scopeToken); !errors.Is(err, boom) {
		t.Fatalf("got err %v, want %v", err, boom)
	}
	if ctrl.directory.EmailLookupCount("alice@example.com") != 0 {
		t.Fatalf("expected 0 directory email lookups, got %d", ctrl.directory.EmailLookupCount("alice@example.com"))
	}
}

func TestCommitAuthorSource_notFoundWhenCommitAbsent(t *testing.T) {
	scopeToken := CommitPromoteScope{}
	sut, ctrl := setUpCommitAuthor(t, scopeToken)
	ctrl.sha = "0000000000000000000000000000000000000000"

	ctx := scope.Enter(t.Context(), scopeToken)
	if _, err := sut(ctx, scopeToken); !errors.Is(err, gitrepo.ErrNotFound) {
		t.Fatalf("got err %v, want gitrepo.ErrNotFound", err)
	}
}

func TestCommitAuthorSource_propagatesGitSubprocessError(t *testing.T) {
	scopeToken := CommitPromoteScope{}
	sut, ctrl := setUpCommitAuthor(t, scopeToken)
	ctrl.sha = ctrl.gitRepo.SeedCommit("alice@example.com")
	ctrl.gitRepo.FailLookups()

	ctx := scope.Enter(t.Context(), scopeToken)
	_, err := sut(ctx, scopeToken)
	if err == nil || errors.Is(err, gitrepo.ErrNotFound) {
		t.Fatalf("got err %v, want non-NotFound git error", err)
	}
}

func TestCommitAuthorSource_notFoundWhenEmailAbsent(t *testing.T) {
	scopeToken := CommitPromoteScope{}
	sut, ctrl := setUpCommitAuthor(t, scopeToken)
	ctrl.sha = ctrl.gitRepo.SeedCommit("unknown@example.com")

	ctx := scope.Enter(t.Context(), scopeToken)
	if _, err := sut(ctx, scopeToken); !errors.Is(err, directory.ErrNotFound) {
		t.Fatalf("got err %v, want directory.ErrNotFound", err)
	}
}

func TestCommitAuthorSource_propagatesDirectoryBackendError(t *testing.T) {
	scopeToken := CommitPromoteScope{}
	sut, ctrl := setUpCommitAuthor(t, scopeToken)
	ctrl.sha = ctrl.gitRepo.SeedCommit("alice@example.com")
	ctrl.directory.FailEmailLookups(http.StatusServiceUnavailable)

	ctx := scope.Enter(t.Context(), scopeToken)
	if _, err := sut(ctx, scopeToken); err == nil || !strings.Contains(err.Error(), "HTTP 503") {
		t.Fatalf("got err %v, want HTTP 503 error", err)
	}
}
