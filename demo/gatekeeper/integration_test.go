package gatekeeper

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	"go.uber.org/fx"
	"go.uber.org/fx/fxtest"

	"github.com/dustinheestand/godi/demo/collab/auth"
	"github.com/dustinheestand/godi/demo/collab/clock"
	"github.com/dustinheestand/godi/demo/collab/clock/clocktest"
	"github.com/dustinheestand/godi/demo/collab/ledger/ledgertest"
	"github.com/dustinheestand/godi/demo/collab/registry/registrytest"
	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/demo/wire"
	"github.com/dustinheestand/godi/fxscope"
	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
)

var ignoreVerdictsJSON = cmpopts.IgnoreFields(wire.ArtifactAssessmentJSON{}, "Verdicts")

type noSnapshotPluginModule struct {
	fx.In
	Artifact source.Source[ArtifactScope, domain.ArtifactRecord]
}

func (m noSnapshotPluginModule) produce(ctx context.Context, s ArtifactScope) (domain.PolicyVerdict, error) {
	art, err := m.Artifact(ctx, s)
	if err != nil {
		return domain.PolicyVerdict{}, err
	}
	if strings.Contains(string(art.ID), "snapshot") {
		return domain.PolicyVerdict{
			Policy: "no-snapshots",
			Passed: false,
			Reason: "snapshot artifacts cannot be promoted",
		}, nil
	}
	return domain.PolicyVerdict{Policy: "no-snapshots", Passed: true, Reason: "release artifact"}, nil
}

func customNoSnapshotPlugin() fx.Option {
	return ProvideArtifactPolicy(noSnapshotPluginModule.produce, scope.WithName("plugin.no-snapshots"))
}

func doJSONRequest(t *testing.T, h http.Handler, path, body string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestIntegration_FlatFxReplaceAndMultiInstancePlugins(t *testing.T) {
	baseTime := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	reg, regCtrl := registrytest.New(t)
	led, ledCtrl := ledgertest.New(t)
	clk, _ := clocktest.New(t, baseTime)

	var handler http.Handler
	app := fxtest.New(t,
		fx.NopLogger,
		fx.Supply(reg, led, clk, FreshnessConfig{MaxProdAge: 24 * time.Hour}),
		auth.Module(),
		clock.Module(),
		ServiceModule(),
		customNoSnapshotPlugin(),
		fx.Replace(source.Const[AuthorScope](domain.AuthorRiskScore(0))),
		fx.Populate(&handler),
	)
	app.RequireStart()
	defer app.RequireStop()

	regCtrl.SeedArtifact(domain.ArtifactRecord{
		ID:        "api@v2",
		Digest:    "sha256:aaa",
		CommitSHA: "abc1234",
		Signed:    true,
		CreatedAt: baseTime.Add(-1 * time.Hour),
	})
	regCtrl.SeedVulnReport("sha256:aaa", domain.VulnReport{ArtifactID: "api@v2", High: 1})

	headers := map[string]string{
		auth.HeaderCallerSubject: "release-bot",
		auth.HeaderCallerTeam:    "releng",
		auth.HeaderCallerBot:     "true",
	}

	rec := doJSONRequest(t, handler, "/v1/releases/REL-501/promote",
		`{"release":{"initiator":"alice","bundle":{"refs":["api@v2"]}},"destination":{"env":"prod"}}`,
		headers,
	)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var got wire.PromoteResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	caller := domain.Caller{Subject: "release-bot", Team: "releng", IsBot: true}
	wantReceipt := domain.PromotionReceipt{
		PromotionID:   "promo-0001",
		Env:           domain.EnvProd,
		ArtifactIDs:   []domain.ArtifactID{"api@v2"},
		PromotedBy:    "alice",
		ApprovedBy:    caller,
		TicketID:      "REL-501",
		RecordedAt:    baseTime,
		LedgerVersion: 1,
	}
	want := wire.NewPromoteResponse(domain.GateDecision{
		Allowed:        true,
		TargetEnv:      domain.EnvProd,
		Initiator:      "alice",
		InitiatorTrust: domain.TrustMaintainer,
		RequestedBy:    caller,
		Assessments: []domain.ArtifactAssessment{
			{ArtifactID: "api@v2", Digest: "sha256:aaa", Allowed: true},
		},
	}, &wantReceipt)
	if diff := cmp.Diff(want, got, ignoreVerdictsJSON); diff != "" {
		t.Fatalf("PromoteResponse mismatch (-want +got):\n%s", diff)
	}
	if regCtrl.AuthorLookupCount("alice") != 0 {
		t.Fatalf("expected 0 author lookups when AuthorRiskScore overridden, got %d", regCtrl.AuthorLookupCount("alice"))
	}
	if diff := cmp.Diff([]domain.PromotionReceipt{wantReceipt}, ledCtrl.RecordedPromotions()); diff != "" {
		t.Fatalf("RecordedPromotions mismatch (-want +got):\n%s", diff)
	}

	// Verify both instances of multi-instance ProvideRegexPolicy fire independently.
	regCtrl.SeedArtifact(domain.ArtifactRecord{
		ID:        "api@v3-dev",
		Digest:    "sha256:wip",
		CommitSHA: "wip-999",
		Signed:    true,
		CreatedAt: baseTime.Add(-1 * time.Hour),
	})
	regCtrl.SeedVulnReport("sha256:wip", domain.VulnReport{ArtifactID: "api@v3-dev"})

	wipRec := doJSONRequest(t, handler, "/v1/releases/REL-502/promote",
		`{"release":{"initiator":"alice","bundle":{"refs":["api@v3-dev"]}},"destination":{"env":"prod"}}`,
		headers,
	)
	if wipRec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", wipRec.Code, wipRec.Body.String())
	}
	var gotWip wire.PromoteResponse
	if err := json.Unmarshal(wipRec.Body.Bytes(), &gotWip); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	wantWip := wire.NewPromoteResponse(domain.GateDecision{
		Allowed:        false,
		TargetEnv:      domain.EnvProd,
		Initiator:      "alice",
		InitiatorTrust: domain.TrustMaintainer,
		RequestedBy:    caller,
		Assessments: []domain.ArtifactAssessment{
			{ArtifactID: "api@v3-dev", Digest: "sha256:wip", Allowed: false},
		},
		BlockingReasons: []string{
			"api@v3-dev [no-dev-artifacts]: dev-tagged artifacts cannot be promoted",
			"api@v3-dev [no-wip-commits]: artifacts built from WIP commits cannot be promoted",
		},
	}, nil)
	if diff := cmp.Diff(wantWip, gotWip, ignoreVerdictsJSON); diff != "" {
		t.Fatalf("blocked PromoteResponse mismatch (-want +got):\n%s", diff)
	}
}

func TestIntegration_CommitPromoteLazyAsyncTreeAndSingleflight(t *testing.T) {
	baseTime := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	reg, regCtrl := registrytest.New(t)
	led, ledCtrl := ledgertest.New(t)
	clk, _ := clocktest.New(t, baseTime)
	regCtrl.SetLookupDelay(8 * time.Millisecond)

	var handler http.Handler
	app := fxtest.New(t,
		fx.NopLogger,
		fx.Supply(reg, led, clk, FreshnessConfig{MaxProdAge: 24 * time.Hour}),
		auth.Module(),
		clock.Module(),
		ServiceModule(),
		fx.Populate(&handler),
	)
	app.RequireStart()
	defer app.RequireStop()

	regCtrl.SeedCommit(domain.CommitRecord{SHA: "cafe123", AuthorEmail: "alice@example.com"})
	regCtrl.SeedEmail("alice@example.com", "alice")
	regCtrl.SeedAuthor(domain.AuthorProfile{Handle: "alice", TenureDays: 500, SecurityTrained: true})
	artifacts := []domain.ArtifactID{"api@v1", "worker@v1", "web@v1"}
	for _, id := range artifacts {
		digest := "sha256:" + string(id)
		regCtrl.SeedArtifact(domain.ArtifactRecord{
			ID:        id,
			Digest:    digest,
			CommitSHA: "cafe123",
			Signed:    true,
			CreatedAt: baseTime.Add(-2 * time.Hour),
		})
		regCtrl.SeedVulnReport(digest, domain.VulnReport{ArtifactID: id, High: 1})
	}

	caller := domain.Caller{Subject: "git-webhook", Team: "ci", IsBot: true}
	rec := doJSONRequest(t, handler, "/webhooks/git-tag",
		`{"ref":"refs/tags/prod/v1.0.0","head_commit":{"id":"cafe123"},"artifacts":["api@v1","worker@v1","web@v1"],"repository":"acme/payments"}`,
		map[string]string{
			auth.HeaderCallerSubject: "git-webhook",
			auth.HeaderCallerTeam:    "ci",
			auth.HeaderCallerBot:     "true",
			HeaderWebhookDelivery:    "CI-77",
		},
	)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var got wire.PromoteResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	wantReceipt := domain.PromotionReceipt{
		PromotionID:   "promo-0001",
		Env:           domain.EnvProd,
		ArtifactIDs:   artifacts,
		PromotedBy:    "alice",
		ApprovedBy:    caller,
		TicketID:      "CI-77",
		RecordedAt:    baseTime,
		LedgerVersion: 1,
	}
	want := wire.NewPromoteResponse(domain.GateDecision{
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
	}, &wantReceipt)
	if diff := cmp.Diff(want, got, ignoreVerdictsJSON); diff != "" {
		t.Fatalf("PromoteResponse mismatch (-want +got):\n%s", diff)
	}
	if regCtrl.CommitLookupCount("cafe123") != 1 {
		t.Fatalf("expected 1 commit lookup, got %d", regCtrl.CommitLookupCount("cafe123"))
	}
	if regCtrl.EmailLookupCount("alice@example.com") != 1 {
		t.Fatalf("expected 1 email lookup, got %d", regCtrl.EmailLookupCount("alice@example.com"))
	}
	if regCtrl.AuthorLookupCount("alice") != 1 {
		t.Fatalf("expected 1 author lookup, got %d", regCtrl.AuthorLookupCount("alice"))
	}
	if diff := cmp.Diff([]domain.PromotionReceipt{wantReceipt}, ledCtrl.RecordedPromotions()); diff != "" {
		t.Fatalf("RecordedPromotions mismatch (-want +got):\n%s", diff)
	}
}

func TestIntegration_CommitPromoteAsyncTreeIsLazy(t *testing.T) {
	baseTime := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	reg, regCtrl := registrytest.New(t)
	led, _ := ledgertest.New(t)
	clk, _ := clocktest.New(t, baseTime)

	var handler http.Handler
	app := fxtest.New(t,
		fx.NopLogger,
		fx.Supply(reg, led, clk, FreshnessConfig{MaxProdAge: 24 * time.Hour}),
		auth.Module(),
		clock.Module(),
		ServiceModule(),
		fx.Replace(source.Const[AuthorScope](domain.AuthorHandle("alice"))),
		fx.Populate(&handler),
	)
	app.RequireStart()
	defer app.RequireStop()

	regCtrl.SeedAuthor(domain.AuthorProfile{Handle: "alice", TenureDays: 500, SecurityTrained: true})
	regCtrl.SeedArtifact(domain.ArtifactRecord{
		ID:        "api@v1",
		Digest:    "sha256:api@v1",
		CommitSHA: "deadbeef",
		Signed:    true,
		CreatedAt: baseTime.Add(-1 * time.Hour),
	})
	regCtrl.SeedVulnReport("sha256:api@v1", domain.VulnReport{ArtifactID: "api@v1"})

	// Notice head_commit is missing entirely from the webhook JSON—because
	// AuthorHandle is overridden at AuthorScope, neither commitPromoteSHA nor
	// commitRecord ever runs.
	rec := doJSONRequest(t, handler, "/webhooks/git-tag",
		`{"ref":"refs/tags/prod/v1.0.0","artifacts":["api@v1"]}`,
		map[string]string{
			auth.HeaderCallerSubject: "git-webhook",
			auth.HeaderCallerTeam:    "ci",
			auth.HeaderCallerBot:     "true",
			HeaderWebhookDelivery:    "CI-78",
		},
	)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var got wire.PromoteResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	caller := domain.Caller{Subject: "git-webhook", Team: "ci", IsBot: true}
	wantReceipt := domain.PromotionReceipt{
		PromotionID:   "promo-0001",
		Env:           domain.EnvProd,
		ArtifactIDs:   []domain.ArtifactID{"api@v1"},
		PromotedBy:    "alice",
		ApprovedBy:    caller,
		TicketID:      "CI-78",
		RecordedAt:    baseTime,
		LedgerVersion: 1,
	}
	want := wire.NewPromoteResponse(domain.GateDecision{
		Allowed:        true,
		TargetEnv:      domain.EnvProd,
		Initiator:      "alice",
		InitiatorTrust: domain.TrustMaintainer,
		RequestedBy:    caller,
		Assessments: []domain.ArtifactAssessment{
			{ArtifactID: "api@v1", Digest: "sha256:api@v1", Allowed: true},
		},
	}, &wantReceipt)
	if diff := cmp.Diff(want, got, ignoreVerdictsJSON); diff != "" {
		t.Fatalf("PromoteResponse mismatch (-want +got):\n%s", diff)
	}
}

type rollbackScope struct {
	operator domain.AuthorHandle
	previous domain.ArtifactID
	env      domain.Environment
}

func (rollbackScope) ThisIsAScope()  {}
func (rollbackScope) IsAuthorScope() {}
func (rollbackScope) IsGateScope()   {}

type rollbackAuthorModule struct{ fx.In }

func (rollbackAuthorModule) produce(_ context.Context, s rollbackScope) (domain.AuthorHandle, error) {
	return s.operator, nil
}

type rollbackEnvModule struct{ fx.In }

func (rollbackEnvModule) produce(_ context.Context, s rollbackScope) (domain.Environment, error) {
	return s.env, nil
}

type rollbackArtifactsModule struct{ fx.In }

func (rollbackArtifactsModule) produce(_ context.Context, s rollbackScope) ([]domain.ArtifactID, error) {
	return []domain.ArtifactID{s.previous}, nil
}

func TestIntegration_MultipleRPCsAndZeroRewiringExtension(t *testing.T) {
	baseTime := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	reg, regCtrl := registrytest.New(t)
	led, ledCtrl := ledgertest.New(t)
	clk, _ := clocktest.New(t, baseTime)
	regCtrl.SetLookupDelay(8 * time.Millisecond)

	var (
		handler  http.Handler
		decision source.Source[GateScope, domain.GateDecision]
	)
	app := fxtest.New(t,
		fx.NopLogger,
		fx.Supply(reg, led, clk, FreshnessConfig{MaxProdAge: 24 * time.Hour}),
		auth.Module(),
		clock.Module(),
		ServiceModule(),
		fxscope.ProvideCase[AuthorScope](rollbackAuthorModule.produce),
		fxscope.ProvideCase[GateScope](rollbackEnvModule.produce),
		fxscope.ProvideCase[GateScope](rollbackArtifactsModule.produce),
		fx.Populate(&handler, &decision),
	)
	app.RequireStart()
	defer app.RequireStop()

	regCtrl.SeedAuthor(domain.AuthorProfile{Handle: "alice", TenureDays: 500, SecurityTrained: true})
	artifacts := []domain.ArtifactID{"api@v1", "worker@v1", "web@v1"}
	for _, id := range artifacts {
		digest := "sha256:" + string(id)
		regCtrl.SeedArtifact(domain.ArtifactRecord{
			ID:        id,
			Digest:    digest,
			CommitSHA: "abc1234",
			Signed:    true,
			CreatedAt: baseTime.Add(-2 * time.Hour),
		})
		regCtrl.SeedVulnReport(digest, domain.VulnReport{ArtifactID: id})
	}

	caller := domain.Caller{Subject: "ci-runner", Team: "platform", IsBot: true}
	headers := map[string]string{
		auth.HeaderCallerSubject: "ci-runner",
		auth.HeaderCallerTeam:    "platform",
		auth.HeaderCallerBot:     "true",
	}

	wantFullDecision := domain.GateDecision{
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
	}

	dryRec := doJSONRequest(t, handler, "/v1/dry-run",
		`{"change":{"author":"alice","artifacts":["api@v1","worker@v1","web@v1"]},"target_track":"prod"}`,
		headers,
	)
	if dryRec.Code != http.StatusOK {
		t.Fatalf("dry-run status = %d, body = %s", dryRec.Code, dryRec.Body.String())
	}
	var dryGot wire.DryRunResponse
	if err := json.Unmarshal(dryRec.Body.Bytes(), &dryGot); err != nil {
		t.Fatalf("unmarshal dry-run: %v", err)
	}
	if diff := cmp.Diff(wire.NewDryRunResponse(wantFullDecision), dryGot, ignoreVerdictsJSON); diff != "" {
		t.Fatalf("DryRunResponse mismatch (-want +got):\n%s", diff)
	}

	promRec := doJSONRequest(t, handler, "/v1/releases/REL-601/promote",
		`{"release":{"initiator":"alice","bundle":{"refs":["api@v1","worker@v1","web@v1"]}},"destination":{"env":"prod"}}`,
		headers,
	)
	if promRec.Code != http.StatusOK {
		t.Fatalf("promote status = %d, body = %s", promRec.Code, promRec.Body.String())
	}
	var promGot wire.PromoteResponse
	if err := json.Unmarshal(promRec.Body.Bytes(), &promGot); err != nil {
		t.Fatalf("unmarshal promote: %v", err)
	}
	wantReceipt := domain.PromotionReceipt{
		PromotionID:   "promo-0001",
		Env:           domain.EnvProd,
		ArtifactIDs:   artifacts,
		PromotedBy:    "alice",
		ApprovedBy:    caller,
		TicketID:      "REL-601",
		RecordedAt:    baseTime,
		LedgerVersion: 1,
	}
	if diff := cmp.Diff(wire.NewPromoteResponse(wantFullDecision, &wantReceipt), promGot, ignoreVerdictsJSON); diff != "" {
		t.Fatalf("PromoteResponse mismatch (-want +got):\n%s", diff)
	}

	rbScope := rollbackScope{
		operator: "alice",
		previous: "api@v1",
		env:      domain.EnvProd,
	}
	rbCtx := scope.Enter(auth.WithCaller(t.Context(), caller), rbScope)
	rbGot, err := decision(rbCtx, rbScope)
	if err != nil {
		t.Fatalf("Rollback evaluation: %v", err)
	}
	wantRollback := domain.GateDecision{
		Allowed:        true,
		TargetEnv:      domain.EnvProd,
		Initiator:      "alice",
		InitiatorTrust: domain.TrustMaintainer,
		RequestedBy:    caller,
		Assessments: []domain.ArtifactAssessment{
			{ArtifactID: "api@v1", Digest: "sha256:api@v1", Allowed: true},
		},
	}
	if diff := cmp.Diff(wantRollback, rbGot, ignoreVerdicts); diff != "" {
		t.Fatalf("rollback GateDecision mismatch (-want +got):\n%s", diff)
	}

	if got := regCtrl.AuthorLookupCount("alice"); got != 3 {
		t.Fatalf("expected 3 author lookups (1 per RPC), got %d", got)
	}
	if got := regCtrl.ArtifactLookupCount("api@v1"); got != 3 {
		t.Fatalf("api@v1: expected 3 lookups, got %d", got)
	}

	dupRec := doJSONRequest(t, handler, "/v1/releases/REL-602/promote",
		`{"release":{"initiator":"alice","bundle":{"refs":["api@v1","worker@v1","web@v1"]}},"destination":{"env":"prod"}}`,
		headers,
	)
	if dupRec.Code != http.StatusConflict {
		t.Fatalf("duplicate promote status = %d, want 409 (body=%s)", dupRec.Code, dupRec.Body.String())
	}
	if diff := cmp.Diff([]domain.PromotionReceipt{wantReceipt}, ledCtrl.RecordedPromotions()); diff != "" {
		t.Fatalf("RecordedPromotions mismatch (-want +got):\n%s", diff)
	}
}

func TestIntegration_InboundIOFailureModesMapToHTTPStatus(t *testing.T) {
	baseTime := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	reg, regCtrl := registrytest.New(t)
	led, ledCtrl := ledgertest.New(t)
	clk, _ := clocktest.New(t, baseTime)

	var handler http.Handler
	app := fxtest.New(t,
		fx.NopLogger,
		fx.Supply(reg, led, clk, FreshnessConfig{MaxProdAge: 24 * time.Hour}),
		auth.Module(),
		clock.Module(),
		ServiceModule(),
		fx.Populate(&handler),
	)
	app.RequireStart()
	defer app.RequireStop()

	regCtrl.SeedCommit(domain.CommitRecord{SHA: "deadbeef", AuthorEmail: "alice@example.com"})
	regCtrl.SeedEmail("alice@example.com", "alice")
	regCtrl.SeedAuthor(domain.AuthorProfile{Handle: "alice", TenureDays: 500, SecurityTrained: true})
	regCtrl.SeedArtifact(domain.ArtifactRecord{
		ID: "api@v1", Digest: "sha256:api@v1", CommitSHA: "deadbeef", Signed: true, CreatedAt: baseTime.Add(-1 * time.Hour),
	})
	regCtrl.SeedVulnReport("sha256:api@v1", domain.VulnReport{ArtifactID: "api@v1"})

	authed := map[string]string{
		auth.HeaderCallerSubject: "ci-runner",
		auth.HeaderCallerTeam:    "platform",
	}

	cases := []struct {
		name       string
		path       string
		body       string
		headers    map[string]string
		wantStatus int
		wantSubstr string
	}{
		{
			name:       "malformed JSON syntax",
			path:       "/v1/dry-run",
			body:       `{"change":`,
			headers:    authed,
			wantStatus: http.StatusBadRequest,
			wantSubstr: "malformed JSON",
		},
		{
			name:       "unknown field rejected on strict first-party API",
			path:       "/v1/dry-run",
			body:       `{"change":{"author":"alice","artifacts":["api@v1"]},"target_track":"prod","typo":true}`,
			headers:    authed,
			wantStatus: http.StatusBadRequest,
			wantSubstr: "unknown field",
		},
		{
			name:       "invalid environment string",
			path:       "/v1/dry-run",
			body:       `{"change":{"author":"alice","artifacts":["api@v1"]},"target_track":"production"}`,
			headers:    authed,
			wantStatus: http.StatusBadRequest,
			wantSubstr: "invalid environment",
		},
		{
			name:       "unparseable webhook tag ref",
			path:       "/webhooks/git-tag",
			body:       `{"ref":"refs/heads/main","head_commit":{"id":"deadbeef"},"artifacts":["api@v1"]}`,
			headers:    map[string]string{auth.HeaderCallerSubject: "git-webhook", HeaderWebhookDelivery: "CI-1"},
			wantStatus: http.StatusBadRequest,
			wantSubstr: "refs/tags/",
		},
		{
			name:       "missing webhook delivery header blocks write",
			path:       "/webhooks/git-tag",
			body:       `{"ref":"refs/tags/prod/v1.0.0","head_commit":{"id":"deadbeef"},"artifacts":["api@v1"]}`,
			headers:    authed,
			wantStatus: http.StatusBadRequest,
			wantSubstr: HeaderWebhookDelivery,
		},
		{
			name:       "missing auth header returns 401",
			path:       "/v1/dry-run",
			body:       `{"change":{"author":"alice","artifacts":["api@v1"]},"target_track":"prod"}`,
			headers:    nil,
			wantStatus: http.StatusUnauthorized,
			wantSubstr: "no caller",
		},
		{
			name:       "unknown artifact returns 404",
			path:       "/v1/dry-run",
			body:       `{"change":{"author":"alice","artifacts":["missing@v1"]},"target_track":"prod"}`,
			headers:    authed,
			wantStatus: http.StatusNotFound,
			wantSubstr: "not found",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := doJSONRequest(t, handler, tc.path, tc.body, tc.headers)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d (body=%s)", rec.Code, tc.wantStatus, rec.Body.String())
			}
			var errResp wire.ErrorResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &errResp); err != nil {
				t.Fatalf("unmarshal error response: %v", err)
			}
			if !strings.Contains(errResp.Error, tc.wantSubstr) {
				t.Fatalf("error = %q, want substring %q", errResp.Error, tc.wantSubstr)
			}
		})
	}
	if ledCtrl.CommitCount() != 0 {
		t.Fatalf("expected 0 ledger commits across error cases, got %d", ledCtrl.CommitCount())
	}
}
