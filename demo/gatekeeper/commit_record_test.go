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

type commitRecordController struct {
	sha      domain.CommitSHA
	shaErr   error
	registry *registrytest.Controller
}

func setUpCommitRecord(t *testing.T, scopeToken CommitPromoteScope) (
	source.Source[CommitPromoteScope, domain.CommitRecord],
	*commitRecordController,
) {
	t.Helper()
	reg, regCtrl := registrytest.New(t)
	ctrl := &commitRecordController{registry: regCtrl}
	sut := buildWithFx[source.Source[CommitPromoteScope, domain.CommitRecord]](t,
		provideCommitRecord(),
		fx.Supply(reg, fakesource.Producing(t, scopeToken, &ctrl.sha, &ctrl.shaErr)),
	)
	return sut, ctrl
}

func TestCommitRecordSource_looksUpSeededCommit(t *testing.T) {
	scopeToken := CommitPromoteScope{}
	sut, ctrl := setUpCommitRecord(t, scopeToken)
	want := domain.CommitRecord{SHA: "cafe123", AuthorEmail: "alice@example.com"}
	ctrl.sha = "cafe123"
	ctrl.registry.SeedCommit(want)

	ctx := scope.Enter(t.Context(), scopeToken)
	got, err := sut(ctx, scopeToken)
	if err != nil {
		t.Fatalf("sut: %v", err)
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("CommitRecord mismatch (-want +got):\n%s", diff)
	}
}

func TestCommitRecordSource_notFoundWhenCommitAbsent(t *testing.T) {
	scopeToken := CommitPromoteScope{}
	sut, ctrl := setUpCommitRecord(t, scopeToken)
	ctrl.sha = "unknown"

	ctx := scope.Enter(t.Context(), scopeToken)
	if _, err := sut(ctx, scopeToken); !errors.Is(err, registry.ErrNotFound) {
		t.Fatalf("got err %v, want registry.ErrNotFound", err)
	}
}

func TestCommitRecordSource_propagatesSHAErrorWithoutCallingRegistry(t *testing.T) {
	scopeToken := CommitPromoteScope{}
	sut, ctrl := setUpCommitRecord(t, scopeToken)
	boom := errors.New("sha err")
	ctrl.sha = "cafe123"
	ctrl.shaErr = boom

	ctx := scope.Enter(t.Context(), scopeToken)
	if _, err := sut(ctx, scopeToken); !errors.Is(err, boom) {
		t.Fatalf("got err %v, want %v", err, boom)
	}
	if ctrl.registry.CommitLookupCount("cafe123") != 0 {
		t.Fatalf("expected 0 lookups, got %d", ctrl.registry.CommitLookupCount("cafe123"))
	}
}

func TestCommitRecordSource_propagatesRegistryBackendError(t *testing.T) {
	scopeToken := CommitPromoteScope{}
	sut, ctrl := setUpCommitRecord(t, scopeToken)
	backendErr := errors.New("git backend down")
	ctrl.sha = "cafe123"
	ctrl.registry.FailCommitLookups(backendErr)

	ctx := scope.Enter(t.Context(), scopeToken)
	if _, err := sut(ctx, scopeToken); !errors.Is(err, backendErr) {
		t.Fatalf("got err %v, want %v", err, backendErr)
	}
}
