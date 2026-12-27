package gatekeeper

import (
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"
	"go.uber.org/fx"

	"github.com/dustinheestand/godi/fakesource"
	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
	"github.com/dustinheestand/godi-demo/collab/registry"
	"github.com/dustinheestand/godi-demo/collab/registry/registrytest"
	"github.com/dustinheestand/godi-demo/domain"
)

type vulnReportController struct {
	artifact    domain.ArtifactRecord
	artifactErr error
	registry    *registrytest.Controller
}

func setUpVulnReport(t *testing.T, scopeToken ArtifactScope) (
	source.Source[ArtifactScope, domain.VulnReport],
	*vulnReportController,
) {
	t.Helper()
	reg, regCtrl := registrytest.New(t)
	ctrl := &vulnReportController{registry: regCtrl}
	sut := buildWithFx[source.Source[ArtifactScope, domain.VulnReport]](t,
		provideVulnReport(),
		fx.Supply(reg, fakesource.Producing(t, scopeToken, &ctrl.artifact, &ctrl.artifactErr)),
	)
	return sut, ctrl
}

func TestVulnReportSource_looksUpReportByArtifactDigest(t *testing.T) {
	scopeToken := ArtifactScope{}
	sut, ctrl := setUpVulnReport(t, scopeToken)
	want := domain.VulnReport{ArtifactID: "api@v1", Critical: 0, High: 2, Medium: 5}
	ctrl.artifact = domain.ArtifactRecord{ID: "api@v1", Digest: "sha256:d1"}
	ctrl.registry.SeedVulnReport("sha256:d1", want)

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
	scopeToken := ArtifactScope{}
	sut, ctrl := setUpVulnReport(t, scopeToken)
	ctrl.artifact = domain.ArtifactRecord{ID: "api@v1", Digest: "sha256:unscanned"}

	ctx := scope.Enter(t.Context(), scopeToken)
	if _, err := sut(ctx, scopeToken); !errors.Is(err, registry.ErrNotFound) {
		t.Fatalf("got err %v, want registry.ErrNotFound", err)
	}
}

func TestVulnReportSource_propagatesArtifactErrorWithoutCallingRegistry(t *testing.T) {
	scopeToken := ArtifactScope{}
	sut, ctrl := setUpVulnReport(t, scopeToken)
	boom := errors.New("artifact failed")
	ctrl.artifact = domain.ArtifactRecord{Digest: "sha256:d1"}
	ctrl.artifactErr = boom

	ctx := scope.Enter(t.Context(), scopeToken)
	if _, err := sut(ctx, scopeToken); !errors.Is(err, boom) {
		t.Fatalf("got err %v, want %v", err, boom)
	}
	if ctrl.registry.VulnLookupCount("sha256:d1") != 0 {
		t.Fatalf("expected 0 vuln lookups, got %d", ctrl.registry.VulnLookupCount("sha256:d1"))
	}
}

func TestVulnReportSource_propagatesRegistryBackendError(t *testing.T) {
	scopeToken := ArtifactScope{}
	sut, ctrl := setUpVulnReport(t, scopeToken)
	backendErr := errors.New("scanner offline")
	ctrl.artifact = domain.ArtifactRecord{Digest: "sha256:d1"}
	ctrl.registry.FailVulnLookups(backendErr)

	ctx := scope.Enter(t.Context(), scopeToken)
	if _, err := sut(ctx, scopeToken); !errors.Is(err, backendErr) {
		t.Fatalf("got err %v, want %v", err, backendErr)
	}
}
