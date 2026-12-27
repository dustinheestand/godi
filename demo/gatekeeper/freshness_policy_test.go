package gatekeeper

import (
	"errors"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"go.uber.org/fx"

	"github.com/dustinheestand/godi/fakesource"
	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
	"github.com/dustinheestand/godi-demo/domain"
)

type freshnessController struct {
	artifact    domain.ArtifactRecord
	artifactErr error
	env         domain.Environment
	envErr      error
	now         time.Time
	nowErr      error
}

func setUpFreshness(t *testing.T, scopeToken ArtifactScope, maxAge time.Duration) (
	source.Source[ArtifactScope, domain.PolicyVerdict],
	*freshnessController,
) {
	t.Helper()
	ctrl := &freshnessController{}
	sut := buildPolicyWithFx(t,
		provideFreshnessPolicy(),
		fx.Supply(
			fakesource.Producing(t, scopeToken, &ctrl.artifact, &ctrl.artifactErr),
			fakesource.Producing[GateScope](t, scopeToken.Parent, &ctrl.env, &ctrl.envErr),
			fakesource.Ambient(t, &ctrl.now, &ctrl.nowErr),
			FreshnessConfig{MaxProdAge: maxAge},
		),
	)
	return sut, ctrl
}

func TestFreshnessPolicy_evaluatesVerdict(t *testing.T) {
	scopeToken := ArtifactScope{Parent: opaqueGateScope{}}
	base := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name string
		env  domain.Environment
		age  time.Duration
		want domain.PolicyVerdict
	}{
		{
			name: "fresh artifact passes in prod",
			env:  domain.EnvProd,
			age:  12 * time.Hour,
			want: domain.PolicyVerdict{Policy: "freshness", Passed: true, Reason: "artifact is fresh"},
		},
		{
			name: "artifact at exact MaxProdAge boundary passes in prod",
			env:  domain.EnvProd,
			age:  24 * time.Hour,
			want: domain.PolicyVerdict{Policy: "freshness", Passed: true, Reason: "artifact is fresh"},
		},
		{
			name: "stale artifact just past MaxProdAge fails in prod",
			env:  domain.EnvProd,
			age:  24*time.Hour + time.Second,
			want: domain.PolicyVerdict{Policy: "freshness", Passed: false, Reason: "artifact age 24h0m0s exceeds max 24h0m0s"},
		},
		{
			name: "stale artifact well past MaxProdAge fails in prod",
			env:  domain.EnvProd,
			age:  30 * time.Hour,
			want: domain.PolicyVerdict{Policy: "freshness", Passed: false, Reason: "artifact age 30h0m0s exceeds max 24h0m0s"},
		},
		{
			name: "stale artifact passes in staging",
			env:  domain.EnvStaging,
			age:  72 * time.Hour,
			want: domain.PolicyVerdict{Policy: "freshness", Passed: true, Reason: "freshness enforced in prod only"},
		},
		{
			name: "stale artifact passes in dev",
			env:  domain.EnvDev,
			age:  72 * time.Hour,
			want: domain.PolicyVerdict{Policy: "freshness", Passed: true, Reason: "freshness enforced in prod only"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sut, ctrl := setUpFreshness(t, scopeToken, 24*time.Hour)
			ctrl.env = tc.env
			ctrl.artifact = domain.ArtifactRecord{CreatedAt: base}
			ctrl.now = base.Add(tc.age)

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

func TestFreshnessPolicy_propagatesUpstreamErrors(t *testing.T) {
	scopeToken := ArtifactScope{Parent: opaqueGateScope{}}
	boom := errors.New("boom")
	cases := []struct {
		name        string
		artifactErr error
		envErr      error
		nowErr      error
		wantErr     error
	}{
		{name: "artifact", artifactErr: boom, wantErr: boom},
		{name: "env", envErr: boom, wantErr: boom},
		{name: "now", nowErr: boom, wantErr: boom},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sut, ctrl := setUpFreshness(t, scopeToken, 24*time.Hour)
			ctrl.artifactErr = tc.artifactErr
			ctrl.envErr = tc.envErr
			ctrl.nowErr = tc.nowErr

			ctx := scope.Enter(t.Context(), scopeToken)
			if _, err := sut(ctx, scopeToken); !errors.Is(err, tc.wantErr) {
				t.Fatalf("got err %v, want %v", err, tc.wantErr)
			}
		})
	}
}
