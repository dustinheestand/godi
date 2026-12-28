package gitrepo_test

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"go.uber.org/fx"
	"go.uber.org/fx/fxtest"

	"github.com/dustinheestand/godi/demo/collab/gitrepo"
	"github.com/dustinheestand/godi/demo/collab/gitrepo/gitrepotest"
	"github.com/dustinheestand/godi/demo/domain"
)

func TestClient_resolvesAuthorEmailFromRealGitRepo(t *testing.T) {
	c, ctrl := gitrepotest.New(t)
	sha := ctrl.SeedCommit("alice@example.com")

	got, err := c.LookupCommit(t.Context(), sha)
	if err != nil {
		t.Fatalf("LookupCommit: %v", err)
	}
	want := domain.CommitRecord{SHA: sha, AuthorEmail: "alice@example.com"}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("CommitRecord mismatch (-want +got):\n%s", diff)
	}
}

func TestClient_unknownRevisionMapsToErrNotFound(t *testing.T) {
	c, _ := gitrepotest.New(t)

	if _, err := c.LookupCommit(t.Context(), "0000000000000000000000000000000000000000"); !errors.Is(err, gitrepo.ErrNotFound) || !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("got err %v, want ErrNotFound", err)
	}
}

func TestGitRepoModule_wiresFromInjectedConfig(t *testing.T) {
	repoMod, ctrl := gitrepotest.Module(t)
	var c *gitrepo.Client
	app := fxtest.New(t, fx.NopLogger, repoMod, fx.Populate(&c))
	app.RequireStart()
	defer app.RequireStop()

	sha := ctrl.SeedCommit("alice@example.com")
	got, err := c.LookupCommit(t.Context(), sha)
	if err != nil {
		t.Fatalf("LookupCommit: %v", err)
	}
	want := domain.CommitRecord{SHA: sha, AuthorEmail: "alice@example.com"}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("CommitRecord mismatch (-want +got):\n%s", diff)
	}
}

func TestClient_handlesInvalidSHACanceledContextAndSubprocessErrors(t *testing.T) {
	t.Run("flag-like or empty SHA rejected", func(t *testing.T) {
		c, _ := gitrepotest.New(t)
		for _, bad := range []domain.CommitSHA{"", "--version"} {
			if _, err := c.LookupCommit(t.Context(), bad); !errors.Is(err, gitrepo.ErrNotFound) {
				t.Fatalf("SHA %q err = %v, want ErrNotFound", bad, err)
			}
		}
	})

	t.Run("canceled context propagates context.Canceled", func(t *testing.T) {
		c, ctrl := gitrepotest.New(t)
		sha := ctrl.SeedCommit("alice@example.com")
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := c.LookupCommit(ctx, sha); !errors.Is(err, context.Canceled) {
			t.Fatalf("got err %v, want context.Canceled", err)
		}
	})

	t.Run("non-git repository returns unexpected git error", func(t *testing.T) {
		c, ctrl := gitrepotest.New(t)
		sha := ctrl.SeedCommit("alice@example.com")
		ctrl.FailLookups()
		_, err := c.LookupCommit(t.Context(), sha)
		if err == nil || errors.Is(err, gitrepo.ErrNotFound) {
			t.Fatalf("got err %v, want non-NotFound git error", err)
		}
	})

	t.Run("commit with empty author email returns error", func(t *testing.T) {
		dir := t.TempDir()
		initCmd := exec.Command("git", "init", "-q", "-b", "main")
		initCmd.Dir = dir
		if out, err := initCmd.CombinedOutput(); err != nil {
			t.Fatalf("git init: %v (%s)", err, out)
		}
		treeCmd := exec.Command("git", "mktree")
		treeCmd.Dir = dir
		treeCmd.Stdin = strings.NewReader("")
		treeOut, err := treeCmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git mktree: %v (%s)", err, treeOut)
		}
		commitCmd := exec.Command("git", "commit-tree", strings.TrimSpace(string(treeOut)), "-m", "empty email")
		commitCmd.Dir = dir
		commitCmd.Env = append(commitCmd.Environ(),
			"GIT_AUTHOR_NAME=Nobody",
			"GIT_AUTHOR_EMAIL=",
			"GIT_COMMITTER_NAME=Nobody",
			"GIT_COMMITTER_EMAIL=committer@example.com",
		)
		shaOut, err := commitCmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git commit-tree: %v (%s)", err, shaOut)
		}
		sha := domain.CommitSHA(strings.TrimSpace(string(shaOut)))

		c := &gitrepo.Client{RepoDir: dir}
		if _, err := c.LookupCommit(t.Context(), sha); err == nil {
			t.Fatal("expected error for commit with empty author email")
		}
	})
}
