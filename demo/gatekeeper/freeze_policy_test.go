package gatekeeper

import (
	"errors"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"go.uber.org/fx"
	"go.uber.org/fx/fxtest"

	"github.com/dustinheestand/godi/fakesource"
	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
	"github.com/dustinheestand/godi-demo/collab/auth"
	"github.com/dustinheestand/godi-demo/collab/clock"
	"github.com/dustinheestand/godi-demo/collab/clock/clocktest"
	"github.com/dustinheestand/godi-demo/collab/ledger/ledgertest"
	"github.com/dustinheestand/godi-demo/collab/registry/registrytest"
	"github.com/dustinheestand/godi-demo/domain"
)

type freezePolicyController struct {
	env       domain.Environment
	envErr    error
	trust     domain.TrustLevel
	trustErr  error
	caller    domain.Caller
	callerErr error
	now       time.Time
	nowErr    error
}

func setUpFreezePolicy(t *testing.T, scopeToken ArtifactScope, extraOpts ...fx.Option) (
	source.Source[ArtifactScope, domain.PolicyVerdict],
	*freezePolicyController,
) {
	t.Helper()
	ctrl := &freezePolicyController{}
	opts := []fx.Option{
		provideFreezeWindowPolicy(),
		fx.Supply(
			fakesource.Producing[GateScope](t, scopeToken.Parent, &ctrl.env, &ctrl.envErr),
			fakesource.Producing[AuthorScope](t, scopeToken.Parent, &ctrl.trust, &ctrl.trustErr),
			fakesource.Ambient(t, &ctrl.caller, &ctrl.callerErr),
			fakesource.Ambient(t, &ctrl.now, &ctrl.nowErr),
		),
	}
	opts = append(opts, extraOpts...)
	sut := buildPolicyWithFx(t, opts...)
	return sut, ctrl
}

func TestFreezeWindowPolicy_configOmittedFromFx(t *testing.T) {
	scopeToken := ArtifactScope{Parent: opaqueGateScope{}}
	sut, ctrl := setUpFreezePolicy(t, scopeToken)
	ctrl.env = domain.EnvProd
	ctrl.now = time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	ctrl.trust = domain.TrustStandard
	ctrl.caller = domain.Caller{Subject: "bot", Team: "eng"}

	ctx := scope.Enter(t.Context(), scopeToken)
	got, err := sut(ctx, scopeToken)
	if err != nil {
		t.Fatalf("sut: %v", err)
	}
	want := domain.PolicyVerdict{Policy: "freeze-window", Passed: true, Reason: "no active prod freeze"}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("PolicyVerdict mismatch (-want +got):\n%s", diff)
	}
}

func TestFreezeWindowPolicy_configDefaults(t *testing.T) {
	scopeToken := ArtifactScope{Parent: opaqueGateScope{}}
	start := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	end := start.Add(6 * time.Hour)

	cases := []struct {
		name string
		cfg  FreezeWindowConfig
		want domain.PolicyVerdict
	}{
		{
			name: "zero-valued config disables freeze",
			cfg:  FreezeWindowConfig{},
			want: domain.PolicyVerdict{Policy: "freeze-window", Passed: true, Reason: "no active prod freeze"},
		},
		{
			name: "empty reason falls back to default message",
			cfg:  FreezeWindowConfig{Start: start, End: end},
			want: domain.PolicyVerdict{
				Policy: "freeze-window",
				Passed: false,
				Reason: "production freeze active (requires maintainer trust and oncall caller, got standard/eng)",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sut, ctrl := setUpFreezePolicy(t, scopeToken, fx.Supply(tc.cfg))
			ctrl.env = domain.EnvProd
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
	cfg := FreezeWindowConfig{Start: start, End: end, Reason: "holiday freeze"}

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
			sut, ctrl := setUpFreezePolicy(t, scopeToken, fx.Supply(cfg))
			ctrl.env = tc.env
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
	cfg := FreezeWindowConfig{Start: start, End: end, Reason: "holiday freeze"}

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
			sut, ctrl := setUpFreezePolicy(t, scopeToken, fx.Supply(cfg))
			ctrl.env = domain.EnvProd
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
	start := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	cfg := FreezeWindowConfig{Start: start, End: start.Add(6 * time.Hour), Reason: "holiday freeze"}
	boom := errors.New("boom")

	cases := []struct {
		name      string
		envErr    error
		trustErr  error
		callerErr error
		nowErr    error
		wantErr   error
	}{
		{name: "env", envErr: boom, wantErr: boom},
		{name: "trust", trustErr: boom, wantErr: boom},
		{name: "caller", callerErr: boom, wantErr: boom},
		{name: "now", nowErr: boom, wantErr: boom},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sut, ctrl := setUpFreezePolicy(t, scopeToken, fx.Supply(cfg))
			ctrl.envErr = tc.envErr
			ctrl.trustErr = tc.trustErr
			ctrl.callerErr = tc.callerErr
			ctrl.nowErr = tc.nowErr

			ctx := scope.Enter(t.Context(), scopeToken)
			if _, err := sut(ctx, scopeToken); !errors.Is(err, tc.wantErr) {
				t.Fatalf("got err %v, want %v", err, tc.wantErr)
			}
		})
	}
}

func TestFreezeWindowPolicy_integrationBlocksProdPromotion(t *testing.T) {
	baseTime := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	reg, regCtrl := registrytest.New(t)
	led, ledCtrl := ledgertest.New(t)
	clk, _ := clocktest.New(t, baseTime)

	var promote *PromoteHandler
	app := fxtest.New(t,
		fx.NopLogger,
		fx.Supply(
			reg, led, clk,
			FreshnessConfig{MaxProdAge: 24 * time.Hour},
			FreezeWindowConfig{
				Start:  baseTime.Add(-1 * time.Hour),
				End:    baseTime.Add(4 * time.Hour),
				Reason: "Black Friday freeze",
			},
		),
		auth.Module(),
		clock.Module(),
		ServiceModule(),
		fx.Replace(source.Const[AuthorScope](domain.AuthorRiskScore(0))),
		fx.Populate(&promote),
	)
	app.RequireStart()
	defer app.RequireStop()

	regCtrl.SeedArtifact(domain.ArtifactRecord{
		ID: "api@v2", Digest: "sha256:aaa", CommitSHA: "abc123", Signed: true, CreatedAt: baseTime.Add(-30 * time.Minute),
	})
	regCtrl.SeedVulnReport("sha256:aaa", domain.VulnReport{ArtifactID: "api@v2"})

	req := domain.PromoteRequest{
		Release: domain.ReleaseEnvelope{
			Metadata: domain.ReleaseMeta{Initiator: "alice", TicketID: "REL-701"},
			Bundle:   domain.ArtifactBundle{Refs: []domain.ArtifactID{"api@v2"}},
		},
		Destination: domain.TargetDestination{Env: domain.EnvProd},
	}

	platformCaller := domain.Caller{Subject: "ci-bot", Team: "platform"}
	blockedGot, err := promote.Handle(auth.WithCaller(t.Context(), platformCaller), req)
	if err != nil {
		t.Fatal(err)
	}
	wantBlocked := domain.PromoteResponse{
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
		t.Fatalf("blocked PromoteResponse mismatch (-want +got):\n%s", diff)
	}
	if ledCtrl.CommitCount() != 0 {
		t.Fatalf("expected 0 ledger commits on blocked promotion, got %d", ledCtrl.CommitCount())
	}

	oncallCaller := domain.Caller{Subject: "sre-alice", Team: "oncall"}
	okGot, err := promote.Handle(auth.WithCaller(t.Context(), oncallCaller), req)
	if err != nil {
		t.Fatal(err)
	}
	wantReceipt := domain.PromotionReceipt{
		PromotionID:   "promo-0001",
		Env:           domain.EnvProd,
		ArtifactIDs:   []domain.ArtifactID{"api@v2"},
		PromotedBy:    "alice",
		ApprovedBy:    oncallCaller,
		TicketID:      "REL-701",
		RecordedAt:    baseTime,
		LedgerVersion: 1,
	}
	wantAllowed := domain.PromoteResponse{
		Decision: domain.GateDecision{
			Allowed:        true,
			TargetEnv:      domain.EnvProd,
			Initiator:      "alice",
			InitiatorTrust: domain.TrustMaintainer,
			RequestedBy:    oncallCaller,
			Assessments: []domain.ArtifactAssessment{
				{ArtifactID: "api@v2", Digest: "sha256:aaa", Allowed: true},
			},
		},
		Receipt: &wantReceipt,
	}
	if diff := cmp.Diff(wantAllowed, okGot, ignoreVerdicts); diff != "" {
		t.Fatalf("allowed PromoteResponse mismatch (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]domain.PromotionReceipt{wantReceipt}, ledCtrl.RecordedPromotions()); diff != "" {
		t.Fatalf("RecordedPromotions mismatch (-want +got):\n%s", diff)
	}
}
