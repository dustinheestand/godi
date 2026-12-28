// Package ledgertest constructs a real *ledger.Ledger backed by a JSONL file
// in t.TempDir() alongside a behavioral Controller.
package ledgertest

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/dustinheestand/godi/demo/collab/ledger"
	"github.com/dustinheestand/godi/demo/domain"
)

// Controller drives and inspects a real file-backed *ledger.Ledger during tests.
type Controller struct {
	t      testing.TB
	ledger *ledger.Ledger

	mu          sync.Mutex
	commitErr   error
	commitCount int
}

// New returns a real *ledger.Ledger backed by promotions.jsonl inside
// t.TempDir() and its behavioral Controller.
func New(t testing.TB) (*ledger.Ledger, *Controller) {
	t.Helper()
	led, err := ledger.Open(filepath.Join(t.TempDir(), "promotions.jsonl"))
	if err != nil {
		t.Fatalf("ledgertest.New: %v", err)
	}
	ctrl := &Controller{t: t, ledger: led}
	led.WriteLine = ctrl.writeLine
	return led, ctrl
}

func (c *Controller) SeedAlreadyPromoted(env domain.Environment, id domain.ArtifactID) {
	c.t.Helper()
	if _, err := c.ledger.RecordPromotion(context.Background(), ledger.RecordInput{
		Env:         env,
		ArtifactIDs: []domain.ArtifactID{id},
		Now:         time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
	}); err != nil {
		c.t.Fatalf("ledgertest.SeedAlreadyPromoted: %v", err)
	}
}

func (c *Controller) FailCommits(err error) {
	c.mu.Lock()
	c.commitErr = err
	c.mu.Unlock()
}

func (c *Controller) RecordedPromotions() []domain.PromotionReceipt {
	return c.ledger.ListPromotions()
}

func (c *Controller) CommitCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.commitCount
}

func (c *Controller) writeLine(path string, line []byte) error {
	c.mu.Lock()
	c.commitCount++
	err := c.commitErr
	c.mu.Unlock()
	if err != nil {
		return err
	}
	return ledger.AppendLine(path, line)
}
