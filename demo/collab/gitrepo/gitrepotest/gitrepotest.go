// Package gitrepotest wires gitrepo.Module() (or a real *gitrepo.Client) backed
// by a real `git init` repository inside t.TempDir() alongside a behavioral
// Controller.
package gitrepotest

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"go.uber.org/fx"

	"github.com/dustinheestand/godi/demo/collab/gitrepo"
	"github.com/dustinheestand/godi/demo/domain"
)

// Controller seeds real git commits and induces repository failures against a
// real *gitrepo.Client in tests.
type Controller struct {
	t   testing.TB
	dir string

	mu  sync.Mutex
	seq int
}

func initRepo(t testing.TB) string {
	t.Helper()
	dir := t.TempDir()
	cmd := exec.Command("git", "init", "-q", "-b", "main")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("gitrepotest git init: %v (%s)", err, out)
	}
	return dir
}

// New returns a real *gitrepo.Client backed by a temporary git repository and
// its behavioral Controller.
func New(t testing.TB) (*gitrepo.Client, *Controller) {
	t.Helper()
	dir := initRepo(t)
	return &gitrepo.Client{RepoDir: dir}, &Controller{t: t, dir: dir}
}

// Module wires gitrepo.Module() backed by a temporary git repository and
// returns its behavioral Controller.
func Module(t testing.TB) (fx.Option, *Controller) {
	t.Helper()
	dir := initRepo(t)
	ctrl := &Controller{t: t, dir: dir}
	opt := fx.Options(
		gitrepo.Module(),
		fx.Supply(gitrepo.Config{RepoDir: dir}),
	)
	return opt, ctrl
}

// SeedCommit creates a real empty commit authored by authorEmail and returns
// its full 40-character SHA.
func (c *Controller) SeedCommit(authorEmail string) domain.CommitSHA {
	c.t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.seq++

	commitCmd := exec.Command("git", "-c", "commit.gpgsign=false", "commit", "--allow-empty", "-q", "-m", fmt.Sprintf("seed commit %d", c.seq))
	commitCmd.Dir = c.dir
	commitCmd.Env = append(commitCmd.Environ(),
		"GIT_AUTHOR_NAME=Release Author",
		"GIT_AUTHOR_EMAIL="+authorEmail,
		"GIT_COMMITTER_NAME=Release Author",
		"GIT_COMMITTER_EMAIL="+authorEmail,
	)
	if out, err := commitCmd.CombinedOutput(); err != nil {
		c.t.Fatalf("gitrepotest SeedCommit: %v (%s)", err, out)
	}

	revCmd := exec.Command("git", "rev-parse", "HEAD")
	revCmd.Dir = c.dir
	out, err := revCmd.CombinedOutput()
	if err != nil {
		c.t.Fatalf("gitrepotest rev-parse: %v (%s)", err, out)
	}
	return domain.CommitSHA(strings.TrimSpace(string(out)))
}

// FailLookups breaks the temporary git repository so subsequent `git show`
// invocations fail with a real non-NotFound git error.
func (c *Controller) FailLookups() {
	c.t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := os.Rename(filepath.Join(c.dir, ".git"), filepath.Join(c.dir, ".git.disabled")); err != nil {
		c.t.Fatalf("gitrepotest FailLookups: %v", err)
	}
}
