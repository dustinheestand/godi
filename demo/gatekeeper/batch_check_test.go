package gatekeeper

import (
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"
	"go.uber.org/fx"

	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/fakesource"
	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
)

type batchCheckController struct {
	author     domain.AuthorHandle
	authorErr  error
	trust      domain.TrustLevel
	trustErr   error
	caller     domain.Caller
	callerErr  error
	targets    []DeploymentTarget
	targetsErr error
	checks     []fakesource.Entry[DeploymentScope, domain.DeploymentCheck]
}

func setUpBatchCheck(t *testing.T, scopeToken BatchCheckScope) (
	source.Source[BatchCheckScope, domain.BatchCheckResult],
	*batchCheckController,
) {
	t.Helper()
	ctrl := &batchCheckController{}
	sut := buildWithFx[source.Source[BatchCheckScope, domain.BatchCheckResult]](t,
		provideBatchCheck(),
		fx.Supply(
			fakesource.Producing[AuthorScope](t, scopeToken, &ctrl.author, &ctrl.authorErr),
			fakesource.Producing[AuthorScope](t, scopeToken, &ctrl.trust, &ctrl.trustErr),
			fakesource.Ambient(t, &ctrl.caller, &ctrl.callerErr),
			fakesource.Producing(t, scopeToken, &ctrl.targets, &ctrl.targetsErr),
			fakesource.ProducingEntries(t, &ctrl.checks),
		),
	)
	return sut, ctrl
}

func TestBatchCheckSource_buildsResultAcrossDeployments(t *testing.T) {
	scopeToken := BatchCheckScope{}
	sut, ctrl := setUpBatchCheck(t, scopeToken)
	ctrl.author = "alice"
	ctrl.trust = domain.TrustMaintainer
	ctrl.caller = domain.Caller{Subject: "ci-bot", Team: "platform"}
	ctrl.targets = []DeploymentTarget{
		{Env: domain.EnvStaging, Artifacts: []domain.ArtifactID{"api@v1"}},
		{Env: domain.EnvProd, Artifacts: []domain.ArtifactID{"api@v1", "web@v1"}},
	}
	ctrl.checks = []fakesource.Entry[DeploymentScope, domain.DeploymentCheck]{
		{
			Scope: DeploymentScope{Parent: scopeToken, Env: domain.EnvStaging, Artifacts: []domain.ArtifactID{"api@v1"}},
			Value: domain.DeploymentCheck{
				TargetEnv:   domain.EnvStaging,
				Allowed:     true,
				Assessments: []domain.ArtifactAssessment{{ArtifactID: "api@v1", Allowed: true}},
			},
		},
		{
			Scope: DeploymentScope{Parent: scopeToken, Env: domain.EnvProd, Artifacts: []domain.ArtifactID{"api@v1", "web@v1"}},
			Value: domain.DeploymentCheck{
				TargetEnv:       domain.EnvProd,
				Allowed:         false,
				Assessments:     []domain.ArtifactAssessment{{ArtifactID: "api@v1", Allowed: true}, {ArtifactID: "web@v1", Allowed: false}},
				BlockingReasons: []string{"web@v1 [signature]: prod requires signed artifacts"},
			},
		},
	}

	ctx := scope.Enter(t.Context(), scopeToken)
	got, err := sut(ctx, scopeToken)
	if err != nil {
		t.Fatalf("sut: %v", err)
	}
	want := domain.BatchCheckResult{
		Allowed:        false,
		Initiator:      "alice",
		InitiatorTrust: domain.TrustMaintainer,
		RequestedBy:    domain.Caller{Subject: "ci-bot", Team: "platform"},
		Deployments: []domain.DeploymentCheck{
			{
				TargetEnv:   domain.EnvStaging,
				Allowed:     true,
				Assessments: []domain.ArtifactAssessment{{ArtifactID: "api@v1", Allowed: true}},
			},
			{
				TargetEnv:       domain.EnvProd,
				Allowed:         false,
				Assessments:     []domain.ArtifactAssessment{{ArtifactID: "api@v1", Allowed: true}, {ArtifactID: "web@v1", Allowed: false}},
				BlockingReasons: []string{"web@v1 [signature]: prod requires signed artifacts"},
			},
		},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("BatchCheckResult mismatch (-want +got):\n%s", diff)
	}
}

func TestBatchCheckSource_allowsWhenAllDeploymentsPass(t *testing.T) {
	scopeToken := BatchCheckScope{}
	sut, ctrl := setUpBatchCheck(t, scopeToken)
	ctrl.targets = []DeploymentTarget{
		{Env: domain.EnvStaging, Artifacts: []domain.ArtifactID{"api@v1"}},
		{Env: domain.EnvProd, Artifacts: []domain.ArtifactID{"web@v1"}},
	}
	ctrl.checks = []fakesource.Entry[DeploymentScope, domain.DeploymentCheck]{
		{
			Scope: DeploymentScope{Parent: scopeToken, Env: domain.EnvStaging, Artifacts: []domain.ArtifactID{"api@v1"}},
			Value: domain.DeploymentCheck{TargetEnv: domain.EnvStaging, Allowed: true},
		},
		{
			Scope: DeploymentScope{Parent: scopeToken, Env: domain.EnvProd, Artifacts: []domain.ArtifactID{"web@v1"}},
			Value: domain.DeploymentCheck{TargetEnv: domain.EnvProd, Allowed: true},
		},
	}

	ctx := scope.Enter(t.Context(), scopeToken)
	got, err := sut(ctx, scopeToken)
	if err != nil {
		t.Fatalf("sut: %v", err)
	}
	if !got.Allowed {
		t.Fatalf("Allowed = false, want true")
	}
}

func TestBatchCheckSource_propagatesUpstreamErrors(t *testing.T) {
	scopeToken := BatchCheckScope{}
	boom := errors.New("boom")
	cases := []struct {
		name       string
		authorErr  error
		trustErr   error
		callerErr  error
		targetsErr error
		checkErr   error
		wantErr    error
	}{
		{name: "author", authorErr: boom, wantErr: boom},
		{name: "trust", trustErr: boom, wantErr: boom},
		{name: "caller", callerErr: boom, wantErr: boom},
		{name: "targets", targetsErr: boom, wantErr: boom},
		{name: "deployment check", checkErr: boom, wantErr: boom},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sut, ctrl := setUpBatchCheck(t, scopeToken)
			ctrl.authorErr = tc.authorErr
			ctrl.trustErr = tc.trustErr
			ctrl.callerErr = tc.callerErr
			ctrl.targetsErr = tc.targetsErr
			ctrl.targets = []DeploymentTarget{{Env: domain.EnvProd, Artifacts: []domain.ArtifactID{"api@v1"}}}
			ctrl.checks = []fakesource.Entry[DeploymentScope, domain.DeploymentCheck]{
				{Scope: DeploymentScope{Parent: scopeToken, Env: domain.EnvProd, Artifacts: []domain.ArtifactID{"api@v1"}}, Err: tc.checkErr},
			}

			ctx := scope.Enter(t.Context(), scopeToken)
			if _, err := sut(ctx, scopeToken); !errors.Is(err, tc.wantErr) {
				t.Fatalf("got err %v, want %v", err, tc.wantErr)
			}
		})
	}
}
