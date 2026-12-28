package gatekeeper

import (
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"
	"go.uber.org/fx"

	"github.com/dustinheestand/godi/demo/collab/gitrepo"
	"github.com/dustinheestand/godi/demo/collab/gitrepo/gitrepotest"
	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/fakesource"
	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
)

type commitRecordController struct {
	sha     domain.CommitSHA
	shaErr  error
	gitRepo *gitrepotest.Controller
}

func setUpCommitRecord(t *testing.T, scopeToken CommitPromoteScope) (
	source.Source[CommitPromoteScope, domain.CommitRecord],
	*commitRecordController,
) {
	t.Helper()
	repoMod, repoCtrl := gitrepotest.Module(t)
	ctrl := &commitRecordController{gitRepo: repoCtrl}
	sut := buildWithFx[source.Source[CommitPromoteScope, domain.CommitRecord]](t,
		provideCommitRecord(),
		repoMod,
		fx.Supply(fakesource.Producing(t, scopeToken, &ctrl.sha, &ctrl.shaErr)),
	)
	return sut, ctrl
}

func TestCommitRecordSource_looksUpSeededCommit(t *testing.T) {
	scopeToken := CommitPromoteScope{}
	sut, ctrl := setUpCommitRecord(t, scopeToken)
	want := domain.CommitRecord{SHA: "cafe123", AuthorEmail: "alice@example.com"}
	ctrl.sha = "cafe123"
	ctrl.gitRepo.SeedCommit(want)

	ctx := scope.Enter(t.Context(), scopeToken)
	got, err := sut(ctx, scopeToken)
	if err != nil {
		t.Fatalf("sut: %v", err)
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("CommitRecord mismatch (-want +got):\n%s", diff)
	}
}

func TestCommitRecordSource_notFoundWhenCommitAbsent(t *testing.T) {
	scopeToken := CommitPromoteScope{}
	sut, ctrl := setUpCommitRecord(t, scopeToken)
	ctrl.sha = "unknown"

	ctx := scope.Enter(t.Context(), scopeToken)
	if _, err := sut(ctx, scopeToken); !errors.Is(err, gitrepo.ErrNotFound) {
		t.Fatalf("got err %v, want gitrepo.ErrNotFound", err)
	}
}

func TestCommitRecordSource_propagatesSHAErrorWithoutCallingGit(t *testing.T) {
	scopeToken := CommitPromoteScope{}
	sut, ctrl := setUpCommitRecord(t, scopeToken)
	boom := errors.New("sha err")
	ctrl.sha = "cafe123"
	ctrl.shaErr = boom

	ctx := scope.Enter(t.Context(), scopeToken)
	if _, err := sut(ctx, scopeToken); !errors.Is(err, boom) {
		t.Fatalf("got err %v, want %v", err, boom)
	}
	if ctrl.gitRepo.CommitLookupCount("cafe123") != 0 {
		t.Fatalf("expected 0 git lookups, got %d", ctrl.gitRepo.CommitLookupCount("cafe123"))
	}
}

func TestCommitRecordSource_propagatesGitSubprocessError(t *testing.T) {
	scopeToken := CommitPromoteScope{}
	sut, ctrl := setUpCommitRecord(t, scopeToken)
	backendErr := errors.New("git backend down")
	ctrl.sha = "cafe123"
	ctrl.gitRepo.FailLookups(backendErr)

	ctx := scope.Enter(t.Context(), scopeToken)
	if _, err := sut(ctx, scopeToken); !errors.Is(err, backendErr) {
		t.Fatalf("got err %v, want %v", err, backendErr)
	}
}
