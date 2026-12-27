// Package ledgertest constructs a real *ledger.Ledger backed by a private,
// controllable Store alongside a behavioral Controller.
package ledgertest

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/dustinheestand/godi-demo/collab/ledger"
	"github.com/dustinheestand/godi-demo/domain"
)

// Controller drives and inspects a real *ledger.Ledger during tests.
type Controller struct {
	store *testStore
}

// New returns a real *ledger.Ledger configured for testing and its Controller.
func New(t testing.TB) (*ledger.Ledger, *Controller) {
	t.Helper()
	ts := &testStore{
		mem:    ledger.NewMemoryStore(),
		seeded: make(map[promoKey]bool),
	}
	return &ledger.Ledger{Store: ts}, &Controller{store: ts}
}

func (c *Controller) SeedAlreadyPromoted(env domain.Environment, id domain.ArtifactID) {
	c.store.mu.Lock()
	c.store.seeded[promoKey{env: env, id: id}] = true
	c.store.mu.Unlock()
}

func (c *Controller) FailCommits(err error) {
	c.store.mu.Lock()
	c.store.commitErr = err
	c.store.mu.Unlock()
}

func (c *Controller) RecordedPromotions() []domain.PromotionReceipt {
	return c.store.mem.List()
}

func (c *Controller) CommitCount() int {
	c.store.mu.Lock()
	defer c.store.mu.Unlock()
	return c.store.commitCount
}

type promoKey struct {
	env domain.Environment
	id  domain.ArtifactID
}

type testStore struct {
	mem *ledger.MemoryStore

	mu          sync.Mutex
	seeded      map[promoKey]bool
	commitErr   error
	commitCount int
}

func (s *testStore) Append(ctx context.Context, in ledger.RecordInput) (domain.PromotionReceipt, error) {
	s.mu.Lock()
	s.commitCount++
	err := s.commitErr
	if err == nil {
		for _, id := range in.ArtifactIDs {
			if s.seeded[promoKey{env: in.Env, id: id}] {
				err = fmt.Errorf("%w: %s -> %s", ledger.ErrAlreadyPromoted, id, in.Env)
				break
			}
		}
	}
	s.mu.Unlock()
	if err != nil {
		return domain.PromotionReceipt{}, err
	}
	return s.mem.Append(ctx, in)
}

func (s *testStore) List() []domain.PromotionReceipt {
	return s.mem.List()
}
