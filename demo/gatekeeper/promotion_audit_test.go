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
	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
)

type promotionAuditController struct {
	risk      domain.AuthorRiskScore
	riskErr   error
	freeze    domain.FreezeWindow
	freezeErr error
	artifacts []fakesource.Entry[ArtifactEntityScope, domain.ArtifactRecord]
	ledger    *ledgertest.Controller
	rawLedger *ledger.Ledger
}

func setUpPromotionAudit(
	t *testing.T,
	preToken GateScope,
	extraOpts ...fx.Option,
) (source.Source[PromotedScope, domain.PromotionAudit], *promotionAuditController) {
	t.Helper()
	ctrl := &promotionAuditController{}
	ledMod, ledCtrl := ledgertest.Module(t)
	ctrl.ledger = ledCtrl
	var rawLedger *ledger.Ledger
	opts := []fx.Option{
		providePromotionAudit(),
		ledMod,
		fx.Supply(
			fakesource.Producing[AuthorScope](t, preToken, &ctrl.risk, &ctrl.riskErr),
			fakesource.Producing[GateScope](t, preToken, &ctrl.freeze, &ctrl.freezeErr),
			fakesource.ProducingEntries(t, &ctrl.artifacts),
		),
		fx.Populate(&rawLedger),
	}
	opts = append(opts, extraOpts...)
	sut := buildWithFx[source.Source[PromotedScope, domain.PromotionAudit]](t, opts...)
	ctrl.rawLedger = rawLedger
	return sut, ctrl
}

func TestPromotionAuditSource_buildsAuditWithPostCommitLedgerCount(t *testing.T) {
	preToken := opaqueGateScope{}
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	sut, ctrl := setUpPromotionAudit(t, preToken)

	// Record one staging promotion and two prod promotions in the real temp ledger.
	if _, err := ctrl.rawLedger.RecordPromotion(t.Context(), ledger.RecordInput{
		Env: domain.EnvStaging, ArtifactIDs: []domain.ArtifactID{"api@v0"},
		PromotedBy: "alice", TicketID: "REL-0", Now: now.Add(-2 * time.Hour),
	}); err != nil {
		t.Fatalf("seed staging: %v", err)
	}
	if _, err := ctrl.rawLedger.RecordPromotion(t.Context(), ledger.RecordInput{
		Env: domain.EnvProd, ArtifactIDs: []domain.ArtifactID{"api@v0"},
		PromotedBy: "alice", TicketID: "REL-1", Now: now.Add(-1 * time.Hour),
	}); err != nil {
		t.Fatalf("seed prod 1: %v", err)
	}
	receipt, err := ctrl.rawLedger.RecordPromotion(t.Context(), ledger.RecordInput{
		Env: domain.EnvProd, ArtifactIDs: []domain.ArtifactID{"api@v1", "web@v1"},
		PromotedBy: "alice", TicketID: "REL-2", Now: now,
	})
	if err != nil {
		t.Fatalf("seed prod 2: %v", err)
	}

	ctrl.risk = 10
	ctrl.artifacts = []fakesource.Entry[ArtifactEntityScope, domain.ArtifactRecord]{
		{
			Scope: ArtifactEntityScope{ID: "api@v1"},
			Value: domain.ArtifactRecord{ID: "api@v1", Digest: "sha256:api", CommitSHA: "aaa111", BuiltBy: "alice"},
		},
		{
			Scope: ArtifactEntityScope{ID: "web@v1"},
			Value: domain.ArtifactRecord{ID: "web@v1", Digest: "sha256:web", CommitSHA: "bbb222", BuiltBy: "bob"},
		},
	}

	post := PromotedScope{Pre: preToken, Receipt: receipt}
	ctx := scope.EnterKeyed[ArtifactEntityScope](t.Context())
	ctx = scope.Enter(ctx, post)

	got, err := sut(ctx, post)
	if err != nil {
		t.Fatalf("sut: %v", err)
	}
	want := domain.PromotionAudit{
		PromotionID:       "promo-0003",
		LedgerVersion:     3,
		TicketID:          "REL-2",
		TargetEnv:         domain.EnvProd,
		Initiator:         "alice",
		InitiatorRisk:     10,
		EmergencyOverride: false,
		EnvPromotionCount: 2,
		Artifacts: []domain.PromotedArtifactAudit{
			{ArtifactID: "api@v1", Digest: "sha256:api", CommitSHA: "aaa111", BuiltBy: "alice"},
			{ArtifactID: "web@v1", Digest: "sha256:web", CommitSHA: "bbb222", BuiltBy: "bob"},
		},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("PromotionAudit mismatch (-want +got):\n%s", diff)
	}
}

func TestPromotionAuditSource_emergencyOverrideDetection(t *testing.T) {
	preToken := opaqueGateScope{}
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	activeWindow := domain.FreezeWindow{
		Start:  now.Add(-1 * time.Hour),
		End:    now.Add(2 * time.Hour),
		Reason: "holiday freeze",
	}
	cases := []struct {
		name         string
		env          domain.Environment
		freeze       domain.FreezeWindow
		recordedAt   time.Time
		wantOverride bool
	}{
		{
			name:         "prod within active freeze window",
			env:          domain.EnvProd,
			freeze:       activeWindow,
			recordedAt:   now,
			wantOverride: true,
		},
		{
			name:         "prod at exact window start",
			env:          domain.EnvProd,
			freeze:       activeWindow,
			recordedAt:   activeWindow.Start,
			wantOverride: true,
		},
		{
			name:         "prod at exact window end is outside",
			env:          domain.EnvProd,
			freeze:       activeWindow,
			recordedAt:   activeWindow.End,
			wantOverride: false,
		},
		{
			name:         "staging during active freeze is not override",
			env:          domain.EnvStaging,
			freeze:       activeWindow,
			recordedAt:   now,
			wantOverride: false,
		},
		{
			name:         "prod with no freeze window",
			env:          domain.EnvProd,
			freeze:       domain.FreezeWindow{},
			recordedAt:   now,
			wantOverride: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sut, ctrl := setUpPromotionAudit(t, preToken)
			ctrl.freeze = tc.freeze
			ctrl.artifacts = []fakesource.Entry[ArtifactEntityScope, domain.ArtifactRecord]{
				{Scope: ArtifactEntityScope{ID: "api@v1"}, Value: domain.ArtifactRecord{ID: "api@v1"}},
			}
			receipt := domain.PromotionReceipt{
				PromotionID:   "promo-0001",
				Env:           tc.env,
				ArtifactIDs:   []domain.ArtifactID{"api@v1"},
				PromotedBy:    "alice",
				TicketID:      "REL-1",
				RecordedAt:    tc.recordedAt,
				LedgerVersion: 1,
			}
			post := PromotedScope{Pre: preToken, Receipt: receipt}
			ctx := scope.EnterKeyed[ArtifactEntityScope](t.Context())
			ctx = scope.Enter(ctx, post)

			got, err := sut(ctx, post)
			if err != nil {
				t.Fatalf("sut: %v", err)
			}
			if got.EmergencyOverride != tc.wantOverride {
				t.Fatalf("EmergencyOverride = %t, want %t", got.EmergencyOverride, tc.wantOverride)
			}
		})
	}
}

func TestPromotionAuditSource_propagatesUpstreamErrors(t *testing.T) {
	preToken := opaqueGateScope{}
	boom := errors.New("boom")
	receipt := domain.PromotionReceipt{
		PromotionID: "promo-0001",
		Env:         domain.EnvProd,
		ArtifactIDs: []domain.ArtifactID{"api@v1"},
	}
	cases := []struct {
		name        string
		riskErr     error
		freezeErr   error
		artifactErr error
		wantErr     error
	}{
		{name: "risk", riskErr: boom, wantErr: boom},
		{name: "freeze", freezeErr: boom, wantErr: boom},
		{name: "artifact", artifactErr: boom, wantErr: boom},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sut, ctrl := setUpPromotionAudit(t, preToken)
			ctrl.riskErr = tc.riskErr
			ctrl.freezeErr = tc.freezeErr
			ctrl.artifacts = []fakesource.Entry[ArtifactEntityScope, domain.ArtifactRecord]{
				{Scope: ArtifactEntityScope{ID: "api@v1"}, Err: tc.artifactErr},
			}
			post := PromotedScope{Pre: preToken, Receipt: receipt}
			ctx := scope.EnterKeyed[ArtifactEntityScope](t.Context())
			ctx = scope.Enter(ctx, post)

			if _, err := sut(ctx, post); !errors.Is(err, tc.wantErr) {
				t.Fatalf("got err %v, want %v", err, tc.wantErr)
			}
		})
	}
}

func TestPromotionAuditSource_propagatesReceiptError(t *testing.T) {
	preToken := opaqueGateScope{}
	boom := errors.New("receipt unavailable")
	sut, _ := setUpPromotionAudit(t, preToken,
		fx.Replace(source.ConstErr[PromotedScope, domain.PromotionReceipt](boom)),
	)
	post := PromotedScope{Pre: preToken}
	ctx := scope.Enter(t.Context(), post)

	if _, err := sut(ctx, post); !errors.Is(err, boom) {
		t.Fatalf("got err %v, want %v", err, boom)
	}
}
