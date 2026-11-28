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

type riskPolicyController struct {
	risk    domain.AuthorRiskScore
	riskErr error
	env     domain.Environment
	envErr  error
}

func setUpRiskPolicy(t *testing.T, scopeToken GateScope) (
	source.Source[GateScope, domain.PolicyVerdict],
	*riskPolicyController,
) {
	t.Helper()
	ctrl := &riskPolicyController{}
	sut := buildGatePolicyWithFx(t,
		provideAuthorRiskPolicy(),
		fx.Supply(
			fakesource.Producing[AuthorScope](t, scopeToken, &ctrl.risk, &ctrl.riskErr),
			fakesource.Producing[EnvScope](t, scopeToken, &ctrl.env, &ctrl.envErr),
		),
	)
	return sut, ctrl
}

func TestAuthorRiskPolicy_evaluatesVerdict(t *testing.T) {
	scopeToken := opaqueGateScope{}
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
	scopeToken := opaqueGateScope{}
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
