// Package ledgertest wires ledger.Module() (or a real *ledger.Ledger) backed by
// a JSONL file in t.TempDir() alongside a behavioral Controller.
package ledgertest

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"go.uber.org/fx"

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
	ctrl := &Controller{t: t}
	led, err := ledger.Open(filepath.Join(t.TempDir(), "promotions.jsonl"), os.ReadFile, ctrl.writeLine)
	if err != nil {
		t.Fatalf("ledgertest.New: %v", err)
	}
	ctrl.ledger = led
	return led, ctrl
}

// Module wires ledger.Module() backed by promotions.jsonl in t.TempDir() and
// returns its behavioral Controller.
func Module(t testing.TB) (fx.Option, *Controller) {
	t.Helper()
	ctrl := &Controller{t: t}
	opt := fx.Options(
		ledger.Module(),
		fx.Supply(
			ledger.Config{Path: filepath.Join(t.TempDir(), "promotions.jsonl")},
			ledger.ReadFileFunc(os.ReadFile),
			ledger.WriteLineFunc(ctrl.writeLine),
		),
		fx.Invoke(func(l *ledger.Ledger) { ctrl.ledger = l }),
	)
	return opt, ctrl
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
