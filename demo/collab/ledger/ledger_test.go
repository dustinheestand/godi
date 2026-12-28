package ledger_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"go.uber.org/fx"
	"go.uber.org/fx/fxtest"

	"github.com/dustinheestand/godi/demo/collab/ledger"
	"github.com/dustinheestand/godi/demo/collab/ledger/ledgertest"
	"github.com/dustinheestand/godi/demo/domain"
)

func TestLedger_persistsJSONLAndReplaysAcrossRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "promotions.jsonl")
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)

	led1, err := ledger.Open(path, os.ReadFile, ledger.AppendLine)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	r1, err := led1.RecordPromotion(t.Context(), ledger.RecordInput{
		Env:         domain.EnvStaging,
		ArtifactIDs: []domain.ArtifactID{"api@v1", "web@v1"},
		PromotedBy:  "alice",
		ApprovedBy:  domain.Caller{Subject: "bot", Team: "release", IsBot: true},
		TicketID:    "REL-1",
		Now:         now,
	})
	if err != nil {
		t.Fatalf("RecordPromotion 1: %v", err)
	}
	want1 := domain.PromotionReceipt{
		PromotionID:   "promo-0001",
		Env:           domain.EnvStaging,
		ArtifactIDs:   []domain.ArtifactID{"api@v1", "web@v1"},
		PromotedBy:    "alice",
		ApprovedBy:    domain.Caller{Subject: "bot", Team: "release", IsBot: true},
		TicketID:      "REL-1",
		RecordedAt:    now,
		LedgerVersion: 1,
	}
	if diff := cmp.Diff(want1, r1); diff != "" {
		t.Fatalf("receipt 1 mismatch (-want +got):\n%s", diff)
	}

	// Append a blank line to verify replay skips empty lines cleanly.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("\n")
	_ = f.Close()

	// Re-open from disk as a simulated restart.
	led2, err := ledger.Open(path, os.ReadFile, ledger.AppendLine)
	if err != nil {
		t.Fatalf("re-open Ledger: %v", err)
	}

	// Duplicate promotion must still conflict after restart.
	_, err = led2.RecordPromotion(t.Context(), ledger.RecordInput{
		Env:         domain.EnvStaging,
		ArtifactIDs: []domain.ArtifactID{"api@v1"},
		Now:         now,
	})
	if !errors.Is(err, ledger.ErrAlreadyPromoted) {
		t.Fatalf("duplicate after restart err = %v, want ErrAlreadyPromoted", err)
	}

	// Next promotion to a different env increments version monotonically.
	r2, err := led2.RecordPromotion(t.Context(), ledger.RecordInput{
		Env:         domain.EnvProd,
		ArtifactIDs: []domain.ArtifactID{"api@v1"},
		PromotedBy:  "alice",
		TicketID:    "REL-2",
		Now:         now.Add(time.Minute),
	})
	if err != nil {
		t.Fatalf("RecordPromotion 2: %v", err)
	}
	if r2.PromotionID != "promo-0002" || r2.LedgerVersion != 2 {
		t.Fatalf("unexpected receipt 2: %+v", r2)
	}
	if diff := cmp.Diff([]domain.PromotionReceipt{r1, r2}, led2.ListPromotions()); diff != "" {
		t.Fatalf("ListPromotions mismatch (-want +got):\n%s", diff)
	}
}

func TestLedgerModule_wiresFromInjectedCollaborators(t *testing.T) {
	ledMod, ctrl := ledgertest.Module(t)
	var led *ledger.Ledger
	app := fxtest.New(t, fx.NopLogger, ledMod, fx.Populate(&led))
	app.RequireStart()
	defer app.RequireStop()

	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	got, err := led.RecordPromotion(t.Context(), ledger.RecordInput{
		Env:         domain.EnvProd,
		ArtifactIDs: []domain.ArtifactID{"api@v1"},
		Now:         now,
	})
	if err != nil {
		t.Fatalf("RecordPromotion: %v", err)
	}
	if diff := cmp.Diff([]domain.PromotionReceipt{got}, ctrl.RecordedPromotions()); diff != "" {
		t.Fatalf("RecordedPromotions mismatch (-want +got):\n%s", diff)
	}
}

func TestLedger_errorPaths(t *testing.T) {
	t.Run("canceled context", func(t *testing.T) {
		led, err := ledger.Open(filepath.Join(t.TempDir(), "promotions.jsonl"), os.ReadFile, ledger.AppendLine)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := led.RecordPromotion(ctx, ledger.RecordInput{}); !errors.Is(err, context.Canceled) {
			t.Fatalf("got err %v, want context.Canceled", err)
		}
	})

	t.Run("open directory as file fails", func(t *testing.T) {
		if _, err := ledger.Open(t.TempDir(), os.ReadFile, ledger.AppendLine); err == nil {
			t.Fatal("expected error opening directory as JSONL file")
		}
	})

	t.Run("corrupt JSONL line fails open", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "corrupt.jsonl")
		if err := os.WriteFile(path, []byte("{not-json\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := ledger.Open(path, os.ReadFile, ledger.AppendLine); err == nil {
			t.Fatal("expected error for corrupt JSONL")
		}
	})

	t.Run("unwritable path fails append without mutating state", func(t *testing.T) {
		missingDirPath := filepath.Join(t.TempDir(), "missing-subdir", "promotions.jsonl")
		led, err := ledger.Open(missingDirPath, os.ReadFile, ledger.AppendLine)
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		if _, err := led.RecordPromotion(t.Context(), ledger.RecordInput{
			Env:         domain.EnvProd,
			ArtifactIDs: []domain.ArtifactID{"api@v1"},
			Now:         time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC),
		}); err == nil {
			t.Fatal("expected append error for missing parent directory")
		}
		if len(led.ListPromotions()) != 0 {
			t.Fatalf("expected 0 committed records after failed append, got %d", len(led.ListPromotions()))
		}
	})

	t.Run("injected WriteLineFunc error propagates cleanly", func(t *testing.T) {
		boom := errors.New("disk full")
		led, err := ledger.Open(filepath.Join(t.TempDir(), "promotions.jsonl"), os.ReadFile, func(string, []byte) error { return boom })
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		if _, err := led.RecordPromotion(t.Context(), ledger.RecordInput{
			Env:         domain.EnvProd,
			ArtifactIDs: []domain.ArtifactID{"api@v1"},
			Now:         time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC),
		}); !errors.Is(err, boom) {
			t.Fatalf("got err %v, want %v", err, boom)
		}
	})

	t.Run("unencodable timestamp fails marshal cleanly", func(t *testing.T) {
		led, err := ledger.Open(filepath.Join(t.TempDir(), "promotions.jsonl"), os.ReadFile, ledger.AppendLine)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := led.RecordPromotion(t.Context(), ledger.RecordInput{
			Env:         domain.EnvProd,
			ArtifactIDs: []domain.ArtifactID{"api@v1"},
			Now:         time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC),
		}); err == nil {
			t.Fatal("expected marshal error for year 10000 timestamp")
		}
	})
}
