package gatekeeper

import (
	"errors"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"go.uber.org/fx"
	"go.uber.org/fx/fxtest"

	"github.com/dustinheestand/godi/demo/collab/artifacts/artifactstest"
	"github.com/dustinheestand/godi/demo/collab/auth"
	"github.com/dustinheestand/godi/demo/collab/clock"
	"github.com/dustinheestand/godi/demo/collab/clock/clocktest"
	"github.com/dustinheestand/godi/demo/collab/directory/directorytest"
	"github.com/dustinheestand/godi/demo/collab/gitrepo/gitrepotest"
	"github.com/dustinheestand/godi/demo/collab/keystore/keystoretest"
	"github.com/dustinheestand/godi/demo/collab/ledger/ledgertest"
	"github.com/dustinheestand/godi/demo/collab/policyfile/policyfiletest"
	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/demo/wire"
	"github.com/dustinheestand/godi/fakesource"
	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
)

type freezePolicyController struct {
	env       domain.Environment
	envErr    error
	trust     domain.TrustLevel
	trustErr  error
	freeze    domain.FreezeWindow
	freezeErr error
	caller    domain.Caller
	callerErr error
	now       time.Time
	nowErr    error
}

func setUpFreezePolicy(t *testing.T, scopeToken ArtifactScope) (
	source.Source[ArtifactScope, domain.PolicyVerdict],
	*freezePolicyController,
) {
	t.Helper()
	ctrl := &freezePolicyController{}
	sut := buildPolicyWithFx(t,
		provideFreezeWindowPolicy(),
		fx.Supply(
			fakesource.Producing[GateScope](t, scopeToken.Parent, &ctrl.env, &ctrl.envErr),
			fakesource.Producing[AuthorScope](t, scopeToken.Parent, &ctrl.trust, &ctrl.trustErr),
			fakesource.Producing[GateScope](t, scopeToken.Parent, &ctrl.freeze, &ctrl.freezeErr),
			fakesource.Ambient(t, &ctrl.caller, &ctrl.callerErr),
			fakesource.Ambient(t, &ctrl.now, &ctrl.nowErr),
		),
	)
	return sut, ctrl
}

func TestFreezeWindowPolicy_windowDefaults(t *testing.T) {
	scopeToken := ArtifactScope{Parent: opaqueGateScope{}}
	start := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	end := start.Add(6 * time.Hour)

	cases := []struct {
		name   string
		window domain.FreezeWindow
		want   domain.PolicyVerdict
	}{
		{
			name:   "zero-valued window disables freeze",
			window: domain.FreezeWindow{},
			want:   domain.PolicyVerdict{Policy: "freeze-window", Passed: true, Reason: "no active prod freeze"},
		},
		{
			name:   "empty reason falls back to default message",
			window: domain.FreezeWindow{Start: start, End: end},
			want: domain.PolicyVerdict{
				Policy: "freeze-window",
				Passed: false,
				Reason: "production freeze active (requires maintainer trust and oncall caller, got standard/eng)",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sut, ctrl := setUpFreezePolicy(t, scopeToken)
			ctrl.env = domain.EnvProd
			ctrl.freeze = tc.window
			ctrl.now = start.Add(time.Hour)
			ctrl.trust = domain.TrustStandard
			ctrl.caller = domain.Caller{Subject: "bot", Team: "eng"}

			ctx := scope.Enter(t.Context(), scopeToken)
			got, err := sut(ctx, scopeToken)
			if err != nil {
				t.Fatalf("sut: %v", err)
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Fatalf("PolicyVerdict mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestFreezeWindowPolicy_timeWindowAndEnvironment(t *testing.T) {
	scopeToken := ArtifactScope{Parent: opaqueGateScope{}}
	start := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	end := start.Add(6 * time.Hour)
	window := domain.FreezeWindow{Start: start, End: end, Reason: "holiday freeze"}

	cases := []struct {
		name string
		env  domain.Environment
		now  time.Time
		want domain.PolicyVerdict
	}{
		{
			name: "passes before freeze start",
			env:  domain.EnvProd,
			now:  start.Add(-time.Second),
			want: domain.PolicyVerdict{Policy: "freeze-window", Passed: true, Reason: "no active prod freeze"},
		},
		{
			name: "blocks at exact freeze start",
			env:  domain.EnvProd,
			now:  start,
			want: domain.PolicyVerdict{
				Policy: "freeze-window",
				Passed: false,
				Reason: "holiday freeze (requires maintainer trust and oncall caller, got standard/platform)",
			},
		},
		{
			name: "blocks inside freeze window",
			env:  domain.EnvProd,
			now:  start.Add(time.Hour),
			want: domain.PolicyVerdict{
				Policy: "freeze-window",
				Passed: false,
				Reason: "holiday freeze (requires maintainer trust and oncall caller, got standard/platform)",
			},
		},
		{
			name: "passes at exact freeze end",
			env:  domain.EnvProd,
			now:  end,
			want: domain.PolicyVerdict{Policy: "freeze-window", Passed: true, Reason: "no active prod freeze"},
		},
		{
			name: "allows staging during prod freeze",
			env:  domain.EnvStaging,
			now:  start.Add(time.Hour),
			want: domain.PolicyVerdict{Policy: "freeze-window", Passed: true, Reason: "no active prod freeze"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sut, ctrl := setUpFreezePolicy(t, scopeToken)
			ctrl.env = tc.env
			ctrl.freeze = window
			ctrl.now = tc.now
			ctrl.trust = domain.TrustStandard
			ctrl.caller = domain.Caller{Subject: "bot", Team: "platform"}

			ctx := scope.Enter(t.Context(), scopeToken)
			got, err := sut(ctx, scopeToken)
			if err != nil {
				t.Fatalf("sut: %v", err)
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Fatalf("PolicyVerdict mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestFreezeWindowPolicy_overrideRequiresMaintainerAndOncall(t *testing.T) {
	scopeToken := ArtifactScope{Parent: opaqueGateScope{}}
	start := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	end := start.Add(6 * time.Hour)
	window := domain.FreezeWindow{Start: start, End: end, Reason: "holiday freeze"}

	cases := []struct {
		name  string
		trust domain.TrustLevel
		team  string
		want  domain.PolicyVerdict
	}{
		{
			name:  "blocks oncall trusted (non-maintainer)",
			trust: domain.TrustTrusted,
			team:  "oncall",
			want: domain.PolicyVerdict{
				Policy: "freeze-window",
				Passed: false,
				Reason: "holiday freeze (requires maintainer trust and oncall caller, got trusted/oncall)",
			},
		},
		{
			name:  "blocks non-oncall maintainer",
			trust: domain.TrustMaintainer,
			team:  "platform",
			want: domain.PolicyVerdict{
				Policy: "freeze-window",
				Passed: false,
				Reason: "holiday freeze (requires maintainer trust and oncall caller, got maintainer/platform)",
			},
		},
		{
			name:  "allows oncall maintainer",
			trust: domain.TrustMaintainer,
			team:  "oncall",
			want: domain.PolicyVerdict{
				Policy: "freeze-window",
				Passed: true,
				Reason: "emergency freeze override granted for oncall maintainer",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sut, ctrl := setUpFreezePolicy(t, scopeToken)
			ctrl.env = domain.EnvProd
			ctrl.freeze = window
			ctrl.now = start.Add(time.Hour)
			ctrl.trust = tc.trust
			ctrl.caller = domain.Caller{Subject: "bot", Team: tc.team}

			ctx := scope.Enter(t.Context(), scopeToken)
			got, err := sut(ctx, scopeToken)
			if err != nil {
				t.Fatalf("sut: %v", err)
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Fatalf("PolicyVerdict mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestFreezeWindowPolicy_propagatesUpstreamErrors(t *testing.T) {
	scopeToken := ArtifactScope{Parent: opaqueGateScope{}}
	boom := errors.New("boom")

	cases := []struct {
		name      string
		envErr    error
		trustErr  error
		freezeErr error
		callerErr error
		nowErr    error
		wantErr   error
	}{
		{name: "env", envErr: boom, wantErr: boom},
		{name: "trust", trustErr: boom, wantErr: boom},
		{name: "freeze", freezeErr: boom, wantErr: boom},
		{name: "caller", callerErr: boom, wantErr: boom},
		{name: "now", nowErr: boom, wantErr: boom},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sut, ctrl := setUpFreezePolicy(t, scopeToken)
			ctrl.envErr = tc.envErr
			ctrl.trustErr = tc.trustErr
			ctrl.freezeErr = tc.freezeErr
			ctrl.callerErr = tc.callerErr
			ctrl.nowErr = tc.nowErr

			ctx := scope.Enter(t.Context(), scopeToken)
			if _, err := sut(ctx, scopeToken); !errors.Is(err, tc.wantErr) {
				t.Fatalf("got err %v, want %v", err, tc.wantErr)
			}
		})
	}
}

func TestFreezeWindowPolicy_integrationReadsLivePolicyFileOncePerRequest(t *testing.T) {
	baseTime := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	artClient, artCtrl := artifactstest.New(t)
	dirClient, _ := directorytest.New(t)
	repoClient, _ := gitrepotest.New(t)
	ks, ksCtrl := keystoretest.New(t)
	pf, pfCtrl := policyfiletest.New(t)
	led, ledCtrl := ledgertest.New(t)
	clk, _ := clocktest.New(t, baseTime)

	pfCtrl.SetFreezeWindow(domain.FreezeWindow{
		Start:  baseTime.Add(-1 * time.Hour),
		End:    baseTime.Add(4 * time.Hour),
		Reason: "Black Friday freeze",
	})

	var promote *PromoteHandler
	app := fxtest.New(t,
		fx.NopLogger,
		fx.Supply(artClient, dirClient, repoClient, ks, pf, led, clk, FreshnessConfig{MaxProdAge: 24 * time.Hour}),
		auth.Module(),
		clock.Module(),
		ServiceModule(),
		fx.Replace(source.Const[AuthorScope](domain.AuthorRiskScore(0))),
		fx.Populate(&promote),
	)
	app.RequireStart()
	defer app.RequireStop()

	sig := ksCtrl.Sign("releng-2026", "sha256:aaa")
	artCtrl.SeedArtifact(domain.ArtifactRecord{
		ID: "api@v2", Digest: "sha256:aaa", CommitSHA: "abc123",
		KeyID: "releng-2026", Signature: sig, CreatedAt: baseTime.Add(-30 * time.Minute),
	})
	artCtrl.SeedVulnReport("sha256:aaa", domain.VulnReport{ArtifactID: "api@v2"})

	req := wire.InboundRequest{
		Body: []byte(`{"release":{"initiator":"alice","bundle":{"refs":["api@v2"]}},"destination":{"env":"prod"}}`),
		Path: map[string]string{PathParamTicketID: "REL-701"},
	}

	platformCaller := domain.Caller{Subject: "ci-bot", Team: "platform"}
	blockedGot, err := promote.Handle(auth.WithCaller(t.Context(), platformCaller), req)
	if err != nil {
		t.Fatal(err)
	}
	wantBlocked := PromoteResult{
		Decision: domain.GateDecision{
			Allowed:        false,
			TargetEnv:      domain.EnvProd,
			Initiator:      "alice",
			InitiatorTrust: domain.TrustMaintainer,
			RequestedBy:    platformCaller,
			Assessments: []domain.ArtifactAssessment{
				{ArtifactID: "api@v2", Digest: "sha256:aaa", Allowed: false},
			},
			BlockingReasons: []string{
				"api@v2 [freeze-window]: Black Friday freeze (requires maintainer trust and oncall caller, got maintainer/platform)",
			},
		},
	}
	if diff := cmp.Diff(wantBlocked, blockedGot, ignoreVerdicts); diff != "" {
		t.Fatalf("blocked PromoteResult mismatch (-want +got):\n%s", diff)
	}
	if ledCtrl.CommitCount() != 0 {
		t.Fatalf("expected 0 ledger commits on blocked promotion, got %d", ledCtrl.CommitCount())
	}

	// Clearing freeze.json live on disk takes effect on the next request without restarting fx.
	pfCtrl.Clear()
	okGot, err := promote.Handle(auth.WithCaller(t.Context(), platformCaller), req)
	if err != nil {
		t.Fatal(err)
	}
	wantReceipt := domain.PromotionReceipt{
		PromotionID:   "promo-0001",
		Env:           domain.EnvProd,
		ArtifactIDs:   []domain.ArtifactID{"api@v2"},
		PromotedBy:    "alice",
		ApprovedBy:    platformCaller,
		TicketID:      "REL-701",
		RecordedAt:    baseTime,
		LedgerVersion: 1,
	}
	wantAllowed := PromoteResult{
		Decision: domain.GateDecision{
			Allowed:        true,
			TargetEnv:      domain.EnvProd,
			Initiator:      "alice",
			InitiatorTrust: domain.TrustMaintainer,
			RequestedBy:    platformCaller,
			Assessments: []domain.ArtifactAssessment{
				{ArtifactID: "api@v2", Digest: "sha256:aaa", Allowed: true},
			},
		},
		Receipt: &wantReceipt,
	}
	if diff := cmp.Diff(wantAllowed, okGot, ignoreVerdicts); diff != "" {
		t.Fatalf("allowed PromoteResult mismatch (-want +got):\n%s", diff)
	}
	if pfCtrl.ReadCount() != 2 {
		t.Fatalf("expected 2 policyfile reads (1 per request), got %d", pfCtrl.ReadCount())
	}
	if diff := cmp.Diff([]domain.PromotionReceipt{wantReceipt}, ledCtrl.RecordedPromotions()); diff != "" {
		t.Fatalf("RecordedPromotions mismatch (-want +got):\n%s", diff)
	}
}
