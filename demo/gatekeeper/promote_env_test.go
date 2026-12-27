package gatekeeper

import (
	"errors"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"go.uber.org/fx"
	"go.uber.org/fx/fxtest"

	"github.com/dustinheestand/godi/fakesource"
	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
	"github.com/dustinheestand/godi-demo/collab/auth"
	"github.com/dustinheestand/godi-demo/collab/clock"
	"github.com/dustinheestand/godi-demo/collab/clock/clocktest"
	"github.com/dustinheestand/godi-demo/collab/ledger/ledgertest"
	"github.com/dustinheestand/godi-demo/collab/registry"
	"github.com/dustinheestand/godi-demo/collab/registry/registrytest"
	"github.com/dustinheestand/godi-demo/domain"
)

type promoteEnvController struct {
	requestedEnv    RequestedEnv
	requestedEnvErr error
	ticket          domain.TicketID
	ticketErr       error
	registry        *registrytest.Controller
}

func setUpPromoteEnv(t *testing.T, scopeToken PromoteScope) (
	source.Source[PromoteScope, domain.Environment],
	*promoteEnvController,
) {
	t.Helper()
	reg, regCtrl := registrytest.New(t)
	ctrl := &promoteEnvController{registry: regCtrl}
	sut := buildWithFx[source.Source[PromoteScope, domain.Environment]](t,
		providePromoteEnv(),
		fx.Supply(
			reg,
			fakesource.Producing(t, scopeToken, &ctrl.requestedEnv, &ctrl.requestedEnvErr),
			fakesource.Producing(t, scopeToken, &ctrl.ticket, &ctrl.ticketErr),
		),
	)
	return sut, ctrl
}

func TestPromoteEnvSource_returnsExplicitRequestedEnvWithoutRegistryLookup(t *testing.T) {
	scopeToken := PromoteScope{}
	sut, ctrl := setUpPromoteEnv(t, scopeToken)
	ctrl.requestedEnv = RequestedEnv(domain.EnvStaging)
	ctrl.ticket = "REL-1"

	ctx := scope.Enter(t.Context(), scopeToken)
	got, err := sut(ctx, scopeToken)
	if err != nil {
		t.Fatalf("sut: %v", err)
	}
	if diff := cmp.Diff(domain.EnvStaging, got); diff != "" {
		t.Fatalf("Environment mismatch (-want +got):\n%s", diff)
	}
	if ctrl.registry.TicketRouteLookupCount("REL-1") != 0 {
		t.Fatalf("expected 0 lookups, got %d", ctrl.registry.TicketRouteLookupCount("REL-1"))
	}
}

func TestPromoteEnvSource_resolvesEmptyRequestedEnvFromTicketRoute(t *testing.T) {
	scopeToken := PromoteScope{}
	sut, ctrl := setUpPromoteEnv(t, scopeToken)
	ctrl.ticket = "REL-99"
	ctrl.registry.SeedTicketRoute("REL-99", domain.EnvProd)

	ctx := scope.Enter(t.Context(), scopeToken)
	got, err := sut(ctx, scopeToken)
	if err != nil {
		t.Fatalf("sut: %v", err)
	}
	if diff := cmp.Diff(domain.EnvProd, got); diff != "" {
		t.Fatalf("Environment mismatch (-want +got):\n%s", diff)
	}
}

func TestPromoteEnvSource_notFoundWhenTicketHasNoRoute(t *testing.T) {
	scopeToken := PromoteScope{}
	sut, ctrl := setUpPromoteEnv(t, scopeToken)
	ctrl.ticket = "REL-MISSING"

	ctx := scope.Enter(t.Context(), scopeToken)
	if _, err := sut(ctx, scopeToken); !errors.Is(err, registry.ErrNotFound) {
		t.Fatalf("got err %v, want registry.ErrNotFound", err)
	}
}

func TestPromoteEnvSource_propagatesRequestedEnvErrorWithoutCallingRegistry(t *testing.T) {
	scopeToken := PromoteScope{}
	sut, ctrl := setUpPromoteEnv(t, scopeToken)
	boom := errors.New("requested env err")
	ctrl.requestedEnvErr = boom
	ctrl.ticket = "REL-1"

	ctx := scope.Enter(t.Context(), scopeToken)
	if _, err := sut(ctx, scopeToken); !errors.Is(err, boom) {
		t.Fatalf("got err %v, want %v", err, boom)
	}
	if ctrl.registry.TicketRouteLookupCount("REL-1") != 0 {
		t.Fatalf("expected 0 lookups on requested env error, got %d", ctrl.registry.TicketRouteLookupCount("REL-1"))
	}
}

func TestPromoteEnvSource_propagatesTicketSourceErrorWithoutCallingRegistry(t *testing.T) {
	scopeToken := PromoteScope{}
	sut, ctrl := setUpPromoteEnv(t, scopeToken)
	boom := errors.New("ticket err")
	ctrl.ticket = "REL-1"
	ctrl.ticketErr = boom

	ctx := scope.Enter(t.Context(), scopeToken)
	if _, err := sut(ctx, scopeToken); !errors.Is(err, boom) {
		t.Fatalf("got err %v, want %v", err, boom)
	}
	if ctrl.registry.TicketRouteLookupCount("REL-1") != 0 {
		t.Fatalf("expected 0 lookups on ticket error, got %d", ctrl.registry.TicketRouteLookupCount("REL-1"))
	}
}

func TestPromoteEnvSource_propagatesRegistryBackendError(t *testing.T) {
	scopeToken := PromoteScope{}
	sut, ctrl := setUpPromoteEnv(t, scopeToken)
	backendErr := errors.New("routing store unavailable")
	ctrl.ticket = "REL-1"
	ctrl.registry.FailTicketRouteLookups(backendErr)

	ctx := scope.Enter(t.Context(), scopeToken)
	if _, err := sut(ctx, scopeToken); !errors.Is(err, backendErr) {
		t.Fatalf("got err %v, want %v", err, backendErr)
	}
}

func TestPromoteEnv_integrationAsyncTicketRoutingAndSingleflight(t *testing.T) {
	baseTime := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	reg, regCtrl := registrytest.New(t)
	led, ledCtrl := ledgertest.New(t)
	clk, _ := clocktest.New(t, baseTime)
	regCtrl.SetLookupDelay(8 * time.Millisecond)

	var promote *PromoteHandler
	app := fxtest.New(t,
		fx.NopLogger,
		fx.Supply(reg, led, clk, FreshnessConfig{MaxProdAge: 24 * time.Hour}),
		auth.Module(),
		clock.Module(),
		ServiceModule(),
		fx.Populate(&promote),
	)
	app.RequireStart()
	defer app.RequireStop()

	regCtrl.SeedAuthor(domain.AuthorProfile{Handle: "alice", TenureDays: 500, SecurityTrained: true})
	regCtrl.SeedTicketRoute("REL-ROUTE-1", domain.EnvProd)
	artifacts := []domain.ArtifactID{"api@v1", "worker@v1", "web@v1"}
	for _, id := range artifacts {
		d := "sha256:" + string(id)
		regCtrl.SeedArtifact(domain.ArtifactRecord{
			ID: id, Digest: d, CommitSHA: "abc123", Signed: true, CreatedAt: baseTime.Add(-1 * time.Hour),
		})
		regCtrl.SeedVulnReport(d, domain.VulnReport{ArtifactID: id})
	}

	caller := domain.Caller{Subject: "release-bot", Team: "releng"}
	ctx := auth.WithCaller(t.Context(), caller)

	routedGot, err := promote.Handle(ctx, domain.PromoteRequest{
		Release: domain.ReleaseEnvelope{
			Metadata: domain.ReleaseMeta{Initiator: "alice", TicketID: "REL-ROUTE-1"},
			Bundle:   domain.ArtifactBundle{Refs: artifacts},
		},
		Destination: domain.TargetDestination{Env: ""},
	})
	if err != nil {
		t.Fatalf("routed Promote.Handle: %v", err)
	}
	wantRoutedReceipt := domain.PromotionReceipt{
		PromotionID:   "promo-0001",
		Env:           domain.EnvProd,
		ArtifactIDs:   artifacts,
		PromotedBy:    "alice",
		ApprovedBy:    caller,
		TicketID:      "REL-ROUTE-1",
		RecordedAt:    baseTime,
		LedgerVersion: 1,
	}
	wantRouted := domain.PromoteResponse{
		Decision: domain.GateDecision{
			Allowed:        true,
			TargetEnv:      domain.EnvProd,
			Initiator:      "alice",
			InitiatorTrust: domain.TrustMaintainer,
			RequestedBy:    caller,
			Assessments: []domain.ArtifactAssessment{
				{ArtifactID: "api@v1", Digest: "sha256:api@v1", Allowed: true},
				{ArtifactID: "worker@v1", Digest: "sha256:worker@v1", Allowed: true},
				{ArtifactID: "web@v1", Digest: "sha256:web@v1", Allowed: true},
			},
		},
		Receipt: &wantRoutedReceipt,
	}
	if diff := cmp.Diff(wantRouted, routedGot, ignoreVerdicts); diff != "" {
		t.Fatalf("routed PromoteResponse mismatch (-want +got):\n%s", diff)
	}
	if got := regCtrl.TicketRouteLookupCount("REL-ROUTE-1"); got != 1 {
		t.Fatalf("expected 1 singleflight ticket-route lookup across all plugins, got %d", got)
	}

	explicitGot, err := promote.Handle(ctx, domain.PromoteRequest{
		Release: domain.ReleaseEnvelope{
			Metadata: domain.ReleaseMeta{Initiator: "alice", TicketID: "REL-EXPLICIT"},
			Bundle:   domain.ArtifactBundle{Refs: []domain.ArtifactID{"api@v1"}},
		},
		Destination: domain.TargetDestination{Env: domain.EnvStaging},
	})
	if err != nil {
		t.Fatalf("explicit Promote.Handle: %v", err)
	}
	wantExplicitReceipt := domain.PromotionReceipt{
		PromotionID:   "promo-0002",
		Env:           domain.EnvStaging,
		ArtifactIDs:   []domain.ArtifactID{"api@v1"},
		PromotedBy:    "alice",
		ApprovedBy:    caller,
		TicketID:      "REL-EXPLICIT",
		RecordedAt:    baseTime,
		LedgerVersion: 2,
	}
	wantExplicit := domain.PromoteResponse{
		Decision: domain.GateDecision{
			Allowed:        true,
			TargetEnv:      domain.EnvStaging,
			Initiator:      "alice",
			InitiatorTrust: domain.TrustMaintainer,
			RequestedBy:    caller,
			Assessments: []domain.ArtifactAssessment{
				{ArtifactID: "api@v1", Digest: "sha256:api@v1", Allowed: true},
			},
		},
		Receipt: &wantExplicitReceipt,
	}
	if diff := cmp.Diff(wantExplicit, explicitGot, ignoreVerdicts); diff != "" {
		t.Fatalf("explicit PromoteResponse mismatch (-want +got):\n%s", diff)
	}
	if got := regCtrl.TicketRouteLookupCount("REL-EXPLICIT"); got != 0 {
		t.Fatalf("expected 0 ticket-route lookups when Destination.Env is set, got %d", got)
	}
	if diff := cmp.Diff([]domain.PromotionReceipt{wantRoutedReceipt, wantExplicitReceipt}, ledCtrl.RecordedPromotions()); diff != "" {
		t.Fatalf("RecordedPromotions mismatch (-want +got):\n%s", diff)
	}
}
