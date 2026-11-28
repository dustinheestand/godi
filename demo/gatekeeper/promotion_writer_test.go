package gatekeeper

import (
	"errors"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"go.uber.org/fx"

	"github.com/dustinheestand/godi/demo/collab/ledger"
	"github.com/dustinheestand/godi/demo/collab/ledger/ledgertest"
	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/fakesource"
)

type promotionWriterController struct {
	now    time.Time
	nowErr error
	ledger *ledgertest.Controller
}

func setUpPromotionWriter(t *testing.T) (RecordPromotionFunc, *promotionWriterController) {
	t.Helper()
	ledMod, ledCtrl := ledgertest.Module(t)
	ctrl := &promotionWriterController{ledger: ledCtrl}
	sut := buildWithFx[RecordPromotionFunc](t,
		providePromotionWriter(),
		ledMod,
		fx.Supply(fakesource.Ambient(t, &ctrl.now, &ctrl.nowErr)),
	)
	return sut, ctrl
}

var samplePromotionReq = RecordPromotionRequest{
	Env:        domain.EnvProd,
	Artifacts:  []domain.ArtifactID{"api@v1", "web@v1"},
	PromotedBy: "alice",
	ApprovedBy: domain.Caller{Subject: "releng-bot", Team: "release"},
	TicketID:   "REL-1",
}

func TestPromotionWriter_recordsPromotionAndReturnsReceipt(t *testing.T) {
	sut, ctrl := setUpPromotionWriter(t)
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	ctrl.now = now

	got, err := sut(t.Context(), samplePromotionReq)
	if err != nil {
		t.Fatalf("sut: %v", err)
	}
	want := domain.PromotionReceipt{
		PromotionID:   "promo-0001",
		Env:           domain.EnvProd,
		ArtifactIDs:   []domain.ArtifactID{"api@v1", "web@v1"},
		PromotedBy:    "alice",
		ApprovedBy:    domain.Caller{Subject: "releng-bot", Team: "release"},
		TicketID:      "REL-1",
		RecordedAt:    now,
		LedgerVersion: 1,
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("PromotionReceipt mismatch (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]domain.PromotionReceipt{want}, ctrl.ledger.RecordedPromotions()); diff != "" {
		t.Fatalf("RecordedPromotions mismatch (-want +got):\n%s", diff)
	}
}

func TestPromotionWriter_propagatesClockErrorWithoutTouchingLedger(t *testing.T) {
	sut, ctrl := setUpPromotionWriter(t)
	boom := errors.New("clock error")
	ctrl.nowErr = boom

	if _, err := sut(t.Context(), samplePromotionReq); !errors.Is(err, boom) {
		t.Fatalf("got err %v, want %v", err, boom)
	}
	if ctrl.ledger.CommitCount() != 0 {
		t.Fatalf("expected 0 commits on clock error, got %d", ctrl.ledger.CommitCount())
	}
}

func TestPromotionWriter_surfacesDuplicatePromotionConflict(t *testing.T) {
	sut, ctrl := setUpPromotionWriter(t)
	ctrl.ledger.SeedAlreadyPromoted(domain.EnvProd, "api@v1")

	if _, err := sut(t.Context(), samplePromotionReq); !errors.Is(err, ledger.ErrAlreadyPromoted) {
		t.Fatalf("got err %v, want ErrAlreadyPromoted", err)
	}
}

func TestPromotionWriter_propagatesLedgerBackendError(t *testing.T) {
	sut, ctrl := setUpPromotionWriter(t)
	ctrl.ledger.FailCommits()

	_, err := sut(t.Context(), samplePromotionReq)
	if err == nil || errors.Is(err, ledger.ErrAlreadyPromoted) {
		t.Fatalf("got err %v, want non-conflict ledger write error", err)
	}
	if ctrl.ledger.CommitCount() != 0 {
		t.Fatalf("expected 0 commits after write error, got %d", ctrl.ledger.CommitCount())
	}
}
