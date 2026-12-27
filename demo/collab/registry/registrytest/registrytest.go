// Package registrytest constructs a real *registry.Registry backed by a
// private, controllable Store implementation alongside a behavioral Controller.
package registrytest

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/dustinheestand/godi-demo/collab/registry"
	"github.com/dustinheestand/godi-demo/domain"
)

// Controller exposes a domain-level API for driving and observing a real
// *registry.Registry in tests.
type Controller struct {
	store *testStore
}

// New returns a real *registry.Registry configured for testing and its Controller.
func New(t testing.TB) (*registry.Registry, *Controller) {
	t.Helper()
	ts := newTestStore()
	return &registry.Registry{Store: ts}, &Controller{store: ts}
}

func (c *Controller) SeedAuthor(p domain.AuthorProfile)             { c.store.mem.PutAuthor(p) }
func (c *Controller) SeedArtifact(a domain.ArtifactRecord)          { c.store.mem.PutArtifact(a) }
func (c *Controller) SeedVulnReport(d string, r domain.VulnReport)  { c.store.mem.PutVulnReport(d, r) }
func (c *Controller) SeedCommit(rec domain.CommitRecord)                     { c.store.mem.PutCommit(rec) }
func (c *Controller) SeedEmail(email string, h domain.AuthorHandle)          { c.store.mem.PutEmail(email, h) }
func (c *Controller) SeedTicketRoute(id domain.TicketID, e domain.Environment) { c.store.mem.PutTicketRoute(id, e) }

func (c *Controller) FailAuthorLookups(err error)      { c.store.authors.setErr(err) }
func (c *Controller) FailArtifactLookups(err error)    { c.store.artifacts.setErr(err) }
func (c *Controller) FailVulnLookups(err error)        { c.store.vulns.setErr(err) }
func (c *Controller) FailCommitLookups(err error)      { c.store.commits.setErr(err) }
func (c *Controller) FailEmailLookups(err error)       { c.store.emails.setErr(err) }
func (c *Controller) FailTicketRouteLookups(err error) { c.store.ticketRoutes.setErr(err) }

func (c *Controller) SetLookupDelay(d time.Duration) {
	c.store.mu.Lock()
	c.store.delay = d
	c.store.mu.Unlock()
}

func (c *Controller) AuthorLookupCount(h domain.AuthorHandle) int { return c.store.authors.count(h) }
func (c *Controller) ArtifactLookupCount(id domain.ArtifactID) int {
	return c.store.artifacts.count(id)
}
func (c *Controller) VulnLookupCount(digest string) int          { return c.store.vulns.count(digest) }
func (c *Controller) CommitLookupCount(sha domain.CommitSHA) int { return c.store.commits.count(sha) }
func (c *Controller) EmailLookupCount(email string) int          { return c.store.emails.count(email) }
func (c *Controller) TicketRouteLookupCount(id domain.TicketID) int {
	return c.store.ticketRoutes.count(id)
}

type lookupTracker[K comparable] struct {
	mu     sync.Mutex
	err    error
	counts map[K]int
}

func newLookupTracker[K comparable]() *lookupTracker[K] {
	return &lookupTracker[K]{counts: make(map[K]int)}
}

func (t *lookupTracker[K]) setErr(err error) {
	t.mu.Lock()
	t.err = err
	t.mu.Unlock()
}

func (t *lookupTracker[K]) count(k K) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.counts[k]
}

func (t *lookupTracker[K]) begin(k K) error {
	t.mu.Lock()
	t.counts[k]++
	err := t.err
	t.mu.Unlock()
	return err
}

type testStore struct {
	mem *registry.MemoryStore

	mu    sync.Mutex
	delay time.Duration

	authors      *lookupTracker[domain.AuthorHandle]
	artifacts    *lookupTracker[domain.ArtifactID]
	vulns        *lookupTracker[string]
	commits      *lookupTracker[domain.CommitSHA]
	emails       *lookupTracker[string]
	ticketRoutes *lookupTracker[domain.TicketID]
}

func newTestStore() *testStore {
	return &testStore{
		mem:          registry.NewMemoryStore(),
		authors:      newLookupTracker[domain.AuthorHandle](),
		artifacts:    newLookupTracker[domain.ArtifactID](),
		vulns:        newLookupTracker[string](),
		commits:      newLookupTracker[domain.CommitSHA](),
		emails:       newLookupTracker[string](),
		ticketRoutes: newLookupTracker[domain.TicketID](),
	}
}

func (s *testStore) waitDelay(ctx context.Context) error {
	s.mu.Lock()
	d := s.delay
	s.mu.Unlock()
	if d <= 0 {
		return nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func lookup[K comparable, V any](
	ctx context.Context,
	s *testStore,
	tr *lookupTracker[K],
	key K,
	fn func(context.Context, K) (V, error),
) (V, error) {
	var zero V
	if err := tr.begin(key); err != nil {
		return zero, err
	}
	if err := s.waitDelay(ctx); err != nil {
		return zero, err
	}
	return fn(ctx, key)
}

func (s *testStore) GetAuthor(ctx context.Context, handle domain.AuthorHandle) (domain.AuthorProfile, error) {
	return lookup(ctx, s, s.authors, handle, s.mem.GetAuthor)
}

func (s *testStore) GetArtifact(ctx context.Context, id domain.ArtifactID) (domain.ArtifactRecord, error) {
	return lookup(ctx, s, s.artifacts, id, s.mem.GetArtifact)
}

func (s *testStore) GetVulnReport(ctx context.Context, digest string) (domain.VulnReport, error) {
	return lookup(ctx, s, s.vulns, digest, s.mem.GetVulnReport)
}

func (s *testStore) GetCommit(ctx context.Context, sha domain.CommitSHA) (domain.CommitRecord, error) {
	return lookup(ctx, s, s.commits, sha, s.mem.GetCommit)
}

func (s *testStore) GetAuthorByEmail(ctx context.Context, email string) (domain.AuthorHandle, error) {
	return lookup(ctx, s, s.emails, email, s.mem.GetAuthorByEmail)
}

func (s *testStore) GetTicketEnv(ctx context.Context, ticketID domain.TicketID) (domain.Environment, error) {
	return lookup(ctx, s, s.ticketRoutes, ticketID, s.mem.GetTicketEnv)
}
