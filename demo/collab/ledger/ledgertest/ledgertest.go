// Package ledgertest wires ledger.Module() (or a real *ledger.Ledger) backed by
// a JSONL file in t.TempDir() alongside a behavioral Controller.
package ledgertest

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"go.uber.org/fx"

	"github.com/dustinheestand/godi/demo/collab/ledger"
	"github.com/dustinheestand/godi/demo/domain"
)

// Controller drives and inspects a real file-backed *ledger.Ledger during tests.
type Controller struct {
	t      testing.TB
	path   string
	ledger *ledger.Ledger
}

// New returns a real *ledger.Ledger backed by promotions.jsonl inside
// t.TempDir() and its behavioral Controller.
func New(t testing.TB) (*ledger.Ledger, *Controller) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "promotions.jsonl")
	led, err := ledger.Open(path)
	if err != nil {
		t.Fatalf("ledgertest.New: %v", err)
	}
	return led, &Controller{t: t, path: path, ledger: led}
}

// Module wires ledger.Module() backed by promotions.jsonl in t.TempDir() and
// returns its behavioral Controller.
func Module(t testing.TB) (fx.Option, *Controller) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "promotions.jsonl")
	ctrl := &Controller{t: t, path: path}
	opt := fx.Options(
		ledger.Module(),
		fx.Supply(ledger.Config{Path: path}),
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

// FailCommits induces a real OS write failure by replacing the ledger file path
// with a directory so subsequent append attempts fail with EISDIR.
func (c *Controller) FailCommits() {
	c.t.Helper()
	if err := os.Remove(c.path); err != nil && !errors.Is(err, os.ErrNotExist) {
		c.t.Fatalf("ledgertest.FailCommits remove: %v", err)
	}
	if err := os.Mkdir(c.path, 0o755); err != nil {
		c.t.Fatalf("ledgertest.FailCommits mkdir: %v", err)
	}
}

func (c *Controller) RecordedPromotions() []domain.PromotionReceipt {
	return c.ledger.ListPromotions()
}

func (c *Controller) CommitCount() int {
	return len(c.ledger.ListPromotions())
}
