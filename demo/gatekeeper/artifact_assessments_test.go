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

type artifactAssessmentsController struct {
	artifacts    []domain.ArtifactID
	artifactsErr error
	assessments  []fakesource.Entry[ArtifactScope, domain.ArtifactAssessment]
}

func setUpArtifactAssessments(t *testing.T, scopeToken GateScope) (
	source.Source[GateScope, []domain.ArtifactAssessment],
	*artifactAssessmentsController,
) {
	t.Helper()
	ctrl := &artifactAssessmentsController{}
	sut := buildWithFx[source.Source[GateScope, []domain.ArtifactAssessment]](t,
		provideArtifactAssessments(),
		fx.Supply(
			fakesource.Producing(t, scopeToken, &ctrl.artifacts, &ctrl.artifactsErr),
			fakesource.ProducingEntries(t, &ctrl.assessments),
		),
	)
	return sut, ctrl
}

func TestArtifactAssessmentsSource_fansOutAcrossArtifactsInOrder(t *testing.T) {
	scopeToken := opaqueGateScope{}
	sut, ctrl := setUpArtifactAssessments(t, scopeToken)
	ctrl.artifacts = []domain.ArtifactID{"api@v1", "web@v1"}
	ctrl.assessments = []fakesource.Entry[ArtifactScope, domain.ArtifactAssessment]{
		{
			Scope: ArtifactScope{Author: scopeToken, Env: scopeToken, Entity: ArtifactEntityScope{ID: "api@v1"}},
			Value: domain.ArtifactAssessment{ArtifactID: "api@v1", Digest: "sha256:1", Allowed: true},
		},
		{
			Scope: ArtifactScope{Author: scopeToken, Env: scopeToken, Entity: ArtifactEntityScope{ID: "web@v1"}},
			Value: domain.ArtifactAssessment{ArtifactID: "web@v1", Digest: "sha256:2", Allowed: false},
		},
	}

	ctx := scope.Enter(t.Context(), scopeToken)
	got, err := sut(ctx, scopeToken)
	if err != nil {
		t.Fatalf("sut: %v", err)
	}
	want := []domain.ArtifactAssessment{
		{ArtifactID: "api@v1", Digest: "sha256:1", Allowed: true},
		{ArtifactID: "web@v1", Digest: "sha256:2", Allowed: false},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("assessments mismatch (-want +got):\n%s", diff)
	}
}

func TestArtifactAssessmentsSource_emptySliceReturnsNil(t *testing.T) {
	scopeToken := opaqueGateScope{}
	sut, _ := setUpArtifactAssessments(t, scopeToken)

	ctx := scope.Enter(t.Context(), scopeToken)
	got, err := sut(ctx, scopeToken)
	if err != nil {
		t.Fatalf("sut: %v", err)
	}
	if got != nil {
		t.Fatalf("got %v, want nil", got)
	}
}

func TestArtifactAssessmentsSource_propagatesUpstreamErrors(t *testing.T) {
	scopeToken := opaqueGateScope{}
	boom := errors.New("boom")

	t.Run("artifacts source error", func(t *testing.T) {
		sut, ctrl := setUpArtifactAssessments(t, scopeToken)
		ctrl.artifactsErr = boom

		ctx := scope.Enter(t.Context(), scopeToken)
		if _, err := sut(ctx, scopeToken); !errors.Is(err, boom) {
			t.Fatalf("got err %v, want %v", err, boom)
		}
	})

	t.Run("child assess error", func(t *testing.T) {
		sut, ctrl := setUpArtifactAssessments(t, scopeToken)
		ctrl.artifacts = []domain.ArtifactID{"api@v1"}
		ctrl.assessments = []fakesource.Entry[ArtifactScope, domain.ArtifactAssessment]{
			{Scope: ArtifactScope{Author: scopeToken, Env: scopeToken, Entity: ArtifactEntityScope{ID: "api@v1"}}, Err: boom},
		}

		ctx := scope.Enter(t.Context(), scopeToken)
		if _, err := sut(ctx, scopeToken); !errors.Is(err, boom) {
			t.Fatalf("got err %v, want %v", err, boom)
		}
	})
}
