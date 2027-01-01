package gatekeeper

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"go.uber.org/fx"

	"github.com/dustinheestand/godi/demo/collab/artifacts"
	"github.com/dustinheestand/godi/demo/collab/artifacts/artifactstest"
	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/fakesource"
	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
)

type vulnReportController struct {
	artifact    domain.ArtifactRecord
	artifactErr error
	artifacts   *artifactstest.Controller
}

func setUpVulnReport(t *testing.T, scopeToken ArtifactEntityScope) (
	source.Source[ArtifactEntityScope, domain.VulnReport],
	*vulnReportController,
) {
	t.Helper()
	artMod, artCtrl := artifactstest.Module(t)
	ctrl := &vulnReportController{artifacts: artCtrl}
	sut := buildWithFx[source.Source[ArtifactEntityScope, domain.VulnReport]](t,
		provideVulnReport(),
		artMod,
		fx.Supply(&http.Client{}, fakesource.Producing(t, scopeToken, &ctrl.artifact, &ctrl.artifactErr)),
	)
	return sut, ctrl
}

func TestVulnReportSource_looksUpReportByArtifactDigest(t *testing.T) {
	scopeToken := ArtifactEntityScope{}
	sut, ctrl := setUpVulnReport(t, scopeToken)
	want := domain.VulnReport{ArtifactID: "api@v1", Critical: 0, High: 2, Medium: 5}
	ctrl.artifact = domain.ArtifactRecord{ID: "api@v1", Digest: "sha256:d1"}
	ctrl.artifacts.SeedVulnReport("sha256:d1", want)

	ctx := scope.Enter(t.Context(), scopeToken)
	got, err := sut(ctx, scopeToken)
	if err != nil {
		t.Fatalf("sut: %v", err)
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("VulnReport mismatch (-want +got):\n%s", diff)
	}
}

func TestVulnReportSource_notFoundWhenScanReportMissing(t *testing.T) {
	scopeToken := ArtifactEntityScope{}
	sut, ctrl := setUpVulnReport(t, scopeToken)
	ctrl.artifact = domain.ArtifactRecord{ID: "api@v1", Digest: "sha256:unscanned"}

	ctx := scope.Enter(t.Context(), scopeToken)
	if _, err := sut(ctx, scopeToken); !errors.Is(err, artifacts.ErrNotFound) {
		t.Fatalf("got err %v, want artifacts.ErrNotFound", err)
	}
}

func TestVulnReportSource_propagatesArtifactErrorWithoutCallingClient(t *testing.T) {
	scopeToken := ArtifactEntityScope{}
	sut, ctrl := setUpVulnReport(t, scopeToken)
	boom := errors.New("artifact failed")
	ctrl.artifact = domain.ArtifactRecord{Digest: "sha256:d1"}
	ctrl.artifactErr = boom

	ctx := scope.Enter(t.Context(), scopeToken)
	if _, err := sut(ctx, scopeToken); !errors.Is(err, boom) {
		t.Fatalf("got err %v, want %v", err, boom)
	}
	if ctrl.artifacts.VulnLookupCount("sha256:d1") != 0 {
		t.Fatalf("expected 0 vuln lookups, got %d", ctrl.artifacts.VulnLookupCount("sha256:d1"))
	}
}

func TestVulnReportSource_propagatesClientBackendError(t *testing.T) {
	scopeToken := ArtifactEntityScope{}
	sut, ctrl := setUpVulnReport(t, scopeToken)
	ctrl.artifact = domain.ArtifactRecord{Digest: "sha256:d1"}
	ctrl.artifacts.FailVulnLookups(http.StatusServiceUnavailable)

	ctx := scope.Enter(t.Context(), scopeToken)
	if _, err := sut(ctx, scopeToken); err == nil || !strings.Contains(err.Error(), "HTTP 503") {
		t.Fatalf("got err %v, want HTTP 503 error", err)
	}
}
