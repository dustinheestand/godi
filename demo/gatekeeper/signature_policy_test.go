package gatekeeper

import (
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"
	"go.uber.org/fx"

	"github.com/dustinheestand/godi/fakesource"
	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
	"github.com/dustinheestand/godi-demo/domain"
)

type signatureController struct {
	artifact    domain.ArtifactRecord
	artifactErr error
	env         domain.Environment
	envErr      error
	trust       domain.TrustLevel
	trustErr    error
}

func setUpSignature(t *testing.T, scopeToken ArtifactScope) (
	source.Source[ArtifactScope, domain.PolicyVerdict],
	*signatureController,
) {
	t.Helper()
	ctrl := &signatureController{}
	sut := buildPolicyWithFx(t,
		provideSignaturePolicy(),
		fx.Supply(
			fakesource.Producing(t, scopeToken, &ctrl.artifact, &ctrl.artifactErr),
			fakesource.Producing[GateScope](t, scopeToken.Parent, &ctrl.env, &ctrl.envErr),
			fakesource.Producing[AuthorScope](t, scopeToken.Parent, &ctrl.trust, &ctrl.trustErr),
		),
	)
	return sut, ctrl
}

func TestSignaturePolicy_evaluatesVerdict(t *testing.T) {
	scopeToken := ArtifactScope{Parent: opaqueGateScope{}}
	cases := []struct {
		name   string
		signed bool
		env    domain.Environment
		trust  domain.TrustLevel
		want   domain.PolicyVerdict
	}{
		{
			name:   "signed passes in prod for untrusted",
			signed: true,
			env:    domain.EnvProd,
			trust:  domain.TrustUntrusted,
			want:   domain.PolicyVerdict{Policy: "signature", Passed: true, Reason: "artifact is signed"},
		},
		{
			name:   "signed passes in staging",
			signed: true,
			env:    domain.EnvStaging,
			trust:  domain.TrustStandard,
			want:   domain.PolicyVerdict{Policy: "signature", Passed: true, Reason: "artifact is signed"},
		},
		{
			name:   "unsigned blocked in prod even for maintainer",
			signed: false,
			env:    domain.EnvProd,
			trust:  domain.TrustMaintainer,
			want:   domain.PolicyVerdict{Policy: "signature", Passed: false, Reason: "prod requires signed artifacts"},
		},
		{
			name:   "unsigned blocked in staging for untrusted",
			signed: false,
			env:    domain.EnvStaging,
			trust:  domain.TrustUntrusted,
			want:   domain.PolicyVerdict{Policy: "signature", Passed: false, Reason: "unsigned staging release requires maintainer trust (have untrusted)"},
		},
		{
			name:   "unsigned blocked in staging for standard",
			signed: false,
			env:    domain.EnvStaging,
			trust:  domain.TrustStandard,
			want:   domain.PolicyVerdict{Policy: "signature", Passed: false, Reason: "unsigned staging release requires maintainer trust (have standard)"},
		},
		{
			name:   "unsigned blocked in staging for trusted",
			signed: false,
			env:    domain.EnvStaging,
			trust:  domain.TrustTrusted,
			want:   domain.PolicyVerdict{Policy: "signature", Passed: false, Reason: "unsigned staging release requires maintainer trust (have trusted)"},
		},
		{
			name:   "unsigned allowed in staging for maintainer",
			signed: false,
			env:    domain.EnvStaging,
			trust:  domain.TrustMaintainer,
			want:   domain.PolicyVerdict{Policy: "signature", Passed: true, Reason: "unsigned allowed in staging"},
		},
		{
			name:   "unsigned allowed in dev for untrusted",
			signed: false,
			env:    domain.EnvDev,
			trust:  domain.TrustUntrusted,
			want:   domain.PolicyVerdict{Policy: "signature", Passed: true, Reason: "unsigned allowed in dev"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sut, ctrl := setUpSignature(t, scopeToken)
			ctrl.artifact = domain.ArtifactRecord{Signed: tc.signed}
			ctrl.env = tc.env
			ctrl.trust = tc.trust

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

func TestSignaturePolicy_propagatesUpstreamErrors(t *testing.T) {
	scopeToken := ArtifactScope{Parent: opaqueGateScope{}}
	boom := errors.New("boom")
	cases := []struct {
		name        string
		artifactErr error
		envErr      error
		trustErr    error
		wantErr     error
	}{
		{name: "artifact", artifactErr: boom, wantErr: boom},
		{name: "env", envErr: boom, wantErr: boom},
		{name: "trust", trustErr: boom, wantErr: boom},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sut, ctrl := setUpSignature(t, scopeToken)
			ctrl.artifactErr = tc.artifactErr
			ctrl.envErr = tc.envErr
			ctrl.trustErr = tc.trustErr

			ctx := scope.Enter(t.Context(), scopeToken)
			if _, err := sut(ctx, scopeToken); !errors.Is(err, tc.wantErr) {
				t.Fatalf("got err %v, want %v", err, tc.wantErr)
			}
		})
	}
}
