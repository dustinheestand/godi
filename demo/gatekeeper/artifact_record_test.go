package gatekeeper

import (
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"go.uber.org/fx"

	"github.com/dustinheestand/godi/demo/collab/artifacts"
	"github.com/dustinheestand/godi/demo/collab/artifacts/artifactstest"
	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/fakesource"
	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
)

type artifactRecordController struct {
	artifactID    domain.ArtifactID
	artifactIDErr error
	artifacts     *artifactstest.Controller
}

func setUpArtifactRecord(t *testing.T, scopeToken ArtifactEntityScope) (
	source.Source[ArtifactEntityScope, domain.ArtifactRecord],
	*artifactRecordController,
) {
	t.Helper()
	artMod, artCtrl := artifactstest.Module(t)
	ctrl := &artifactRecordController{artifacts: artCtrl}
	sut := buildWithFx[source.Source[ArtifactEntityScope, domain.ArtifactRecord]](t,
		provideArtifactRecord(),
		artMod,
		fx.Supply(&http.Client{}, fakesource.Producing(t, scopeToken, &ctrl.artifactID, &ctrl.artifactIDErr)),
	)
	return sut, ctrl
}

func TestArtifactRecordSource_looksUpSeededArtifact(t *testing.T) {
	scopeToken := ArtifactEntityScope{}
	sut, ctrl := setUpArtifactRecord(t, scopeToken)
	want := domain.ArtifactRecord{
		ID:        "api@v1",
		Digest:    "sha256:abc",
		CommitSHA: "deadbeef",
		KeyID:     "releng-2026",
		Signature: "c2ln",
		CreatedAt: time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC),
	}
	ctrl.artifactID = "api@v1"
	ctrl.artifacts.SeedArtifact(want)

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
	scopeToken := ArtifactEntityScope{}
	sut, ctrl := setUpArtifactRecord(t, scopeToken)
	ctrl.artifactID = "missing@v0"

	ctx := scope.Enter(t.Context(), scopeToken)
	if _, err := sut(ctx, scopeToken); !errors.Is(err, artifacts.ErrNotFound) {
		t.Fatalf("got err %v, want artifacts.ErrNotFound", err)
	}
}

func TestArtifactRecordSource_propagatesArtifactIDErrorWithoutCallingClient(t *testing.T) {
	scopeToken := ArtifactEntityScope{}
	sut, ctrl := setUpArtifactRecord(t, scopeToken)
	boom := errors.New("id source error")
	ctrl.artifactID = "api@v1"
	ctrl.artifactIDErr = boom

	ctx := scope.Enter(t.Context(), scopeToken)
	if _, err := sut(ctx, scopeToken); !errors.Is(err, boom) {
		t.Fatalf("got err %v, want %v", err, boom)
	}
	if ctrl.artifacts.ArtifactLookupCount("api@v1") != 0 {
		t.Fatalf("expected 0 artifact RPC calls, got %d", ctrl.artifacts.ArtifactLookupCount("api@v1"))
	}
}

func TestArtifactRecordSource_propagatesClientBackendError(t *testing.T) {
	scopeToken := ArtifactEntityScope{}
	sut, ctrl := setUpArtifactRecord(t, scopeToken)
	ctrl.artifactID = "api@v1"
	ctrl.artifacts.FailArtifactLookups(http.StatusServiceUnavailable)

	ctx := scope.Enter(t.Context(), scopeToken)
	if _, err := sut(ctx, scopeToken); err == nil || !strings.Contains(err.Error(), "HTTP 503") {
		t.Fatalf("got err %v, want HTTP 503 error", err)
	}
}
