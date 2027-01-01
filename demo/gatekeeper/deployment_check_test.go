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

type deploymentCheckController struct {
	env          domain.Environment
	envErr       error
	artifacts    []domain.ArtifactID
	artifactsErr error
	assessments  []fakesource.Entry[ArtifactScope, domain.ArtifactAssessment]
}

func setUpDeploymentCheck(t *testing.T, scopeToken DeploymentScope) (
	source.Source[DeploymentScope, domain.DeploymentCheck],
	*deploymentCheckController,
) {
	t.Helper()
	ctrl := &deploymentCheckController{}
	sut := buildWithFx[source.Source[DeploymentScope, domain.DeploymentCheck]](t,
		fx.Provide(scope.Scoped(deploymentCheckModule.produce, scope.WithName("deploymentCheck"))),
		fx.Supply(
			fakesource.Producing[EnvScope](t, scopeToken, &ctrl.env, &ctrl.envErr),
			fakesource.Producing(t, scopeToken, &ctrl.artifacts, &ctrl.artifactsErr),
			fakesource.ProducingEntries(t, &ctrl.assessments),
		),
	)
	return sut, ctrl
}

func TestDeploymentCheckBoundary_extractsEnvAndArtifacts(t *testing.T) {
	type boundaryOut struct {
		fx.In
		Env       source.Source[EnvScope, domain.Environment]
		Artifacts source.Source[DeploymentScope, []domain.ArtifactID]
	}
	out := buildWithFx[boundaryOut](t, boundaryInputsModule(), provideDeploymentCheck())

	s := DeploymentScope{
		Parent:    opaqueAuthorScope{},
		Env:       domain.EnvStaging,
		Artifacts: []domain.ArtifactID{"api@v1", "web@v1"},
	}
	ctx := scope.Enter(t.Context(), s)

	gotEnv, err := out.Env(ctx, s)
	if err != nil {
		t.Fatalf("Env: %v", err)
	}
	if diff := cmp.Diff(domain.EnvStaging, gotEnv); diff != "" {
		t.Fatalf("Env mismatch (-want +got):\n%s", diff)
	}

	gotArtifacts, err := out.Artifacts(ctx, s)
	if err != nil {
		t.Fatalf("Artifacts: %v", err)
	}
	if diff := cmp.Diff([]domain.ArtifactID{"api@v1", "web@v1"}, gotArtifacts); diff != "" {
		t.Fatalf("Artifacts mismatch (-want +got):\n%s", diff)
	}
}

func TestDeploymentCheckSource_buildsDeploymentCheckAndSeparatesParentLifetimes(t *testing.T) {
	parentAuthor := opaqueAuthorScope{}
	scopeToken := DeploymentScope{Parent: parentAuthor}
	sut, ctrl := setUpDeploymentCheck(t, scopeToken)
	ctrl.env = domain.EnvProd
	ctrl.artifacts = []domain.ArtifactID{"api@v1", "web@v1"}
	ctrl.assessments = []fakesource.Entry[ArtifactScope, domain.ArtifactAssessment]{
		{
			Scope: ArtifactScope{Author: parentAuthor, Env: scopeToken, Entity: ArtifactEntityScope{ID: "api@v1"}},
			Value: domain.ArtifactAssessment{
				ArtifactID: "api@v1",
				Digest:     "sha256:1",
				Allowed:    true,
				Verdicts:   []domain.PolicyVerdict{{Policy: "signature", Passed: true, Reason: "ok"}},
			},
		},
		{
			Scope: ArtifactScope{Author: parentAuthor, Env: scopeToken, Entity: ArtifactEntityScope{ID: "web@v1"}},
			Value: domain.ArtifactAssessment{
				ArtifactID: "web@v1",
				Digest:     "sha256:2",
				Allowed:    false,
				Verdicts: []domain.PolicyVerdict{
					{Policy: "freshness", Passed: true, Reason: "fresh"},
					{Policy: "signature", Passed: false, Reason: "prod requires signed artifacts"},
				},
			},
		},
	}

	ctx := scope.Enter(t.Context(), scopeToken)
	got, err := sut(ctx, scopeToken)
	if err != nil {
		t.Fatalf("sut: %v", err)
	}
	want := domain.DeploymentCheck{
		TargetEnv: domain.EnvProd,
		Allowed:   false,
		Assessments: []domain.ArtifactAssessment{
			{
				ArtifactID: "api@v1",
				Digest:     "sha256:1",
				Allowed:    true,
				Verdicts:   []domain.PolicyVerdict{{Policy: "signature", Passed: true, Reason: "ok"}},
			},
			{
				ArtifactID: "web@v1",
				Digest:     "sha256:2",
				Allowed:    false,
				Verdicts: []domain.PolicyVerdict{
					{Policy: "freshness", Passed: true, Reason: "fresh"},
					{Policy: "signature", Passed: false, Reason: "prod requires signed artifacts"},
				},
			},
		},
		BlockingReasons: []string{
			"web@v1 [signature]: prod requires signed artifacts",
		},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("DeploymentCheck mismatch (-want +got):\n%s", diff)
	}
}

func TestDeploymentCheckSource_propagatesUpstreamErrors(t *testing.T) {
	parentAuthor := opaqueAuthorScope{}
	scopeToken := DeploymentScope{Parent: parentAuthor}
	boom := errors.New("boom")
	cases := []struct {
		name         string
		envErr       error
		artifactsErr error
		assessErr    error
		wantErr      error
	}{
		{name: "env", envErr: boom, wantErr: boom},
		{name: "artifacts", artifactsErr: boom, wantErr: boom},
		{name: "assess", assessErr: boom, wantErr: boom},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sut, ctrl := setUpDeploymentCheck(t, scopeToken)
			ctrl.envErr = tc.envErr
			ctrl.artifactsErr = tc.artifactsErr
			ctrl.artifacts = []domain.ArtifactID{"api@v1"}
			ctrl.assessments = []fakesource.Entry[ArtifactScope, domain.ArtifactAssessment]{
				{Scope: ArtifactScope{Author: parentAuthor, Env: scopeToken, Entity: ArtifactEntityScope{ID: "api@v1"}}, Err: tc.assessErr},
			}

			ctx := scope.Enter(t.Context(), scopeToken)
			if _, err := sut(ctx, scopeToken); !errors.Is(err, tc.wantErr) {
				t.Fatalf("got err %v, want %v", err, tc.wantErr)
			}
		})
	}
}
