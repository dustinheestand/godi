package gatekeeper

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"go.uber.org/fx"
	"go.uber.org/fx/fxtest"

	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
	"github.com/dustinheestand/godi-demo/collab/auth"
	"github.com/dustinheestand/godi-demo/collab/clock"
	"github.com/dustinheestand/godi-demo/collab/clock/clocktest"
	"github.com/dustinheestand/godi-demo/collab/ledger"
	"github.com/dustinheestand/godi-demo/collab/ledger/ledgertest"
	"github.com/dustinheestand/godi-demo/collab/registry/registrytest"
	"github.com/dustinheestand/godi-demo/domain"
)

type noSnapshotPluginModule struct {
	fx.In
	Artifact source.Source[ArtifactScope, domain.ArtifactRecord]
}

func (m noSnapshotPluginModule) produce(ctx context.Context, s ArtifactScope) (domain.PolicyVerdict, error) {
	art, err := m.Artifact(ctx, s)
	if err != nil {
		return domain.PolicyVerdict{}, err
	}
	if strings.Contains(string(art.ID), "snapshot") {
		return domain.PolicyVerdict{
			Policy: "no-snapshots",
			Passed: false,
			Reason: "snapshot artifacts cannot be promoted",
		}, nil
	}
	return domain.PolicyVerdict{Policy: "no-snapshots", Passed: true, Reason: "release artifact"}, nil
}

func customNoSnapshotPlugin() fx.Option {
	return ProvideArtifactPolicy(noSnapshotPluginModule.produce, scope.WithName("plugin.no-snapshots"))
}

func TestIntegration_FlatFxReplaceAndMultiInstancePlugins(t *testing.T) {
	baseTime := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	reg, regCtrl := registrytest.New(t)
	led, ledCtrl := ledgertest.New(t)
	clk, _ := clocktest.New(t, baseTime)

	var promote *PromoteHandler
	app := fxtest.New(t,
		fx.NopLogger,
		fx.Supply(reg, led, clk, FreshnessConfig{MaxProdAge: 24 * time.Hour}),
		auth.Module(),
		clock.Module(),
		ServiceModule(),
		customNoSnapshotPlugin(),
		fx.Replace(source.Const[AuthorScope](domain.AuthorRiskScore(0))),
		fx.Populate(&promote),
	)
	app.RequireStart()
	defer app.RequireStop()

	regCtrl.SeedArtifact(domain.ArtifactRecord{
		ID:        "api@v2",
		Digest:    "sha256:aaa",
		CommitSHA: "abc1234",
		Signed:    true,
		CreatedAt: baseTime.Add(-1 * time.Hour),
	})
	regCtrl.SeedVulnReport("sha256:aaa", domain.VulnReport{ArtifactID: "api@v2", High: 1})

	caller := domain.Caller{Subject: "release-bot", Team: "releng", IsBot: true}
	ctx := auth.WithCaller(t.Context(), caller)

	got, err := promote.Handle(ctx, domain.PromoteRequest{
		Release: domain.ReleaseEnvelope{
			Metadata: domain.ReleaseMeta{Initiator: "alice", TicketID: "REL-501"},
			Bundle:   domain.ArtifactBundle{Refs: []domain.ArtifactID{"api@v2"}},
		},
		Destination: domain.TargetDestination{Env: domain.EnvProd},
	})
	if err != nil {
		t.Fatalf("Promote.Handle: %v", err)
	}
	wantReceipt := domain.PromotionReceipt{
		PromotionID:   "promo-0001",
		Env:           domain.EnvProd,
		ArtifactIDs:   []domain.ArtifactID{"api@v2"},
		PromotedBy:    "alice",
		ApprovedBy:    caller,
		TicketID:      "REL-501",
		RecordedAt:    baseTime,
		LedgerVersion: 1,
	}
	want := domain.PromoteResponse{
		Decision: domain.GateDecision{
			Allowed:        true,
			TargetEnv:      domain.EnvProd,
			Initiator:      "alice",
			InitiatorTrust: domain.TrustMaintainer,
			RequestedBy:    caller,
			Assessments: []domain.ArtifactAssessment{
				{ArtifactID: "api@v2", Digest: "sha256:aaa", Allowed: true},
			},
		},
		Receipt: &wantReceipt,
	}
	if diff := cmp.Diff(want, got, ignoreVerdicts); diff != "" {
		t.Fatalf("PromoteResponse mismatch (-want +got):\n%s", diff)
	}
	if regCtrl.AuthorLookupCount("alice") != 0 {
		t.Fatalf("expected 0 author lookups when AuthorRiskScore overridden, got %d", regCtrl.AuthorLookupCount("alice"))
	}
	if diff := cmp.Diff([]domain.PromotionReceipt{wantReceipt}, ledCtrl.RecordedPromotions()); diff != "" {
		t.Fatalf("RecordedPromotions mismatch (-want +got):\n%s", diff)
	}

	// Verify both instances of multi-instance ProvideRegexPolicy fire independently.
	regCtrl.SeedArtifact(domain.ArtifactRecord{
		ID:        "api@v3-dev",
		Digest:    "sha256:wip",
		CommitSHA: "wip-999",
		Signed:    true,
		CreatedAt: baseTime.Add(-1 * time.Hour),
	})
	regCtrl.SeedVulnReport("sha256:wip", domain.VulnReport{ArtifactID: "api@v3-dev"})

	gotWip, err := promote.Handle(ctx, domain.PromoteRequest{
		Release: domain.ReleaseEnvelope{
			Metadata: domain.ReleaseMeta{Initiator: "alice", TicketID: "REL-502"},
			Bundle:   domain.ArtifactBundle{Refs: []domain.ArtifactID{"api@v3-dev"}},
		},
		Destination: domain.TargetDestination{Env: domain.EnvProd},
	})
	if err != nil {
		t.Fatal(err)
	}
	wantWip := domain.PromoteResponse{
		Decision: domain.GateDecision{
			Allowed:        false,
			TargetEnv:      domain.EnvProd,
			Initiator:      "alice",
			InitiatorTrust: domain.TrustMaintainer,
			RequestedBy:    caller,
			Assessments: []domain.ArtifactAssessment{
				{ArtifactID: "api@v3-dev", Digest: "sha256:wip", Allowed: false},
			},
			BlockingReasons: []string{
				"api@v3-dev [no-dev-artifacts]: dev-tagged artifacts cannot be promoted",
				"api@v3-dev [no-wip-commits]: artifacts built from WIP commits cannot be promoted",
			},
		},
	}
	if diff := cmp.Diff(wantWip, gotWip, ignoreVerdicts); diff != "" {
		t.Fatalf("blocked PromoteResponse mismatch (-want +got):\n%s", diff)
	}
}

func TestIntegration_CommitPromoteLazyAsyncTreeAndSingleflight(t *testing.T) {
	baseTime := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	reg, regCtrl := registrytest.New(t)
	led, ledCtrl := ledgertest.New(t)
	clk, _ := clocktest.New(t, baseTime)
	regCtrl.SetLookupDelay(8 * time.Millisecond)

	var commitPromote *CommitPromoteHandler
	app := fxtest.New(t,
		fx.NopLogger,
		fx.Supply(reg, led, clk, FreshnessConfig{MaxProdAge: 24 * time.Hour}),
		auth.Module(),
		clock.Module(),
		ServiceModule(),
		fx.Populate(&commitPromote),
	)
	app.RequireStart()
	defer app.RequireStop()

	regCtrl.SeedCommit(domain.CommitRecord{SHA: "cafe123", AuthorEmail: "alice@example.com"})
	regCtrl.SeedEmail("alice@example.com", "alice")
	regCtrl.SeedAuthor(domain.AuthorProfile{Handle: "alice", TenureDays: 500, SecurityTrained: true})
	artifacts := []domain.ArtifactID{"api@v1", "worker@v1", "web@v1"}
	for _, id := range artifacts {
		digest := "sha256:" + string(id)
		regCtrl.SeedArtifact(domain.ArtifactRecord{
			ID:        id,
			Digest:    digest,
			CommitSHA: "cafe123",
			Signed:    true,
			CreatedAt: baseTime.Add(-2 * time.Hour),
		})
		regCtrl.SeedVulnReport(digest, domain.VulnReport{ArtifactID: id, High: 1})
	}

	caller := domain.Caller{Subject: "git-webhook", Team: "ci", IsBot: true}
	ctx := auth.WithCaller(t.Context(), caller)

	got, err := commitPromote.Handle(ctx, domain.CommitPromoteRequest{
		CommitSHA: "cafe123",
		Artifacts: artifacts,
		Env:       domain.EnvProd,
		TicketID:  "CI-77",
	})
	if err != nil {
		t.Fatalf("CommitPromote.Handle: %v", err)
	}
	wantReceipt := domain.PromotionReceipt{
		PromotionID:   "promo-0001",
		Env:           domain.EnvProd,
		ArtifactIDs:   artifacts,
		PromotedBy:    "alice",
		ApprovedBy:    caller,
		TicketID:      "CI-77",
		RecordedAt:    baseTime,
		LedgerVersion: 1,
	}
	want := domain.PromoteResponse{
		Decision: domain.GateDecision{
			Allowed:        true,
			TargetEnv:      domain.EnvProd,
			Initiator:      "alice",
			InitiatorTrust: domain.TrustMaintainer,
			RequestedBy:    caller,
			Assessments: []domain.ArtifactAssessment{
				{ArtifactID: "api@v1", Digest: "sha256:api@v1", Allowed: true},
				{ArtifactID: "worker@v1", Digest: "sha256:worker@v1", Allowed: true},
				{ArtifactID: "web@v1", Digest: "sha256:web@v1", Allowed: true},
			},
		},
		Receipt: &wantReceipt,
	}
	if diff := cmp.Diff(want, got, ignoreVerdicts); diff != "" {
		t.Fatalf("PromoteResponse mismatch (-want +got):\n%s", diff)
	}
	if regCtrl.CommitLookupCount("cafe123") != 1 {
		t.Fatalf("expected 1 commit lookup, got %d", regCtrl.CommitLookupCount("cafe123"))
	}
	if regCtrl.EmailLookupCount("alice@example.com") != 1 {
		t.Fatalf("expected 1 email lookup, got %d", regCtrl.EmailLookupCount("alice@example.com"))
	}
	if regCtrl.AuthorLookupCount("alice") != 1 {
		t.Fatalf("expected 1 author lookup, got %d", regCtrl.AuthorLookupCount("alice"))
	}
	if diff := cmp.Diff([]domain.PromotionReceipt{wantReceipt}, ledCtrl.RecordedPromotions()); diff != "" {
		t.Fatalf("RecordedPromotions mismatch (-want +got):\n%s", diff)
	}
}

func TestIntegration_CommitPromoteAsyncTreeIsLazy(t *testing.T) {
	baseTime := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	reg, regCtrl := registrytest.New(t)
	led, _ := ledgertest.New(t)
	clk, _ := clocktest.New(t, baseTime)

	var commitPromote *CommitPromoteHandler
	app := fxtest.New(t,
		fx.NopLogger,
		fx.Supply(reg, led, clk, FreshnessConfig{MaxProdAge: 24 * time.Hour}),
		auth.Module(),
		clock.Module(),
		ServiceModule(),
		fx.Replace(source.Const[AuthorScope](domain.AuthorHandle("alice"))),
		fx.Populate(&commitPromote),
	)
	app.RequireStart()
	defer app.RequireStop()

	regCtrl.SeedAuthor(domain.AuthorProfile{Handle: "alice", TenureDays: 500, SecurityTrained: true})
	regCtrl.SeedArtifact(domain.ArtifactRecord{
		ID:        "api@v1",
		Digest:    "sha256:api@v1",
		CommitSHA: "deadbeef",
		Signed:    true,
		CreatedAt: baseTime.Add(-1 * time.Hour),
	})
	regCtrl.SeedVulnReport("sha256:api@v1", domain.VulnReport{ArtifactID: "api@v1"})

	caller := domain.Caller{Subject: "git-webhook", Team: "ci", IsBot: true}
	ctx := auth.WithCaller(t.Context(), caller)

	got, err := commitPromote.Handle(ctx, domain.CommitPromoteRequest{
		CommitSHA: "missing-commit-never-queried",
		Artifacts: []domain.ArtifactID{"api@v1"},
		Env:       domain.EnvProd,
		TicketID:  "CI-78",
	})
	if err != nil {
		t.Fatalf("CommitPromote.Handle: %v", err)
	}
	want := domain.PromoteResponse{
		Decision: domain.GateDecision{
			Allowed:        true,
			TargetEnv:      domain.EnvProd,
			Initiator:      "alice",
			InitiatorTrust: domain.TrustMaintainer,
			RequestedBy:    caller,
			Assessments: []domain.ArtifactAssessment{
				{ArtifactID: "api@v1", Digest: "sha256:api@v1", Allowed: true},
			},
		},
		Receipt: &domain.PromotionReceipt{
			PromotionID:   "promo-0001",
			Env:           domain.EnvProd,
			ArtifactIDs:   []domain.ArtifactID{"api@v1"},
			PromotedBy:    "alice",
			ApprovedBy:    caller,
			TicketID:      "CI-78",
			RecordedAt:    baseTime,
			LedgerVersion: 1,
		},
	}
	if diff := cmp.Diff(want, got, ignoreVerdicts); diff != "" {
		t.Fatalf("PromoteResponse mismatch (-want +got):\n%s", diff)
	}
	if regCtrl.CommitLookupCount("missing-commit-never-queried") != 0 {
		t.Fatalf("expected 0 commit lookups when AuthorHandle overridden, got %d",
			regCtrl.CommitLookupCount("missing-commit-never-queried"))
	}
}

type rollbackScope struct {
	operator domain.AuthorHandle
	previous domain.ArtifactID
	env      domain.Environment
}

func (rollbackScope) ThisIsAScope()                       {}
func (rollbackScope) IsAuthorScope()                      {}
func (s rollbackScope) AuthorHandle() domain.AuthorHandle { return s.operator }
func (s rollbackScope) ArtifactIDs() []domain.ArtifactID  { return []domain.ArtifactID{s.previous} }
func (s rollbackScope) Environment() domain.Environment   { return s.env }

func TestIntegration_MultipleRPCsAndZeroRewiringSyncRPC(t *testing.T) {
	baseTime := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	reg, regCtrl := registrytest.New(t)
	led, ledCtrl := ledgertest.New(t)
	clk, _ := clocktest.New(t, baseTime)
	regCtrl.SetLookupDelay(8 * time.Millisecond)

	var (
		dryRun   *DryRunHandler
		promote  *PromoteHandler
		decision source.Source[GateScope, domain.GateDecision]
	)
	app := fxtest.New(t,
		fx.NopLogger,
		fx.Supply(reg, led, clk, FreshnessConfig{MaxProdAge: 24 * time.Hour}),
		auth.Module(),
		clock.Module(),
		ServiceModule(),
		fx.Populate(&dryRun, &promote, &decision),
	)
	app.RequireStart()
	defer app.RequireStop()

	regCtrl.SeedAuthor(domain.AuthorProfile{Handle: "alice", TenureDays: 500, SecurityTrained: true})
	artifacts := []domain.ArtifactID{"api@v1", "worker@v1", "web@v1"}
	for _, id := range artifacts {
		digest := "sha256:" + string(id)
		regCtrl.SeedArtifact(domain.ArtifactRecord{
			ID:        id,
			Digest:    digest,
			CommitSHA: "abc1234",
			Signed:    true,
			CreatedAt: baseTime.Add(-2 * time.Hour),
		})
		regCtrl.SeedVulnReport(digest, domain.VulnReport{ArtifactID: id})
	}

	caller := domain.Caller{Subject: "ci-runner", Team: "platform", IsBot: true}
	ctx := auth.WithCaller(t.Context(), caller)

	wantFullDecision := domain.GateDecision{
		Allowed:        true,
		TargetEnv:      domain.EnvProd,
		Initiator:      "alice",
		InitiatorTrust: domain.TrustMaintainer,
		RequestedBy:    caller,
		Assessments: []domain.ArtifactAssessment{
			{ArtifactID: "api@v1", Digest: "sha256:api@v1", Allowed: true},
			{ArtifactID: "worker@v1", Digest: "sha256:worker@v1", Allowed: true},
			{ArtifactID: "web@v1", Digest: "sha256:web@v1", Allowed: true},
		},
	}

	dryGot, err := dryRun.Handle(ctx, domain.DryRunRequest{
		Change:      domain.ChangeSpec{Author: "alice", Artifacts: artifacts},
		TargetTrack: domain.EnvProd,
	})
	if err != nil {
		t.Fatalf("DryRun: %v", err)
	}
	if diff := cmp.Diff(domain.DryRunResponse{Decision: wantFullDecision}, dryGot, ignoreVerdicts); diff != "" {
		t.Fatalf("DryRunResponse mismatch (-want +got):\n%s", diff)
	}

	promGot, err := promote.Handle(ctx, domain.PromoteRequest{
		Release: domain.ReleaseEnvelope{
			Metadata: domain.ReleaseMeta{Initiator: "alice", TicketID: "REL-601"},
			Bundle:   domain.ArtifactBundle{Refs: artifacts},
		},
		Destination: domain.TargetDestination{Env: domain.EnvProd},
	})
	if err != nil {
		t.Fatalf("Promote: %v", err)
	}
	wantReceipt := domain.PromotionReceipt{
		PromotionID:   "promo-0001",
		Env:           domain.EnvProd,
		ArtifactIDs:   artifacts,
		PromotedBy:    "alice",
		ApprovedBy:    caller,
		TicketID:      "REL-601",
		RecordedAt:    baseTime,
		LedgerVersion: 1,
	}
	if diff := cmp.Diff(domain.PromoteResponse{Decision: wantFullDecision, Receipt: &wantReceipt}, promGot, ignoreVerdicts); diff != "" {
		t.Fatalf("PromoteResponse mismatch (-want +got):\n%s", diff)
	}

	rbScope := rollbackScope{
		operator: "alice",
		previous: "api@v1",
		env:      domain.EnvProd,
	}
	rbCtx := scope.Enter(ctx, rbScope)
	rbGot, err := decision(rbCtx, rbScope)
	if err != nil {
		t.Fatalf("Rollback evaluation: %v", err)
	}
	wantRollback := domain.GateDecision{
		Allowed:        true,
		TargetEnv:      domain.EnvProd,
		Initiator:      "alice",
		InitiatorTrust: domain.TrustMaintainer,
		RequestedBy:    caller,
		Assessments: []domain.ArtifactAssessment{
			{ArtifactID: "api@v1", Digest: "sha256:api@v1", Allowed: true},
		},
	}
	if diff := cmp.Diff(wantRollback, rbGot, ignoreVerdicts); diff != "" {
		t.Fatalf("rollback GateDecision mismatch (-want +got):\n%s", diff)
	}

	if got := regCtrl.AuthorLookupCount("alice"); got != 3 {
		t.Fatalf("expected 3 author lookups (1 per RPC), got %d", got)
	}
	if got := regCtrl.ArtifactLookupCount("api@v1"); got != 3 {
		t.Fatalf("api@v1: expected 3 lookups, got %d", got)
	}

	_, err = promote.Handle(ctx, domain.PromoteRequest{
		Release: domain.ReleaseEnvelope{
			Metadata: domain.ReleaseMeta{Initiator: "alice", TicketID: "REL-602"},
			Bundle:   domain.ArtifactBundle{Refs: artifacts},
		},
		Destination: domain.TargetDestination{Env: domain.EnvProd},
	})
	if !errors.Is(err, ledger.ErrAlreadyPromoted) {
		t.Fatalf("expected ErrAlreadyPromoted, got %v", err)
	}
	if diff := cmp.Diff([]domain.PromotionReceipt{wantReceipt}, ledCtrl.RecordedPromotions()); diff != "" {
		t.Fatalf("RecordedPromotions mismatch (-want +got):\n%s", diff)
	}
}
