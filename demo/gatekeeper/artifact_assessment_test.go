package gatekeeper

import (
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"
	"go.uber.org/fx"

	"github.com/dustinheestand/godi/fakesource"
	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
	"github.com/dustinheestand/godi/demo/domain"
)

type artifactAssessmentController struct {
	artifact    domain.ArtifactRecord
	artifactErr error
	verdict1    domain.PolicyVerdict
	verdict1Err error
	verdict2    domain.PolicyVerdict
	verdict2Err error
}

func setUpArtifactAssessment(t *testing.T, scopeToken ArtifactScope) (
	source.Source[ArtifactScope, domain.ArtifactAssessment],
	*artifactAssessmentController,
) {
	t.Helper()
	ctrl := &artifactAssessmentController{}
	sut := buildWithFx[source.Source[ArtifactScope, domain.ArtifactAssessment]](t,
		provideArtifactAssessment(),
		fx.Supply(fakesource.Producing(t, scopeToken.Entity, &ctrl.artifact, &ctrl.artifactErr)),
		supplyArtifactPolicy(fakesource.Producing(t, scopeToken, &ctrl.verdict1, &ctrl.verdict1Err)),
		supplyArtifactPolicy(fakesource.Producing(t, scopeToken, &ctrl.verdict2, &ctrl.verdict2Err)),
	)
	return sut, ctrl
}

func TestArtifactAssessmentSource_buildsAssessment(t *testing.T) {
	scopeToken := ArtifactScope{}
	sut, ctrl := setUpArtifactAssessment(t, scopeToken)
	ctrl.artifact = domain.ArtifactRecord{ID: "api@v1", Digest: "sha256:abc"}
	ctrl.verdict1 = domain.PolicyVerdict{Policy: "p2", Passed: true, Reason: "ok2"}
	ctrl.verdict2 = domain.PolicyVerdict{Policy: "p1", Passed: true, Reason: "ok1"}

	ctx := scope.Enter(t.Context(), scopeToken)
	got, err := sut(ctx, scopeToken)
	if err != nil {
		t.Fatalf("sut: %v", err)
	}
	want := domain.ArtifactAssessment{
		ArtifactID: "api@v1",
		Digest:     "sha256:abc",
		Verdicts: []domain.PolicyVerdict{
			{Policy: "p1", Passed: true, Reason: "ok1"},
			{Policy: "p2", Passed: true, Reason: "ok2"},
		},
		Allowed: true,
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("ArtifactAssessment mismatch (-want +got):\n%s", diff)
	}
}

func TestArtifactAssessmentSource_aggregatesPolicyVerdicts(t *testing.T) {
	scopeToken := ArtifactScope{}
	cases := []struct {
		name         string
		verdict1     domain.PolicyVerdict
		verdict2     domain.PolicyVerdict
		wantAllowed  bool
		wantVerdicts []domain.PolicyVerdict
	}{
		{
			name:        "allowed when all policy plugins pass and sorts verdicts by policy name",
			verdict1:    domain.PolicyVerdict{Policy: "p2", Passed: true, Reason: "ok2"},
			verdict2:    domain.PolicyVerdict{Policy: "p1", Passed: true, Reason: "ok1"},
			wantAllowed: true,
			wantVerdicts: []domain.PolicyVerdict{
				{Policy: "p1", Passed: true, Reason: "ok1"},
				{Policy: "p2", Passed: true, Reason: "ok2"},
			},
		},
		{
			name:        "blocked when a policy plugin fails",
			verdict1:    domain.PolicyVerdict{Policy: "p1", Passed: true, Reason: "ok1"},
			verdict2:    domain.PolicyVerdict{Policy: "p2", Passed: false, Reason: "failed"},
			wantAllowed: false,
			wantVerdicts: []domain.PolicyVerdict{
				{Policy: "p1", Passed: true, Reason: "ok1"},
				{Policy: "p2", Passed: false, Reason: "failed"},
			},
		},
		{
			name:        "blocked when multiple policy plugins fail",
			verdict1:    domain.PolicyVerdict{Policy: "p1", Passed: false, Reason: "bad1"},
			verdict2:    domain.PolicyVerdict{Policy: "p2", Passed: false, Reason: "bad2"},
			wantAllowed: false,
			wantVerdicts: []domain.PolicyVerdict{
				{Policy: "p1", Passed: false, Reason: "bad1"},
				{Policy: "p2", Passed: false, Reason: "bad2"},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sut, ctrl := setUpArtifactAssessment(t, scopeToken)
			ctrl.verdict1 = tc.verdict1
			ctrl.verdict2 = tc.verdict2

			ctx := scope.Enter(t.Context(), scopeToken)
			got, err := sut(ctx, scopeToken)
			if err != nil {
				t.Fatalf("sut: %v", err)
			}
			if got.Allowed != tc.wantAllowed {
				t.Fatalf("Allowed = %t, want %t", got.Allowed, tc.wantAllowed)
			}
			if diff := cmp.Diff(tc.wantVerdicts, got.Verdicts); diff != "" {
				t.Fatalf("Verdicts mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestArtifactAssessmentSource_noPolicyPluginsRegistered(t *testing.T) {
	scopeToken := ArtifactScope{}
	art := domain.ArtifactRecord{ID: "api@v1", Digest: "sha256:empty"}
	sut := buildWithFx[source.Source[ArtifactScope, domain.ArtifactAssessment]](t,
		provideArtifactAssessment(),
		fx.Supply(fakesource.Producing(t, scopeToken.Entity, &art, nil)),
	)

	ctx := scope.Enter(t.Context(), scopeToken)
	got, err := sut(ctx, scopeToken)
	if err != nil {
		t.Fatalf("sut: %v", err)
	}
	want := domain.ArtifactAssessment{
		ArtifactID: "api@v1",
		Digest:     "sha256:empty",
		Allowed:    true,
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("ArtifactAssessment mismatch (-want +got):\n%s", diff)
	}
}

func TestArtifactAssessmentSource_propagatesUpstreamErrors(t *testing.T) {
	scopeToken := ArtifactScope{}
	boom := errors.New("boom")
	cases := []struct {
		name        string
		artifactErr error
		verdict1Err error
		verdict2Err error
		wantErr     error
	}{
		{name: "artifact", artifactErr: boom, wantErr: boom},
		{name: "first policy", verdict1Err: boom, wantErr: boom},
		{name: "second policy", verdict2Err: boom, wantErr: boom},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sut, ctrl := setUpArtifactAssessment(t, scopeToken)
			ctrl.artifactErr = tc.artifactErr
			ctrl.verdict1Err = tc.verdict1Err
			ctrl.verdict2Err = tc.verdict2Err

			ctx := scope.Enter(t.Context(), scopeToken)
			if _, err := sut(ctx, scopeToken); !errors.Is(err, tc.wantErr) {
				t.Fatalf("got err %v, want %v", err, tc.wantErr)
			}
		})
	}
}
