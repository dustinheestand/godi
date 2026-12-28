// Package gitrepotest wires gitrepo.Module() (or a real *gitrepo.Client) backed
// by a fast in-process git runner function alongside a behavioral Controller.
package gitrepotest

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"go.uber.org/fx"

	"github.com/dustinheestand/godi/demo/collab/gitrepo"
	"github.com/dustinheestand/godi/demo/domain"
)

// Controller seeds commit metadata, injects subprocess failures/delays, and
// counts invocations for a real *gitrepo.Client in tests.
type Controller struct {
	mu      sync.Mutex
	commits map[domain.CommitSHA]domain.CommitRecord
	counts  map[domain.CommitSHA]int
	failErr error
	delay   time.Duration
}

func newController() *Controller {
	return &Controller{
		commits: make(map[domain.CommitSHA]domain.CommitRecord),
		counts:  make(map[domain.CommitSHA]int),
	}
}

// New returns a real *gitrepo.Client configured for testing and its Controller.
func New(t testing.TB) (*gitrepo.Client, *Controller) {
	t.Helper()
	ctrl := newController()
	return &gitrepo.Client{RepoDir: "/test/repo", Run: ctrl.run}, ctrl
}

// Module wires gitrepo.Module() backed by an in-process RunFunc and returns its Controller.
func Module(t testing.TB) (fx.Option, *Controller) {
	t.Helper()
	ctrl := newController()
	opt := fx.Options(
		gitrepo.Module(),
		fx.Supply(
			gitrepo.Config{RepoDir: "/test/repo"},
			gitrepo.RunFunc(ctrl.run),
		),
	)
	return opt, ctrl
}

func (c *Controller) SeedCommit(rec domain.CommitRecord) {
	c.mu.Lock()
	c.commits[rec.SHA] = rec
	c.mu.Unlock()
}

func (c *Controller) FailLookups(err error) {
	c.mu.Lock()
	c.failErr = err
	c.mu.Unlock()
}

func (c *Controller) SetLookupDelay(d time.Duration) {
	c.mu.Lock()
	c.delay = d
	c.mu.Unlock()
}

func (c *Controller) CommitLookupCount(sha domain.CommitSHA) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.counts[sha]
}

func (c *Controller) run(ctx context.Context, _ string, args ...string) ([]byte, []byte, error) {
	var sha domain.CommitSHA
	if len(args) > 0 {
		sha = domain.CommitSHA(args[len(args)-1])
	}
	c.mu.Lock()
	c.counts[sha]++
	injectErr := c.failErr
	d := c.delay
	rec, ok := c.commits[sha]
	c.mu.Unlock()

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
