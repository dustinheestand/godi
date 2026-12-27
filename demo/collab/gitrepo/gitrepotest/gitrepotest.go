// Package gitrepotest constructs a real *gitrepo.Client backed by a fast
// in-process git CommandRunner alongside a behavioral Controller.
package gitrepotest

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/dustinheestand/godi/demo/collab/gitrepo"
	"github.com/dustinheestand/godi/demo/domain"
)

// Controller seeds commit metadata, injects subprocess failures/delays, and
// counts invocations for a real *gitrepo.Client in tests.
type Controller struct {
	runner *testRunner
}

// New returns a real *gitrepo.Client configured for testing and its Controller.
func New(t testing.TB) (*gitrepo.Client, *Controller) {
	t.Helper()
	r := &testRunner{
		commits: make(map[domain.CommitSHA]domain.CommitRecord),
		counts:  make(map[domain.CommitSHA]int),
	}
	return &gitrepo.Client{RepoDir: "/test/repo", Runner: r}, &Controller{runner: r}
}

func (c *Controller) SeedCommit(rec domain.CommitRecord) {
	c.runner.mu.Lock()
	c.runner.commits[rec.SHA] = rec
	c.runner.mu.Unlock()
}

func (c *Controller) FailLookups(err error) {
	c.runner.mu.Lock()
	c.runner.failErr = err
	c.runner.mu.Unlock()
}

func (c *Controller) SetLookupDelay(d time.Duration) {
	c.runner.mu.Lock()
	c.runner.delay = d
	c.runner.mu.Unlock()
}

func (c *Controller) CommitLookupCount(sha domain.CommitSHA) int {
	c.runner.mu.Lock()
	defer c.runner.mu.Unlock()
	return c.runner.counts[sha]
}

type testRunner struct {
	mu      sync.Mutex
	commits map[domain.CommitSHA]domain.CommitRecord
	counts  map[domain.CommitSHA]int
	failErr error
	delay   time.Duration
}

func (r *testRunner) Run(ctx context.Context, _ string, args ...string) ([]byte, []byte, error) {
	var sha domain.CommitSHA
	if len(args) > 0 {
		sha = domain.CommitSHA(args[len(args)-1])
	}
	r.mu.Lock()
	r.counts[sha]++
	injectErr := r.failErr
	d := r.delay
	rec, ok := r.commits[sha]
	r.mu.Unlock()

	if injectErr != nil {
		return nil, []byte(injectErr.Error()), injectErr
	}
	if d > 0 {
		timer := time.NewTimer(d)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		}
	}
	if !ok {
		return nil, []byte("fatal: bad object " + string(sha)), errors.New("exit status 128")
	}
	return []byte(rec.AuthorEmail + "\n"), nil, nil
}
