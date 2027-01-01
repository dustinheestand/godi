package conventional

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/dustinheestand/godi/demo/collab/ledger"
	"github.com/dustinheestand/godi/demo/domain"
)

type fakePromotionLedger struct {
	recorded []ledger.RecordInput
	history  []domain.PromotionReceipt
	err      error
	listCall int
}

func (f *fakePromotionLedger) RecordPromotion(_ context.Context, in ledger.RecordInput) (domain.PromotionReceipt, error) {
	f.recorded = append(f.recorded, in)
	if f.err != nil {
		return domain.PromotionReceipt{}, f.err
	}
	v := int64(len(f.history) + 1)
	receipt := domain.PromotionReceipt{
		PromotionID:   "promo-test",
		Env:           in.Env,
		ArtifactIDs:   in.ArtifactIDs,
		PromotedBy:    in.PromotedBy,
		ApprovedBy:    in.ApprovedBy,
		TicketID:      in.TicketID,
		RecordedAt:    in.Now,
		LedgerVersion: v,
	}
	f.history = append(f.history, receipt)
	return receipt, nil
}

func (f *fakePromotionLedger) ListPromotions() []domain.PromotionReceipt {
	f.listCall++
	return f.history
}

func TestBuildPromotionAudit_pureBehavior(t *testing.T) {
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	freeze := domain.FreezeWindow{
		Start:  now.Add(-time.Hour),
		End:    now.Add(time.Hour),
		Reason: "holiday freeze",
	}

	t.Run("counts matching env promotions and maps artifact provenance", func(t *testing.T) {
		receipt := domain.PromotionReceipt{
			PromotionID:   "promo-0003",
			Env:           domain.EnvProd,
			ArtifactIDs:   []domain.ArtifactID{"api@v1", "worker@v1"},
			PromotedBy:    "alice",
			TicketID:      "REL-42",
			RecordedAt:    now,
			LedgerVersion: 3,
		}
		got := BuildPromotionAudit(PromotionAuditInput{
			Receipt:       receipt,
			InitiatorRisk: 10,
			Freeze:        freeze,
			Artifacts: []domain.ArtifactRecord{
				{ID: "api@v1", Digest: "sha256:api", CommitSHA: "aaa", BuiltBy: "alice"},
				{ID: "worker@v1", Digest: "sha256:worker", CommitSHA: "bbb", BuiltBy: "bob"},
			},
			Promotions: []domain.PromotionReceipt{
				{Env: domain.EnvStaging},
				{Env: domain.EnvProd},
				{Env: domain.EnvProd},
			},
		})
		want := domain.PromotionAudit{
			PromotionID:       "promo-0003",
			LedgerVersion:     3,
			TicketID:          "REL-42",
			TargetEnv:         domain.EnvProd,
			Initiator:         "alice",
			InitiatorRisk:     10,
			EmergencyOverride: true,
			EnvPromotionCount: 2,
			Artifacts: []domain.PromotedArtifactAudit{
				{ArtifactID: "api@v1", Digest: "sha256:api", CommitSHA: "aaa", BuiltBy: "alice"},
				{ArtifactID: "worker@v1", Digest: "sha256:worker", CommitSHA: "bbb", BuiltBy: "bob"},
			},
		}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Fatalf("audit mismatch (-want +got):\n%s", diff)
		}
	})

	t.Run("emergency override boundaries", func(t *testing.T) {
		cases := []struct {
			name   string
			env    domain.Environment
			freeze domain.FreezeWindow
			at     time.Time
			want   bool
		}{
			{"prod at freeze start", domain.EnvProd, freeze, freeze.Start, true},
			{"prod inside freeze", domain.EnvProd, freeze, now, true},
			{"prod at freeze end", domain.EnvProd, freeze, freeze.End, false},
			{"prod before freeze", domain.EnvProd, freeze, freeze.Start.Add(-time.Second), false},
			{"prod with zero freeze", domain.EnvProd, domain.FreezeWindow{}, now, false},
			{"staging during freeze", domain.EnvStaging, freeze, now, false},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				got := BuildPromotionAudit(PromotionAuditInput{
					Receipt: domain.PromotionReceipt{Env: tc.env, RecordedAt: tc.at},
					Freeze:  tc.freeze,
				})
				if got.EmergencyOverride != tc.want {
					t.Fatalf("EmergencyOverride = %v, want %v", got.EmergencyOverride, tc.want)
				}
			})
		}
	})
}

func TestPromoter_Commit(t *testing.T) {
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)

	t.Run("records promotion and computes post-write audit", func(t *testing.T) {
		led := &fakePromotionLedger{
			history: []domain.PromotionReceipt{{Env: domain.EnvProd}},
		}
		promoter := NewPromoter(led, func() time.Time { return now })

		receipt, audit, err := promoter.Commit(context.Background(), PromotionCommitInput{
			Decision: domain.GateDecision{
				Allowed:     true,
				TargetEnv:   domain.EnvProd,
				Initiator:   "alice",
				RequestedBy: domain.Caller{Subject: "sre", Team: "oncall"},
			},
			TicketID: "REL-9",
			Risk:     0,
			Freeze:   domain.FreezeWindow{Start: now.Add(-time.Hour), End: now.Add(time.Hour)},
			Artifacts: []domain.ArtifactRecord{
				{ID: "api@v1", Digest: "sha256:api", CommitSHA: "abc", BuiltBy: "alice"},
			},
		})
		if err != nil {
			t.Fatalf("Commit: %v", err)
		}
		if len(led.recorded) != 1 {
			t.Fatalf("expected 1 ledger write, got %d", len(led.recorded))
		}
		wantInput := ledger.RecordInput{
			Env:         domain.EnvProd,
			ArtifactIDs: []domain.ArtifactID{"api@v1"},
			PromotedBy:  "alice",
			ApprovedBy:  domain.Caller{Subject: "sre", Team: "oncall"},
			TicketID:    "REL-9",
			Now:         now,
		}
		if diff := cmp.Diff(wantInput, led.recorded[0]); diff != "" {
			t.Fatalf("RecordInput mismatch (-want +got):\n%s", diff)
		}
		if receipt.LedgerVersion != 2 || audit.EnvPromotionCount != 2 || !audit.EmergencyOverride {
			t.Fatalf("unexpected receipt=%+v audit=%+v", receipt, audit)
		}
	})

	t.Run("propagates ledger error without listing promotions", func(t *testing.T) {
		led := &fakePromotionLedger{err: ledger.ErrAlreadyPromoted}
		promoter := NewPromoter(led, func() time.Time { return now })

		if _, _, err := promoter.Commit(context.Background(), PromotionCommitInput{
			Decision:  domain.GateDecision{TargetEnv: domain.EnvProd},
			Artifacts: []domain.ArtifactRecord{{ID: "api@v1"}},
		}); !errors.Is(err, ledger.ErrAlreadyPromoted) {
			t.Fatalf("err = %v, want ErrAlreadyPromoted", err)
		}
		if led.listCall != 0 {
			t.Fatalf("expected 0 ListPromotions calls on error, got %d", led.listCall)
		}
	})
}
