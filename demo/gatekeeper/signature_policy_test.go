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

type signatureController struct {
	sigCheck    domain.SignatureCheck
	sigCheckErr error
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
			fakesource.Producing(t, scopeToken.Entity, &ctrl.sigCheck, &ctrl.sigCheckErr),
			fakesource.Producing[EnvScope](t, scopeToken.Env, &ctrl.env, &ctrl.envErr),
			fakesource.Producing[AuthorScope](t, scopeToken.Author, &ctrl.trust, &ctrl.trustErr),
		),
	)
	return sut, ctrl
}

func TestSignaturePolicy_evaluatesVerdict(t *testing.T) {
	scopeToken := ArtifactScope{Author: opaqueAuthorScope{}, Env: opaqueEnvScope{}}
	cases := []struct {
		name  string
		sig   domain.SignatureCheck
		env   domain.Environment
		trust domain.TrustLevel
		want  domain.PolicyVerdict
	}{
		{
			name:  "valid ed25519 signature passes in prod for untrusted",
			sig:   domain.SignatureCheck{KeyID: "releng-2026", State: domain.SignatureValid},
			env:   domain.EnvProd,
			trust: domain.TrustUntrusted,
			want:  domain.PolicyVerdict{Policy: "signature", Passed: true, Reason: `verified ed25519 signature by key "releng-2026"`},
		},
		{
			name:  "untrusted signing key blocked even in dev",
			sig:   domain.SignatureCheck{KeyID: "rogue-key", State: domain.SignatureUntrustedKey},
			env:   domain.EnvDev,
			trust: domain.TrustMaintainer,
			want:  domain.PolicyVerdict{Policy: "signature", Passed: false, Reason: `untrusted signing key "rogue-key"`},
		},
		{
			name:  "invalid signature blocked even in dev",
			sig:   domain.SignatureCheck{KeyID: "releng-2026", State: domain.SignatureInvalid},
			env:   domain.EnvDev,
			trust: domain.TrustMaintainer,
			want:  domain.PolicyVerdict{Policy: "signature", Passed: false, Reason: `invalid ed25519 signature for key "releng-2026"`},
		},
		{
			name:  "unsigned blocked in prod even for maintainer",
			sig:   domain.SignatureCheck{State: domain.SignatureUnsigned},
			env:   domain.EnvProd,
			trust: domain.TrustMaintainer,
			want:  domain.PolicyVerdict{Policy: "signature", Passed: false, Reason: "prod requires signed artifacts"},
		},
		{
			name:  "unsigned blocked in staging for untrusted",
			sig:   domain.SignatureCheck{State: domain.SignatureUnsigned},
			env:   domain.EnvStaging,
			trust: domain.TrustUntrusted,
			want:  domain.PolicyVerdict{Policy: "signature", Passed: false, Reason: "unsigned staging release requires maintainer trust (have untrusted)"},
		},
		{
			name:  "unsigned blocked in staging for standard",
			sig:   domain.SignatureCheck{State: domain.SignatureUnsigned},
			env:   domain.EnvStaging,
			trust: domain.TrustStandard,
			want:  domain.PolicyVerdict{Policy: "signature", Passed: false, Reason: "unsigned staging release requires maintainer trust (have standard)"},
		},
		{
			name:  "unsigned blocked in staging for trusted",
			sig:   domain.SignatureCheck{State: domain.SignatureUnsigned},
			env:   domain.EnvStaging,
			trust: domain.TrustTrusted,
			want:  domain.PolicyVerdict{Policy: "signature", Passed: false, Reason: "unsigned staging release requires maintainer trust (have trusted)"},
		},
		{
			name:  "unsigned allowed in staging for maintainer",
			sig:   domain.SignatureCheck{State: domain.SignatureUnsigned},
			env:   domain.EnvStaging,
			trust: domain.TrustMaintainer,
			want:  domain.PolicyVerdict{Policy: "signature", Passed: true, Reason: "unsigned allowed in staging"},
		},
		{
			name:  "unsigned allowed in dev for untrusted",
			sig:   domain.SignatureCheck{State: domain.SignatureUnsigned},
			env:   domain.EnvDev,
			trust: domain.TrustUntrusted,
			want:  domain.PolicyVerdict{Policy: "signature", Passed: true, Reason: "unsigned allowed in dev"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sut, ctrl := setUpSignature(t, scopeToken)
			ctrl.sigCheck = tc.sig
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
	scopeToken := ArtifactScope{Author: opaqueAuthorScope{}, Env: opaqueEnvScope{}}
	boom := errors.New("boom")
	cases := []struct {
		name        string
		sigCheckErr error
		envErr      error
		trustErr    error
		wantErr     error
	}{
		{name: "sigCheck", sigCheckErr: boom, wantErr: boom},
		{name: "env", envErr: boom, wantErr: boom},
		{name: "trust", trustErr: boom, wantErr: boom},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sut, ctrl := setUpSignature(t, scopeToken)
			ctrl.sigCheckErr = tc.sigCheckErr
			ctrl.envErr = tc.envErr
			ctrl.trustErr = tc.trustErr

			ctx := scope.Enter(t.Context(), scopeToken)
			if _, err := sut(ctx, scopeToken); !errors.Is(err, tc.wantErr) {
				t.Fatalf("got err %v, want %v", err, tc.wantErr)
			}
		})
	}
}
