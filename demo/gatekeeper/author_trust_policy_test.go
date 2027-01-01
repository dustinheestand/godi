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

type authorTrustPolicyController struct {
	author    domain.AuthorHandle
	authorErr error
	trust     domain.TrustLevel
	trustErr  error
	env       domain.Environment
	envErr    error
}

func setUpAuthorTrustPolicy(t *testing.T, scopeToken GateScope) (
	source.Source[GateScope, domain.PolicyVerdict],
	*authorTrustPolicyController,
) {
	t.Helper()
	ctrl := &authorTrustPolicyController{}
	sut := buildGatePolicyWithFx(t,
		provideAuthorTrustPolicy(),
		fx.Supply(
			fakesource.Producing[AuthorScope](t, scopeToken, &ctrl.author, &ctrl.authorErr),
			fakesource.Producing[AuthorScope](t, scopeToken, &ctrl.trust, &ctrl.trustErr),
			fakesource.Producing[EnvScope](t, scopeToken, &ctrl.env, &ctrl.envErr),
		),
	)
	return sut, ctrl
}

func TestAuthorTrustPolicy_evaluatesVerdict(t *testing.T) {
	scopeToken := opaqueGateScope{}
	cases := []struct {
		name  string
		trust domain.TrustLevel
		env   domain.Environment
		want  domain.PolicyVerdict
	}{
		{
			name:  "allows maintainer in prod",
			trust: domain.TrustMaintainer,
			env:   domain.EnvProd,
			want:  domain.PolicyVerdict{Policy: "author-trust", Passed: true, Reason: "author trust standing sufficient"},
		},
		{
			name:  "blocks untrusted author in prod",
			trust: domain.TrustUntrusted,
			env:   domain.EnvProd,
			want:  domain.PolicyVerdict{Policy: "author-trust", Passed: false, Reason: `author "alice" has untrusted standing for prod`},
		},
		{
			name:  "allows untrusted author in staging",
			trust: domain.TrustUntrusted,
			env:   domain.EnvStaging,
			want:  domain.PolicyVerdict{Policy: "author-trust", Passed: true, Reason: "author trust standing sufficient"},
		},
		{
			name:  "allows untrusted author in dev",
			trust: domain.TrustUntrusted,
			env:   domain.EnvDev,
			want:  domain.PolicyVerdict{Policy: "author-trust", Passed: true, Reason: "author trust standing sufficient"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sut, ctrl := setUpAuthorTrustPolicy(t, scopeToken)
			ctrl.author = "alice"
			ctrl.trust = tc.trust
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

func TestAuthorTrustPolicy_propagatesUpstreamErrors(t *testing.T) {
	scopeToken := opaqueGateScope{}
	boom := errors.New("boom")
	cases := []struct {
		name      string
		authorErr error
		trustErr  error
		envErr    error
		wantErr   error
	}{
		{name: "author", authorErr: boom, wantErr: boom},
		{name: "trust", trustErr: boom, wantErr: boom},
		{name: "env", envErr: boom, wantErr: boom},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sut, ctrl := setUpAuthorTrustPolicy(t, scopeToken)
			ctrl.authorErr = tc.authorErr
			ctrl.trustErr = tc.trustErr
			ctrl.envErr = tc.envErr

			ctx := scope.Enter(t.Context(), scopeToken)
			if _, err := sut(ctx, scopeToken); !errors.Is(err, tc.wantErr) {
				t.Fatalf("got err %v, want %v", err, tc.wantErr)
			}
		})
	}
}
