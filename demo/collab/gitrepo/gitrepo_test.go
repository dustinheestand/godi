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

func stubRun(stdout, stderr string, err error) gitrepo.RunFunc {
	return func(context.Context, string, ...string) ([]byte, []byte, error) {
		return []byte(stdout), []byte(stderr), err
	}
}

func initRealGitRepo(t *testing.T) (string, domain.CommitSHA) {
	t.Helper()
	dir := t.TempDir()

	initCmd := exec.Command("git", "init", "-q", "-b", "main")
	initCmd.Dir = dir
	if out, err := initCmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v (%s)", err, out)
	}

	commitCmd := exec.Command("git", "-c", "commit.gpgsign=false", "commit", "--allow-empty", "-q", "-m", "seed commit")
	commitCmd.Dir = dir
	commitCmd.Env = append(commitCmd.Environ(),
		"GIT_AUTHOR_NAME=Alice",
		"GIT_AUTHOR_EMAIL=alice@example.com",
		"GIT_AUTHOR_DATE=2026-11-28T12:00:00Z",
		"GIT_COMMITTER_NAME=Alice",
		"GIT_COMMITTER_EMAIL=alice@example.com",
		"GIT_COMMITTER_DATE=2026-11-28T12:00:00Z",
	)
	if out, err := commitCmd.CombinedOutput(); err != nil {
		t.Fatalf("git commit: %v (%s)", err, out)
	}

	revCmd := exec.Command("git", "rev-parse", "HEAD")
	revCmd.Dir = dir
	out, err := revCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git rev-parse: %v (%s)", err, out)
	}
	return dir, domain.CommitSHA(strings.TrimSpace(string(out)))
}

func TestClient_realGitSubprocessResolvesAuthorEmail(t *testing.T) {
	dir, sha := initRealGitRepo(t)
	c := &gitrepo.Client{RepoDir: dir, Run: gitrepo.ExecGit}

	got, err := c.LookupCommit(t.Context(), sha)
	if err != nil {
		t.Fatalf("LookupCommit: %v", err)
	}
	want := domain.CommitRecord{SHA: sha, AuthorEmail: "alice@example.com"}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("CommitRecord mismatch (-want +got):\n%s", diff)
	}
}

func TestClient_realGitUnknownRevisionMapsToErrNotFound(t *testing.T) {
	dir, _ := initRealGitRepo(t)
	c := &gitrepo.Client{RepoDir: dir, Run: gitrepo.ExecGit}

	if _, err := c.LookupCommit(t.Context(), "0000000000000000000000000000000000000000"); !errors.Is(err, gitrepo.ErrNotFound) || !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("got err %v, want ErrNotFound", err)
	}
}

func TestGitRepoModule_wiresFromInjectedCollaborators(t *testing.T) {
	repoMod, ctrl := gitrepotest.Module(t)
	var c *gitrepo.Client
	app := fxtest.New(t, fx.NopLogger, repoMod, fx.Populate(&c))
	app.RequireStart()
	defer app.RequireStop()

	want := domain.CommitRecord{SHA: "cafe123", AuthorEmail: "alice@example.com"}
	ctrl.SeedCommit(want)
	got, err := c.LookupCommit(t.Context(), "cafe123")
	if err != nil {
		t.Fatalf("LookupCommit: %v", err)
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("CommitRecord mismatch (-want +got):\n%s", diff)
	}
}

func TestClient_handlesInvalidSHACanceledContextAndSubprocessErrors(t *testing.T) {
	t.Run("flag-like or empty SHA rejected", func(t *testing.T) {
		c := &gitrepo.Client{Run: stubRun("", "", nil)}
		for _, bad := range []domain.CommitSHA{"", "--version"} {
			if _, err := c.LookupCommit(t.Context(), bad); !errors.Is(err, gitrepo.ErrNotFound) {
				t.Fatalf("SHA %q err = %v, want ErrNotFound", bad, err)
			}
		}
	})

	t.Run("canceled context before start", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		c := &gitrepo.Client{Run: stubRun("", "", nil)}
		if _, err := c.LookupCommit(ctx, "deadbeef"); !errors.Is(err, context.Canceled) {
			t.Fatalf("got err %v, want context.Canceled", err)
		}
	})

	t.Run("context canceled during run", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		c := &gitrepo.Client{Run: func(_ context.Context, _ string, _ ...string) ([]byte, []byte, error) {
			cancel()
			return nil, nil, errors.New("signal: killed")
		}}
		if _, err := c.LookupCommit(ctx, "deadbeef"); !errors.Is(err, context.Canceled) {
			t.Fatalf("got err %v, want context.Canceled", err)
		}
	})

	t.Run("unexpected git error", func(t *testing.T) {
		boom := errors.New("exit status 128")
		c := &gitrepo.Client{Run: stubRun("", "fatal: not a git repository", boom)}
		if _, err := c.LookupCommit(t.Context(), "deadbeef"); !errors.Is(err, boom) {
			t.Fatalf("got err %v, want %v", err, boom)
		}
	})

	t.Run("empty author email output", func(t *testing.T) {
		c := &gitrepo.Client{Run: stubRun("  \n", "", nil)}
		if _, err := c.LookupCommit(t.Context(), "deadbeef"); err == nil {
			t.Fatal("expected error for empty author email")
		}
	})
}
