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

type gateDecisionController struct {
	author         domain.AuthorHandle
	authorErr      error
	trust          domain.TrustLevel
	trustErr       error
	env            domain.Environment
	envErr         error
	caller         domain.Caller
	callerErr      error
	gateVerdict1   domain.PolicyVerdict
	gateVerdict1Er error
	gateVerdict2   domain.PolicyVerdict
	gateVerdict2Er error
	assessments    []domain.ArtifactAssessment
	assessmentsErr error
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
			fakesource.Producing[EnvScope](t, scopeToken, &ctrl.env, &ctrl.envErr),
			fakesource.Ambient(t, &ctrl.caller, &ctrl.callerErr),
			fakesource.Producing(t, scopeToken, &ctrl.assessments, &ctrl.assessmentsErr),
		),
		supplyGatePolicy(fakesource.Producing(t, scopeToken, &ctrl.gateVerdict1, &ctrl.gateVerdict1Er)),
		supplyGatePolicy(fakesource.Producing(t, scopeToken, &ctrl.gateVerdict2, &ctrl.gateVerdict2Er)),
	)
	return sut, ctrl
}

func TestGateDecisionSource_buildsDecision(t *testing.T) {
	scopeToken := opaqueGateScope{}
	sut, ctrl := setUpGateDecision(t, scopeToken)
	ctrl.author = "alice"
	ctrl.trust = domain.TrustMaintainer
	ctrl.env = domain.EnvProd
	ctrl.caller = domain.Caller{Subject: "ci-bot", Team: "platform"}
	ctrl.gateVerdict1 = domain.PolicyVerdict{Policy: "freeze-window", Passed: true, Reason: "no freeze"}
	ctrl.gateVerdict2 = domain.PolicyVerdict{Policy: "author-risk", Passed: true, Reason: "ok"}
	ctrl.assessments = []domain.ArtifactAssessment{
		{ArtifactID: "api@v1", Digest: "sha256:1", Allowed: true},
		{ArtifactID: "web@v1", Digest: "sha256:2", Allowed: true},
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
		GateVerdicts: []domain.PolicyVerdict{
			{Policy: "author-risk", Passed: true, Reason: "ok"},
			{Policy: "freeze-window", Passed: true, Reason: "no freeze"},
		},
		Assessments: []domain.ArtifactAssessment{
			{ArtifactID: "api@v1", Digest: "sha256:1", Allowed: true},
			{ArtifactID: "web@v1", Digest: "sha256:2", Allowed: true},
		},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("GateDecision mismatch (-want +got):\n%s", diff)
	}
}

func TestGateDecisionSource_aggregatesGateAndArtifactVerdicts(t *testing.T) {
	scopeToken := opaqueGateScope{}
	cases := []struct {
		name                string
		gate1               domain.PolicyVerdict
		gate2               domain.PolicyVerdict
		assessments         []domain.ArtifactAssessment
		wantAllowed         bool
		wantBlockingReasons []string
	}{
		{
			name:        "all gate and artifact policies pass",
			gate1:       domain.PolicyVerdict{Policy: "freeze-window", Passed: true, Reason: "ok"},
			gate2:       domain.PolicyVerdict{Policy: "author-risk", Passed: true, Reason: "ok"},
			assessments: []domain.ArtifactAssessment{{ArtifactID: "api@v1", Allowed: true}},
			wantAllowed: true,
		},
		{
			name:        "failing gate policy blocks once regardless of artifact count",
			gate1:       domain.PolicyVerdict{Policy: "freeze-window", Passed: false, Reason: "holiday freeze"},
			gate2:       domain.PolicyVerdict{Policy: "author-risk", Passed: true, Reason: "ok"},
			assessments: []domain.ArtifactAssessment{{ArtifactID: "api@v1", Allowed: true}, {ArtifactID: "web@v1", Allowed: true}},
			wantAllowed: false,
			wantBlockingReasons: []string{
				"[freeze-window]: holiday freeze",
			},
		},
		{
			name:  "collects sorted gate blockers followed by artifact blockers",
			gate1: domain.PolicyVerdict{Policy: "freeze-window", Passed: false, Reason: "freeze"},
			gate2: domain.PolicyVerdict{Policy: "author-risk", Passed: false, Reason: "high risk"},
			assessments: []domain.ArtifactAssessment{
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
			wantAllowed: false,
			wantBlockingReasons: []string{
				"[author-risk]: high risk",
				"[freeze-window]: freeze",
				"api@v1 [signature]: unsigned",
				"web@v1 [vulnerabilities]: 1 critical",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sut, ctrl := setUpGateDecision(t, scopeToken)
			ctrl.gateVerdict1 = tc.gate1
			ctrl.gateVerdict2 = tc.gate2
			ctrl.assessments = tc.assessments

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

func TestGateDecisionSource_propagatesUpstreamErrors(t *testing.T) {
	scopeToken := opaqueGateScope{}
	boom := errors.New("boom")
	cases := []struct {
		name           string
		authorErr      error
		trustErr       error
		envErr         error
		callerErr      error
		gatePolicyErr  error
		assessmentsErr error
		wantErr        error
	}{
		{name: "author", authorErr: boom, wantErr: boom},
		{name: "trust", trustErr: boom, wantErr: boom},
		{name: "env", envErr: boom, wantErr: boom},
		{name: "caller", callerErr: boom, wantErr: boom},
		{name: "gate policy", gatePolicyErr: boom, wantErr: boom},
		{name: "assessments", assessmentsErr: boom, wantErr: boom},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sut, ctrl := setUpGateDecision(t, scopeToken)
			ctrl.authorErr = tc.authorErr
			ctrl.trustErr = tc.trustErr
			ctrl.envErr = tc.envErr
			ctrl.callerErr = tc.callerErr
			ctrl.gateVerdict1Er = tc.gatePolicyErr
			ctrl.assessmentsErr = tc.assessmentsErr

			ctx := scope.Enter(t.Context(), scopeToken)
			if _, err := sut(ctx, scopeToken); !errors.Is(err, tc.wantErr) {
				t.Fatalf("got err %v, want %v", err, tc.wantErr)
			}
		})
	}
}
