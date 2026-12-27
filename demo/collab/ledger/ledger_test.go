package ledger

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/dustinheestand/godi-demo/domain"
)

func TestLedgerRecordAndConflict(t *testing.T) {
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	l := &Ledger{Store: NewMemoryStore()}

	r1, err := l.RecordPromotion(t.Context(), RecordInput{
		Env:         domain.EnvProd,
		ArtifactIDs: []domain.ArtifactID{"api@v1", "web@v1"},
		PromotedBy:  "alice",
		ApprovedBy:  domain.Caller{Subject: "bot"},
		TicketID:    "REL-1",
		Now:         now,
	})
	if err != nil {
		t.Fatalf("RecordPromotion: %v", err)
	}
	wantR1 := domain.PromotionReceipt{
		PromotionID:   "promo-0001",
		Env:           domain.EnvProd,
		ArtifactIDs:   []domain.ArtifactID{"api@v1", "web@v1"},
		PromotedBy:    "alice",
		ApprovedBy:    domain.Caller{Subject: "bot"},
		TicketID:      "REL-1",
		RecordedAt:    now,
		LedgerVersion: 1,
	}
	if diff := cmp.Diff(wantR1, r1); diff != "" {
		t.Fatalf("receipt 1 mismatch (-want +got):\n%s", diff)
	}

	// Duplicate promotion to the same env fails atomically.
	_, err = l.RecordPromotion(t.Context(), RecordInput{
		Env:         domain.EnvProd,
		ArtifactIDs: []domain.ArtifactID{"worker@v1", "api@v1"},
		PromotedBy:  "alice",
		TicketID:    "REL-2",
		Now:         now,
	})
	if !errors.Is(err, ErrAlreadyPromoted) {
		t.Fatalf("got err %v, want ErrAlreadyPromoted", err)
	}
	if diff := cmp.Diff([]domain.PromotionReceipt{wantR1}, l.ListPromotions()); diff != "" {
		t.Fatalf("ListPromotions after conflict mismatch (-want +got):\n%s", diff)
	}

	// Same artifact promoted to a different env succeeds.
	r2, err := l.RecordPromotion(t.Context(), RecordInput{
		Env:         domain.EnvStaging,
		ArtifactIDs: []domain.ArtifactID{"api@v1"},
		PromotedBy:  "alice",
		TicketID:    "REL-3",
		Now:         now,
	})
	if err != nil {
		t.Fatalf("RecordPromotion staging: %v", err)
	}
	wantR2 := domain.PromotionReceipt{
		PromotionID:   "promo-0002",
		Env:           domain.EnvStaging,
		ArtifactIDs:   []domain.ArtifactID{"api@v1"},
		PromotedBy:    "alice",
		TicketID:      "REL-3",
		RecordedAt:    now,
		LedgerVersion: 2,
	}
	if diff := cmp.Diff(wantR2, r2); diff != "" {
		t.Fatalf("receipt 2 mismatch (-want +got):\n%s", diff)
	}

	// Cancelled context is rejected before hitting Store.
	canceledCtx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := l.RecordPromotion(canceledCtx, RecordInput{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("got err %v, want context.Canceled", err)
	}
}
