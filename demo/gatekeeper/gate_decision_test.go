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

type gateDecisionController struct {
	author       domain.AuthorHandle
	authorErr    error
	trust        domain.TrustLevel
	trustErr     error
	env          domain.Environment
	envErr       error
	artifacts    []domain.ArtifactID
	artifactsErr error
	caller       domain.Caller
	callerErr    error
	assessments  []fakesource.Entry[ArtifactScope, domain.ArtifactAssessment]
}

func setUpGateDecision(t *testing.T, scopeToken GateScope) (
	source.Source[GateScope, domain.GateDecision],
	*gateDecisionController,
) {
	t.Helper()
	ctrl := &gateDecisionController{}
	sut := buildWithFx[source.Source[GateScope, domain.GateDecision]](t,
		provideGateDecision(),
		fx.Supply(
			fakesource.Producing[AuthorScope](t, scopeToken, &ctrl.author, &ctrl.authorErr),
			fakesource.Producing[AuthorScope](t, scopeToken, &ctrl.trust, &ctrl.trustErr),
			fakesource.Producing(t, scopeToken, &ctrl.env, &ctrl.envErr),
			fakesource.Producing(t, scopeToken, &ctrl.artifacts, &ctrl.artifactsErr),
			fakesource.Ambient(t, &ctrl.caller, &ctrl.callerErr),
			fakesource.ProducingEntries(t, &ctrl.assessments),
		),
	)
	return sut, ctrl
}

func TestGateDecisionSource_buildsDecision(t *testing.T) {
	scopeToken := opaqueGateScope{}
	sut, ctrl := setUpGateDecision(t, scopeToken)
	ctrl.author = "alice"
	ctrl.trust = domain.TrustMaintainer
	ctrl.env = domain.EnvProd
	ctrl.artifacts = []domain.ArtifactID{"api@v1", "web@v1"}
	ctrl.caller = domain.Caller{Subject: "ci-bot", Team: "platform"}
	ctrl.assessments = []fakesource.Entry[ArtifactScope, domain.ArtifactAssessment]{
		{
			Scope: ArtifactScope{Parent: scopeToken, ArtifactID: "api@v1"},
			Value: domain.ArtifactAssessment{ArtifactID: "api@v1", Digest: "sha256:1", Allowed: true},
		},
		{
			Scope: ArtifactScope{Parent: scopeToken, ArtifactID: "web@v1"},
			Value: domain.ArtifactAssessment{ArtifactID: "web@v1", Digest: "sha256:2", Allowed: true},
		},
	}

	ctx := scope.Enter(t.Context(), scopeToken)
	got, err := sut(ctx, scopeToken)
	if err != nil {
		t.Fatalf("sut: %v", err)
	}
	want := domain.GateDecision{
		Allowed:        true,
		TargetEnv:      domain.EnvProd,
		Initiator:      "alice",
		InitiatorTrust: domain.TrustMaintainer,
		RequestedBy:    domain.Caller{Subject: "ci-bot", Team: "platform"},
		Assessments: []domain.ArtifactAssessment{
			{ArtifactID: "api@v1", Digest: "sha256:1", Allowed: true},
			{ArtifactID: "web@v1", Digest: "sha256:2", Allowed: true},
		},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("GateDecision mismatch (-want +got):\n%s", diff)
	}
}

func TestGateDecisionSource_authorTrustAndEnvironment(t *testing.T) {
	scopeToken := opaqueGateScope{}
	cases := []struct {
		name                string
		trust               domain.TrustLevel
		env                 domain.Environment
		wantAllowed         bool
		wantBlockingReasons []string
	}{
		{
			name:        "allows maintainer in prod",
			trust:       domain.TrustMaintainer,
			env:         domain.EnvProd,
			wantAllowed: true,
		},
		{
			name:                "blocks untrusted author in prod",
			trust:               domain.TrustUntrusted,
			env:                 domain.EnvProd,
			wantAllowed:         false,
			wantBlockingReasons: []string{`author "alice" has untrusted standing for prod`},
		},
		{
			name:        "allows untrusted author in staging",
			trust:       domain.TrustUntrusted,
			env:         domain.EnvStaging,
			wantAllowed: true,
		},
		{
			name:        "allows untrusted author in dev",
			trust:       domain.TrustUntrusted,
			env:         domain.EnvDev,
			wantAllowed: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sut, ctrl := setUpGateDecision(t, scopeToken)
			ctrl.author = "alice"
			ctrl.trust = tc.trust
			ctrl.env = tc.env

			ctx := scope.Enter(t.Context(), scopeToken)
			got, err := sut(ctx, scopeToken)
			if err != nil {
				t.Fatalf("sut: %v", err)
			}
			if got.Allowed != tc.wantAllowed {
				t.Fatalf("Allowed = %t, want %t", got.Allowed, tc.wantAllowed)
			}
			if diff := cmp.Diff(tc.wantBlockingReasons, got.BlockingReasons); diff != "" {
				t.Fatalf("BlockingReasons mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestGateDecisionSource_aggregatesArtifactAssessments(t *testing.T) {
	scopeToken := opaqueGateScope{}
	cases := []struct {
		name                string
		artifacts           []domain.ArtifactID
		assessments         []fakesource.Entry[ArtifactScope, domain.ArtifactAssessment]
		wantAllowed         bool
		wantAssessments     []domain.ArtifactAssessment
		wantBlockingReasons []string
	}{
		{
			name:        "empty artifact list allowed",
			artifacts:   nil,
			wantAllowed: true,
		},
		{
			name:      "all passing artifacts allowed in order",
			artifacts: []domain.ArtifactID{"api@v1", "web@v1"},
			assessments: []fakesource.Entry[ArtifactScope, domain.ArtifactAssessment]{
				{
					Scope: ArtifactScope{Parent: scopeToken, ArtifactID: "api@v1"},
					Value: domain.ArtifactAssessment{ArtifactID: "api@v1", Allowed: true},
				},
				{
					Scope: ArtifactScope{Parent: scopeToken, ArtifactID: "web@v1"},
					Value: domain.ArtifactAssessment{ArtifactID: "web@v1", Allowed: true},
				},
			},
			wantAllowed: true,
			wantAssessments: []domain.ArtifactAssessment{
				{ArtifactID: "api@v1", Allowed: true},
				{ArtifactID: "web@v1", Allowed: true},
			},
		},
		{
			name:      "collects blocking reasons from all failing verdicts across artifacts",
			artifacts: []domain.ArtifactID{"api@v1", "web@v1"},
			assessments: []fakesource.Entry[ArtifactScope, domain.ArtifactAssessment]{
				{
					Scope: ArtifactScope{Parent: scopeToken, ArtifactID: "api@v1"},
					Value: domain.ArtifactAssessment{
						ArtifactID: "api@v1",
						Allowed:    false,
						Verdicts: []domain.PolicyVerdict{
							{Policy: "signature", Passed: false, Reason: "unsigned"},
							{Policy: "freshness", Passed: true, Reason: "fresh"},
						},
					},
				},
				{
					Scope: ArtifactScope{Parent: scopeToken, ArtifactID: "web@v1"},
					Value: domain.ArtifactAssessment{
						ArtifactID: "web@v1",
						Allowed:    false,
						Verdicts: []domain.PolicyVerdict{
							{Policy: "vulnerabilities", Passed: false, Reason: "1 critical"},
						},
					},
				},
			},
			wantAllowed: false,
			wantAssessments: []domain.ArtifactAssessment{
				{
					ArtifactID: "api@v1",
					Allowed:    false,
					Verdicts: []domain.PolicyVerdict{
						{Policy: "signature", Passed: false, Reason: "unsigned"},
						{Policy: "freshness", Passed: true, Reason: "fresh"},
					},
				},
				{
					ArtifactID: "web@v1",
					Allowed:    false,
					Verdicts: []domain.PolicyVerdict{
						{Policy: "vulnerabilities", Passed: false, Reason: "1 critical"},
					},
				},
			},
			wantBlockingReasons: []string{
				"api@v1 [signature]: unsigned",
				"web@v1 [vulnerabilities]: 1 critical",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sut, ctrl := setUpGateDecision(t, scopeToken)
			ctrl.artifacts = tc.artifacts
			ctrl.assessments = tc.assessments

			ctx := scope.Enter(t.Context(), scopeToken)
			got, err := sut(ctx, scopeToken)
			if err != nil {
				t.Fatalf("sut: %v", err)
			}
			if got.Allowed != tc.wantAllowed {
				t.Fatalf("Allowed = %t, want %t", got.Allowed, tc.wantAllowed)
			}
			if diff := cmp.Diff(tc.wantAssessments, got.Assessments); diff != "" {
				t.Fatalf("Assessments mismatch (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff(tc.wantBlockingReasons, got.BlockingReasons); diff != "" {
				t.Fatalf("BlockingReasons mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestGateDecisionSource_propagatesUpstreamErrors(t *testing.T) {
	scopeToken := opaqueGateScope{}
	boom := errors.New("boom")
	cases := []struct {
		name         string
		authorErr    error
		trustErr     error
		envErr       error
		artifactsErr error
		callerErr    error
		assessErr    error
		wantErr      error
	}{
		{name: "author", authorErr: boom, wantErr: boom},
		{name: "trust", trustErr: boom, wantErr: boom},
		{name: "env", envErr: boom, wantErr: boom},
		{name: "artifacts", artifactsErr: boom, wantErr: boom},
		{name: "caller", callerErr: boom, wantErr: boom},
		{name: "assess", assessErr: boom, wantErr: boom},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sut, ctrl := setUpGateDecision(t, scopeToken)
			ctrl.artifacts = []domain.ArtifactID{"api@v1"}
			ctrl.authorErr = tc.authorErr
			ctrl.trustErr = tc.trustErr
			ctrl.envErr = tc.envErr
			ctrl.artifactsErr = tc.artifactsErr
			ctrl.callerErr = tc.callerErr
			ctrl.assessments = []fakesource.Entry[ArtifactScope, domain.ArtifactAssessment]{
				{
					Scope: ArtifactScope{Parent: scopeToken, ArtifactID: "api@v1"},
					Err:   tc.assessErr,
				},
			}

			ctx := scope.Enter(t.Context(), scopeToken)
			if _, err := sut(ctx, scopeToken); !errors.Is(err, tc.wantErr) {
				t.Fatalf("got err %v, want %v", err, tc.wantErr)
			}
		})
	}
}
