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
	"github.com/dustinheestand/godi-demo/collab/registry"
	"github.com/dustinheestand/godi-demo/collab/registry/registrytest"
	"github.com/dustinheestand/godi-demo/domain"
)

type artifactRecordController struct {
	artifactID    domain.ArtifactID
	artifactIDErr error
	registry      *registrytest.Controller
}

func setUpArtifactRecord(t *testing.T, scopeToken ArtifactScope) (
	source.Source[ArtifactScope, domain.ArtifactRecord],
	*artifactRecordController,
) {
	t.Helper()
	reg, regCtrl := registrytest.New(t)
	ctrl := &artifactRecordController{registry: regCtrl}
	sut := buildWithFx[source.Source[ArtifactScope, domain.ArtifactRecord]](t,
		provideArtifactRecord(),
		fx.Supply(reg, fakesource.Producing(t, scopeToken, &ctrl.artifactID, &ctrl.artifactIDErr)),
	)
	return sut, ctrl
}

func TestArtifactRecordSource_looksUpSeededArtifact(t *testing.T) {
	scopeToken := ArtifactScope{}
	sut, ctrl := setUpArtifactRecord(t, scopeToken)
	want := domain.ArtifactRecord{
		ID:        "api@v1",
		Digest:    "sha256:abc",
		CommitSHA: "deadbeef",
		Signed:    true,
		CreatedAt: time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC),
	}
	ctrl.artifactID = "api@v1"
	ctrl.registry.SeedArtifact(want)

	ctx := scope.Enter(t.Context(), scopeToken)
	got, err := sut(ctx, scopeToken)
	if err != nil {
		t.Fatalf("sut: %v", err)
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("ArtifactRecord mismatch (-want +got):\n%s", diff)
	}
}

func TestArtifactRecordSource_notFoundForUnknownArtifact(t *testing.T) {
	scopeToken := ArtifactScope{}
	sut, ctrl := setUpArtifactRecord(t, scopeToken)
	ctrl.artifactID = "missing@v0"

	ctx := scope.Enter(t.Context(), scopeToken)
	if _, err := sut(ctx, scopeToken); !errors.Is(err, registry.ErrNotFound) {
		t.Fatalf("got err %v, want registry.ErrNotFound", err)
	}
}

func TestArtifactRecordSource_propagatesArtifactIDErrorWithoutCallingRegistry(t *testing.T) {
	scopeToken := ArtifactScope{}
	sut, ctrl := setUpArtifactRecord(t, scopeToken)
	boom := errors.New("id source error")
	ctrl.artifactID = "api@v1"
	ctrl.artifactIDErr = boom

	ctx := scope.Enter(t.Context(), scopeToken)
	if _, err := sut(ctx, scopeToken); !errors.Is(err, boom) {
		t.Fatalf("got err %v, want %v", err, boom)
	}
	if ctrl.registry.ArtifactLookupCount("api@v1") != 0 {
		t.Fatalf("expected 0 registry calls, got %d", ctrl.registry.ArtifactLookupCount("api@v1"))
	}
}

func TestArtifactRecordSource_propagatesRegistryBackendError(t *testing.T) {
	scopeToken := ArtifactScope{}
	sut, ctrl := setUpArtifactRecord(t, scopeToken)
	backendErr := errors.New("backend unavailable")
	ctrl.artifactID = "api@v1"
	ctrl.registry.FailArtifactLookups(backendErr)

	ctx := scope.Enter(t.Context(), scopeToken)
	if _, err := sut(ctx, scopeToken); !errors.Is(err, backendErr) {
		t.Fatalf("got err %v, want %v", err, backendErr)
	}
}
