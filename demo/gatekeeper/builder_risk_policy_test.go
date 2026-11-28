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

type builderRiskPolicyController struct {
	artifact    domain.ArtifactRecord
	artifactErr error
	env         domain.Environment
	envErr      error
	authorRisks []fakesource.Entry[AuthorEntityScope, domain.AuthorRiskScore]
}

func setUpBuilderRiskPolicy(t *testing.T, scopeToken ArtifactScope) (
	source.Source[ArtifactScope, domain.PolicyVerdict],
	*builderRiskPolicyController,
) {
	t.Helper()
	ctrl := &builderRiskPolicyController{}
	sut := buildPolicyWithFx(t,
		provideBuilderRiskPolicy(),
		fx.Supply(
			fakesource.Producing(t, scopeToken.Entity, &ctrl.artifact, &ctrl.artifactErr),
			fakesource.Producing(t, scopeToken.Env, &ctrl.env, &ctrl.envErr),
			fakesource.ProducingEntries(t, &ctrl.authorRisks),
		),
	)
	return sut, ctrl
}

func TestBuilderRiskPolicy_evaluatesProdThresholdAndSkipsNonProdOrEmptyBuilder(t *testing.T) {
	scopeToken := ArtifactScope{
		Author: opaqueAuthorScope{},
		Env:    opaqueEnvScope{},
		Entity: ArtifactEntityScope{ID: "api@v1"},
	}
	cases := []struct {
		name        string
		env         domain.Environment
		builtBy     domain.AuthorHandle
		builderRisk domain.AuthorRiskScore
		want        domain.PolicyVerdict
	}{
		{
			name:        "passes prod at risk 0",
			env:         domain.EnvProd,
			builtBy:     "alice",
			builderRisk: 0,
			want:        domain.PolicyVerdict{Policy: "artifact-builder-risk", Passed: true, Reason: "artifact builder risk score within prod limit"},
		},
		{
			name:        "passes prod at risk 49",
			env:         domain.EnvProd,
			builtBy:     "carol",
			builderRisk: 49,
			want:        domain.PolicyVerdict{Policy: "artifact-builder-risk", Passed: true, Reason: "artifact builder risk score within prod limit"},
		},
		{
			name:        "blocks prod at exact 50 boundary",
			env:         domain.EnvProd,
			builtBy:     "dave",
			builderRisk: 50,
			want:        domain.PolicyVerdict{Policy: "artifact-builder-risk", Passed: false, Reason: `artifact builder "dave" risk score 50 meets or exceeds prod limit 50`},
		},
		{
			name:        "blocks prod at risk 75",
			env:         domain.EnvProd,
			builtBy:     "bob",
			builderRisk: 75,
			want:        domain.PolicyVerdict{Policy: "artifact-builder-risk", Passed: false, Reason: `artifact builder "bob" risk score 75 meets or exceeds prod limit 50`},
		},
		{
			name:    "skips author risk lookup in staging",
			env:     domain.EnvStaging,
			builtBy: "bob",
			want:    domain.PolicyVerdict{Policy: "artifact-builder-risk", Passed: true, Reason: "artifact builder risk threshold enforced in prod only"},
		},
		{
			name:    "skips author risk lookup in dev",
			env:     domain.EnvDev,
			builtBy: "bob",
			want:    domain.PolicyVerdict{Policy: "artifact-builder-risk", Passed: true, Reason: "artifact builder risk threshold enforced in prod only"},
		},
		{
			name:    "passes prod when BuiltBy is empty without calling AuthorRisk",
			env:     domain.EnvProd,
			builtBy: "",
			want:    domain.PolicyVerdict{Policy: "artifact-builder-risk", Passed: true, Reason: "no artifact builder recorded"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sut, ctrl := setUpBuilderRiskPolicy(t, scopeToken)
			ctrl.env = tc.env
			ctrl.artifact = domain.ArtifactRecord{ID: "api@v1", BuiltBy: tc.builtBy}
			if tc.env == domain.EnvProd && tc.builtBy != "" {
				ctrl.authorRisks = []fakesource.Entry[AuthorEntityScope, domain.AuthorRiskScore]{
					{Scope: AuthorEntityScope{Handle: tc.builtBy}, Value: tc.builderRisk},
				}
			}

			ctx := scope.EnterKeyed[AuthorEntityScope](t.Context())
			ctx = scope.Enter(ctx, scopeToken)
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

func TestBuilderRiskPolicy_propagatesUpstreamErrors(t *testing.T) {
	scopeToken := ArtifactScope{
		Author: opaqueAuthorScope{},
		Env:    opaqueEnvScope{},
		Entity: ArtifactEntityScope{ID: "api@v1"},
	}
	boom := errors.New("boom")
	cases := []struct {
		name        string
		artifactErr error
		envErr      error
		authorErr   error
		wantErr     error
	}{
		{name: "artifact", artifactErr: boom, wantErr: boom},
		{name: "env", envErr: boom, wantErr: boom},
		{name: "author risk", authorErr: boom, wantErr: boom},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sut, ctrl := setUpBuilderRiskPolicy(t, scopeToken)
			ctrl.env = domain.EnvProd
			ctrl.artifact = domain.ArtifactRecord{ID: "api@v1", BuiltBy: "bob"}
			ctrl.artifactErr = tc.artifactErr
			ctrl.envErr = tc.envErr
			ctrl.authorRisks = []fakesource.Entry[AuthorEntityScope, domain.AuthorRiskScore]{
				{Scope: AuthorEntityScope{Handle: "bob"}, Err: tc.authorErr},
			}

			ctx := scope.EnterKeyed[AuthorEntityScope](t.Context())
			ctx = scope.Enter(ctx, scopeToken)
			if _, err := sut(ctx, scopeToken); !errors.Is(err, tc.wantErr) {
				t.Fatalf("got err %v, want %v", err, tc.wantErr)
			}
		})
	}
}
