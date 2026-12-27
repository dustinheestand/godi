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
	"github.com/dustinheestand/godi/demo/collab/artifacts/artifactstest"
	"github.com/dustinheestand/godi/demo/collab/auth"
	"github.com/dustinheestand/godi/demo/collab/clock"
	"github.com/dustinheestand/godi/demo/collab/clock/clocktest"
	"github.com/dustinheestand/godi/demo/collab/directory/directorytest"
	"github.com/dustinheestand/godi/demo/collab/gitrepo/gitrepotest"
	"github.com/dustinheestand/godi/demo/collab/keystore/keystoretest"
	"github.com/dustinheestand/godi/demo/collab/ledger/ledgertest"
	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/demo/wire"
)

type riskPolicyController struct {
	risk    domain.AuthorRiskScore
	riskErr error
	env     domain.Environment
	envErr  error
}

func setUpRiskPolicy(t *testing.T, scopeToken ArtifactScope) (
	source.Source[ArtifactScope, domain.PolicyVerdict],
	*riskPolicyController,
) {
	t.Helper()
	ctrl := &riskPolicyController{}
	sut := buildPolicyWithFx(t,
		provideAuthorRiskPolicy(),
		fx.Supply(
			fakesource.Producing[AuthorScope](t, scopeToken.Parent, &ctrl.risk, &ctrl.riskErr),
			fakesource.Producing[GateScope](t, scopeToken.Parent, &ctrl.env, &ctrl.envErr),
		),
	)
	return sut, ctrl
}

func TestAuthorRiskPolicy_evaluatesVerdict(t *testing.T) {
	scopeToken := ArtifactScope{Parent: opaqueGateScope{}}
	cases := []struct {
		name string
		risk domain.AuthorRiskScore
		env  domain.Environment
		want domain.PolicyVerdict
	}{
		{
			name: "passes prod at 0",
			risk: 0,
			env:  domain.EnvProd,
			want: domain.PolicyVerdict{Policy: "author-risk", Passed: true, Reason: "author risk score within prod limit"},
		},
		{
			name: "passes prod at 49 (just below threshold)",
			risk: 49,
			env:  domain.EnvProd,
			want: domain.PolicyVerdict{Policy: "author-risk", Passed: true, Reason: "author risk score within prod limit"},
		},
		{
			name: "blocks prod at exact 50 boundary",
			risk: 50,
			env:  domain.EnvProd,
			want: domain.PolicyVerdict{Policy: "author-risk", Passed: false, Reason: "author risk score 50 meets or exceeds prod limit 50"},
		},
		{
			name: "blocks prod at 75",
			risk: 75,
			env:  domain.EnvProd,
			want: domain.PolicyVerdict{Policy: "author-risk", Passed: false, Reason: "author risk score 75 meets or exceeds prod limit 50"},
		},
		{
			name: "allows staging at 75",
			risk: 75,
			env:  domain.EnvStaging,
			want: domain.PolicyVerdict{Policy: "author-risk", Passed: true, Reason: "author risk threshold enforced in prod only"},
		},
		{
			name: "allows dev at 100",
			risk: 100,
			env:  domain.EnvDev,
			want: domain.PolicyVerdict{Policy: "author-risk", Passed: true, Reason: "author risk threshold enforced in prod only"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sut, ctrl := setUpRiskPolicy(t, scopeToken)
			ctrl.risk = tc.risk
			ctrl.env = tc.env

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

func TestAuthorRiskPolicy_propagatesUpstreamErrors(t *testing.T) {
	scopeToken := ArtifactScope{Parent: opaqueGateScope{}}
	boom := errors.New("boom")
	cases := []struct {
		name    string
		riskErr error
		envErr  error
		wantErr error
	}{
		{name: "risk", riskErr: boom, wantErr: boom},
		{name: "env", envErr: boom, wantErr: boom},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sut, ctrl := setUpRiskPolicy(t, scopeToken)
			ctrl.riskErr = tc.riskErr
			ctrl.envErr = tc.envErr

			ctx := scope.Enter(t.Context(), scopeToken)
			if _, err := sut(ctx, scopeToken); !errors.Is(err, tc.wantErr) {
				t.Fatalf("got err %v, want %v", err, tc.wantErr)
			}
		})
	}
}

func TestAuthorRiskPolicy_integrationSharesSingleflightRiskScoreWithAuthorTrust(t *testing.T) {
	baseTime := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	artClient, artCtrl := artifactstest.New(t)
	dirClient, dirCtrl := directorytest.New(t)
	repoClient, _ := gitrepotest.New(t)
	ks, ksCtrl := keystoretest.New(t)
	led, _ := ledgertest.New(t)
	clk, _ := clocktest.New(t, baseTime)

	var dryRun *DryRunHandler
	app := fxtest.New(t,
		fx.NopLogger,
		fx.Supply(artClient, dirClient, repoClient, ks, led, clk, FreshnessConfig{MaxProdAge: 24 * time.Hour}),
		auth.Module(),
		clock.Module(),
		ServiceModule(),
		fx.Populate(&dryRun),
	)
	app.RequireStart()
	defer app.RequireStop()

	// Risk score = 45 (1 incident) + 30 (untrained) = 75: still TrustStandard,
	// not TrustUntrusted, yet caught in prod by highRiskPolicyPluginModule.
	dirCtrl.SeedAuthor(domain.AuthorProfile{Handle: "bob", TenureDays: 400, SecurityTrained: false, RecentIncidents: 1})
	artifactsList := []domain.ArtifactID{"api@v1", "worker@v1", "web@v1"}
	for _, id := range artifactsList {
		d := "sha256:" + string(id)
		artCtrl.SeedArtifact(domain.ArtifactRecord{
			ID: id, Digest: d, CommitSHA: "abc",
			KeyID: "releng-2026", Signature: ksCtrl.Sign("releng-2026", d),
			CreatedAt: baseTime.Add(-1 * time.Hour),
		})
		artCtrl.SeedVulnReport(d, domain.VulnReport{ArtifactID: id})
	}

	caller := domain.Caller{Subject: "ci", Team: "eng"}
	rec := scope.NewRecorder()
	ctx := scope.WithTracer(auth.WithCaller(t.Context(), caller), rec)

	got, err := dryRun.Handle(ctx, wire.InboundRequest{
		Body: []byte(`{"change":{"author":"bob","artifacts":["api@v1","worker@v1","web@v1"]},"target_track":"prod"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	want := domain.GateDecision{
		Allowed:        false,
		TargetEnv:      domain.EnvProd,
		Initiator:      "bob",
		InitiatorTrust: domain.TrustStandard,
		RequestedBy:    caller,
		Assessments: []domain.ArtifactAssessment{
			{ArtifactID: "api@v1", Digest: "sha256:api@v1", Allowed: false},
			{ArtifactID: "worker@v1", Digest: "sha256:worker@v1", Allowed: false},
			{ArtifactID: "web@v1", Digest: "sha256:web@v1", Allowed: false},
		},
		BlockingReasons: []string{
			"api@v1 [author-risk]: author risk score 75 meets or exceeds prod limit 50",
			"worker@v1 [author-risk]: author risk score 75 meets or exceeds prod limit 50",
			"web@v1 [author-risk]: author risk score 75 meets or exceeds prod limit 50",
		},
	}
	if diff := cmp.Diff(want, got, ignoreVerdicts); diff != "" {
		t.Fatalf("GateDecision mismatch (-want +got):\n%s", diff)
	}

	var found bool
	for _, st := range rec.Stats() {
		if st.Node == "authorRiskScore" {
			found = true
			if st.Computes != 1 || st.CacheHits != 3 {
				t.Fatalf("authorRiskScore stats = %+v, want computes=1 hits=3", st)
			}
		}
	}
	if !found {
		t.Fatal("expected authorRiskScore in trace stats")
	}
}
