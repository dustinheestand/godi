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

	"github.com/dustinheestand/godi/demo/collab/artifacts/artifactstest"
	"github.com/dustinheestand/godi/demo/collab/auth"
	"github.com/dustinheestand/godi/demo/collab/clock"
	"github.com/dustinheestand/godi/demo/collab/clock/clocktest"
	"github.com/dustinheestand/godi/demo/collab/directory/directorytest"
	"github.com/dustinheestand/godi/demo/collab/gitrepo/gitrepotest"
	"github.com/dustinheestand/godi/demo/collab/keystore/keystoretest"
	"github.com/dustinheestand/godi/demo/collab/ledger/ledgertest"
	"github.com/dustinheestand/godi/demo/collab/policyfile/policyfiletest"
	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/demo/wire"
	"github.com/dustinheestand/godi/fxscope"
	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
)

var ignoreVerdictsJSON = cmp.Options{
	cmpopts.IgnoreFields(wire.ArtifactAssessmentJSON{}, "Verdicts"),
	cmpopts.IgnoreFields(wire.GateDecisionJSON{}, "GateVerdicts"),
}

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
	artClient, artCtrl := artifactstest.New(t)
	dirClient, dirCtrl := directorytest.New(t)
	repoClient, _ := gitrepotest.New(t)
	ks, ksCtrl := keystoretest.New(t)
	pf, _ := policyfiletest.New(t)
	led, ledCtrl := ledgertest.New(t)
	clk, _ := clocktest.New(t, baseTime)

	var handler http.Handler
	app := fxtest.New(t,
		fx.NopLogger,
		fx.Supply(artClient, dirClient, repoClient, ks, pf, led, clk, FreshnessConfig{MaxProdAge: 24 * time.Hour}),
		auth.Module(),
		clock.Module(),
		ServiceModule(),
		customNoSnapshotPlugin(),
		fx.Replace(source.Const[AuthorScope](domain.AuthorRiskScore(0))),
		fx.Populate(&handler),
	)
	app.RequireStart()
	defer app.RequireStop()

	artCtrl.SeedArtifact(domain.ArtifactRecord{
		ID:        "api@v2",
		Digest:    "sha256:aaa",
		CommitSHA: "abc1234",
		KeyID:     "releng-2026",
		Signature: ksCtrl.Sign("releng-2026", "sha256:aaa"),
		CreatedAt: baseTime.Add(-1 * time.Hour),
	})
	artCtrl.SeedVulnReport("sha256:aaa", domain.VulnReport{ArtifactID: "api@v2", High: 1})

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
	if dirCtrl.AuthorLookupCount("alice") != 0 {
		t.Fatalf("expected 0 author lookups when AuthorRiskScore overridden, got %d", dirCtrl.AuthorLookupCount("alice"))
	}
	if diff := cmp.Diff([]domain.PromotionReceipt{wantReceipt}, ledCtrl.RecordedPromotions()); diff != "" {
		t.Fatalf("RecordedPromotions mismatch (-want +got):\n%s", diff)
	}

	// Verify both instances of multi-instance ProvideRegexPolicy fire independently.
	artCtrl.SeedArtifact(domain.ArtifactRecord{
		ID:        "api@v3-dev",
		Digest:    "sha256:wip",
		CommitSHA: "wip-999",
		KeyID:     "releng-2026",
		Signature: ksCtrl.Sign("releng-2026", "sha256:wip"),
		CreatedAt: baseTime.Add(-1 * time.Hour),
	})
	artCtrl.SeedVulnReport("sha256:wip", domain.VulnReport{ArtifactID: "api@v3-dev"})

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
	artClient, artCtrl := artifactstest.New(t)
	dirClient, dirCtrl := directorytest.New(t)
	repoClient, repoCtrl := gitrepotest.New(t)
	ks, ksCtrl := keystoretest.New(t)
	pf, pfCtrl := policyfiletest.New(t)
	led, ledCtrl := ledgertest.New(t)
	clk, _ := clocktest.New(t, baseTime)
	artCtrl.SetLookupDelay(8 * time.Millisecond)
	dirCtrl.SetLookupDelay(8 * time.Millisecond)
	repoCtrl.SetLookupDelay(8 * time.Millisecond)

	var handler http.Handler
	app := fxtest.New(t,
		fx.NopLogger,
		fx.Supply(artClient, dirClient, repoClient, ks, pf, led, clk, FreshnessConfig{MaxProdAge: 24 * time.Hour}),
		auth.Module(),
		clock.Module(),
		ServiceModule(),
		fx.Populate(&handler),
	)
	app.RequireStart()
	defer app.RequireStop()

	repoCtrl.SeedCommit(domain.CommitRecord{SHA: "cafe123", AuthorEmail: "alice@example.com"})
	dirCtrl.SeedEmail("alice@example.com", "alice")
	dirCtrl.SeedAuthor(domain.AuthorProfile{Handle: "alice", TenureDays: 500, SecurityTrained: true})
	artifactsList := []domain.ArtifactID{"api@v1", "worker@v1", "web@v1"}
	for _, id := range artifactsList {
		digest := "sha256:" + string(id)
		artCtrl.SeedArtifact(domain.ArtifactRecord{
			ID:        id,
			Digest:    digest,
			CommitSHA: "cafe123",
			KeyID:     "releng-2026",
			Signature: ksCtrl.Sign("releng-2026", digest),
			CreatedAt: baseTime.Add(-2 * time.Hour),
		})
		artCtrl.SeedVulnReport(digest, domain.VulnReport{ArtifactID: id, High: 1})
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
		ArtifactIDs:   artifactsList,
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
	if repoCtrl.CommitLookupCount("cafe123") != 1 {
		t.Fatalf("expected 1 git commit lookup, got %d", repoCtrl.CommitLookupCount("cafe123"))
	}
	if dirCtrl.EmailLookupCount("alice@example.com") != 1 {
		t.Fatalf("expected 1 directory email lookup, got %d", dirCtrl.EmailLookupCount("alice@example.com"))
	}
	if dirCtrl.AuthorLookupCount("alice") != 1 {
		t.Fatalf("expected 1 directory author lookup, got %d", dirCtrl.AuthorLookupCount("alice"))
	}
	if pfCtrl.ReadCount() != 1 {
		t.Fatalf("expected 1 freeze.json read across 3 artifacts, got %d", pfCtrl.ReadCount())
	}
	if diff := cmp.Diff([]domain.PromotionReceipt{wantReceipt}, ledCtrl.RecordedPromotions()); diff != "" {
		t.Fatalf("RecordedPromotions mismatch (-want +got):\n%s", diff)
	}
}

func TestIntegration_CommitPromoteAsyncTreeIsLazy(t *testing.T) {
	baseTime := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	artClient, artCtrl := artifactstest.New(t)
	dirClient, dirCtrl := directorytest.New(t)
	repoClient, _ := gitrepotest.New(t)
	ks, ksCtrl := keystoretest.New(t)
	led, _ := ledgertest.New(t)
	clk, _ := clocktest.New(t, baseTime)

	var handler http.Handler
	app := fxtest.New(t,
		fx.NopLogger,
		fx.Supply(artClient, dirClient, repoClient, ks, led, clk, FreshnessConfig{MaxProdAge: 24 * time.Hour}),
		auth.Module(),
		clock.Module(),
		ServiceModule(),
		fx.Replace(source.Const[AuthorScope](domain.AuthorHandle("alice"))),
		fx.Populate(&handler),
	)
	app.RequireStart()
	defer app.RequireStop()

	dirCtrl.SeedAuthor(domain.AuthorProfile{Handle: "alice", TenureDays: 500, SecurityTrained: true})
	artCtrl.SeedArtifact(domain.ArtifactRecord{
		ID:        "api@v1",
		Digest:    "sha256:api@v1",
		CommitSHA: "deadbeef",
		KeyID:     "releng-2026",
		Signature: ksCtrl.Sign("releng-2026", "sha256:api@v1"),
		CreatedAt: baseTime.Add(-1 * time.Hour),
	})
	artCtrl.SeedVulnReport("sha256:api@v1", domain.VulnReport{ArtifactID: "api@v1"})

	// head_commit is omitted entirely—because AuthorHandle is overridden at
	// AuthorScope, neither commitPromoteSHA nor gitrepo ever executes.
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
	artClient, artCtrl := artifactstest.New(t)
	dirClient, dirCtrl := directorytest.New(t)
	repoClient, _ := gitrepotest.New(t)
	ks, ksCtrl := keystoretest.New(t)
	led, ledCtrl := ledgertest.New(t)
	clk, _ := clocktest.New(t, baseTime)
	artCtrl.SetLookupDelay(8 * time.Millisecond)

	var (
		handler  http.Handler
		decision source.Source[GateScope, domain.GateDecision]
	)
	app := fxtest.New(t,
		fx.NopLogger,
		fx.Supply(artClient, dirClient, repoClient, ks, led, clk, FreshnessConfig{MaxProdAge: 24 * time.Hour}),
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

	dirCtrl.SeedAuthor(domain.AuthorProfile{Handle: "alice", TenureDays: 500, SecurityTrained: true})
	artifactsList := []domain.ArtifactID{"api@v1", "worker@v1", "web@v1"}
	for _, id := range artifactsList {
		digest := "sha256:" + string(id)
		artCtrl.SeedArtifact(domain.ArtifactRecord{
			ID:        id,
			Digest:    digest,
			CommitSHA: "abc1234",
			KeyID:     "releng-2026",
			Signature: ksCtrl.Sign("releng-2026", digest),
			CreatedAt: baseTime.Add(-2 * time.Hour),
		})
		artCtrl.SeedVulnReport(digest, domain.VulnReport{ArtifactID: id})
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
		ArtifactIDs:   artifactsList,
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

	if got := dirCtrl.AuthorLookupCount("alice"); got != 3 {
		t.Fatalf("expected 3 author lookups (1 per RPC), got %d", got)
	}
	if got := artCtrl.ArtifactLookupCount("api@v1"); got != 3 {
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
	artClient, artCtrl := artifactstest.New(t)
	dirClient, dirCtrl := directorytest.New(t)
	repoClient, repoCtrl := gitrepotest.New(t)
	ks, ksCtrl := keystoretest.New(t)
	led, ledCtrl := ledgertest.New(t)
	clk, _ := clocktest.New(t, baseTime)

	var handler http.Handler
	app := fxtest.New(t,
		fx.NopLogger,
		fx.Supply(artClient, dirClient, repoClient, ks, led, clk, FreshnessConfig{MaxProdAge: 24 * time.Hour}),
		auth.Module(),
		clock.Module(),
		ServiceModule(),
		fx.Populate(&handler),
	)
	app.RequireStart()
	defer app.RequireStop()

	repoCtrl.SeedCommit(domain.CommitRecord{SHA: "deadbeef", AuthorEmail: "alice@example.com"})
	dirCtrl.SeedEmail("alice@example.com", "alice")
	dirCtrl.SeedAuthor(domain.AuthorProfile{Handle: "alice", TenureDays: 500, SecurityTrained: true})
	artCtrl.SeedArtifact(domain.ArtifactRecord{
		ID: "api@v1", Digest: "sha256:api@v1", CommitSHA: "deadbeef",
		KeyID: "releng-2026", Signature: ksCtrl.Sign("releng-2026", "sha256:api@v1"),
		CreatedAt: baseTime.Add(-1 * time.Hour),
	})
	artCtrl.SeedVulnReport("sha256:api@v1", domain.VulnReport{ArtifactID: "api@v1"})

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
		{
			name:       "unknown git commit returns 404",
			path:       "/webhooks/git-tag",
			body:       `{"ref":"refs/tags/prod/v1.0.0","head_commit":{"id":"0000000"},"artifacts":["api@v1"]}`,
			headers:    map[string]string{auth.HeaderCallerSubject: "git-webhook", HeaderWebhookDelivery: "CI-2"},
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

func TestIntegration_FreezeWindowReadsLivePolicyFileOncePerRequest(t *testing.T) {
	baseTime := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	artClient, artCtrl := artifactstest.New(t)
	dirClient, _ := directorytest.New(t)
	repoClient, _ := gitrepotest.New(t)
	ks, ksCtrl := keystoretest.New(t)
	pf, pfCtrl := policyfiletest.New(t)
	led, ledCtrl := ledgertest.New(t)
	clk, _ := clocktest.New(t, baseTime)

	pfCtrl.SetFreezeWindow(domain.FreezeWindow{
		Start:  baseTime.Add(-1 * time.Hour),
		End:    baseTime.Add(4 * time.Hour),
		Reason: "Black Friday freeze",
	})

	var promote *PromoteHandler
	app := fxtest.New(t,
		fx.NopLogger,
		fx.Supply(artClient, dirClient, repoClient, ks, pf, led, clk, FreshnessConfig{MaxProdAge: 24 * time.Hour}),
		auth.Module(),
		clock.Module(),
		ServiceModule(),
		fx.Replace(source.Const[AuthorScope](domain.AuthorRiskScore(0))),
		fx.Populate(&promote),
	)
	app.RequireStart()
	defer app.RequireStop()

	sig := ksCtrl.Sign("releng-2026", "sha256:aaa")
	artCtrl.SeedArtifact(domain.ArtifactRecord{
		ID: "api@v2", Digest: "sha256:aaa", CommitSHA: "abc123",
		KeyID: "releng-2026", Signature: sig, CreatedAt: baseTime.Add(-30 * time.Minute),
	})
	artCtrl.SeedVulnReport("sha256:aaa", domain.VulnReport{ArtifactID: "api@v2"})

	req := wire.InboundRequest{
		Body: []byte(`{"release":{"initiator":"alice","bundle":{"refs":["api@v2"]}},"destination":{"env":"prod"}}`),
		Path: map[string]string{PathParamTicketID: "REL-701"},
	}

	platformCaller := domain.Caller{Subject: "ci-bot", Team: "platform"}
	blockedGot, err := promote.Handle(auth.WithCaller(t.Context(), platformCaller), req)
	if err != nil {
		t.Fatal(err)
	}
	wantBlocked := PromoteResult{
		Decision: domain.GateDecision{
			Allowed:        false,
			TargetEnv:      domain.EnvProd,
			Initiator:      "alice",
			InitiatorTrust: domain.TrustMaintainer,
			RequestedBy:    platformCaller,
			Assessments: []domain.ArtifactAssessment{
				{ArtifactID: "api@v2", Digest: "sha256:aaa", Allowed: true},
			},
			BlockingReasons: []string{
				"[freeze-window]: Black Friday freeze (requires maintainer trust and oncall caller, got maintainer/platform)",
			},
		},
	}
	if diff := cmp.Diff(wantBlocked, blockedGot, ignoreVerdicts); diff != "" {
		t.Fatalf("blocked PromoteResult mismatch (-want +got):\n%s", diff)
	}
	if ledCtrl.CommitCount() != 0 {
		t.Fatalf("expected 0 ledger commits on blocked promotion, got %d", ledCtrl.CommitCount())
	}

	// Clearing freeze.json live on disk takes effect on the next request without restarting fx.
	pfCtrl.Clear()
	okGot, err := promote.Handle(auth.WithCaller(t.Context(), platformCaller), req)
	if err != nil {
		t.Fatal(err)
	}
	wantReceipt := domain.PromotionReceipt{
		PromotionID:   "promo-0001",
		Env:           domain.EnvProd,
		ArtifactIDs:   []domain.ArtifactID{"api@v2"},
		PromotedBy:    "alice",
		ApprovedBy:    platformCaller,
		TicketID:      "REL-701",
		RecordedAt:    baseTime,
		LedgerVersion: 1,
	}
	wantAllowed := PromoteResult{
		Decision: domain.GateDecision{
			Allowed:        true,
			TargetEnv:      domain.EnvProd,
			Initiator:      "alice",
			InitiatorTrust: domain.TrustMaintainer,
			RequestedBy:    platformCaller,
			Assessments: []domain.ArtifactAssessment{
				{ArtifactID: "api@v2", Digest: "sha256:aaa", Allowed: true},
			},
		},
		Receipt: &wantReceipt,
	}
	if diff := cmp.Diff(wantAllowed, okGot, ignoreVerdicts); diff != "" {
		t.Fatalf("allowed PromoteResult mismatch (-want +got):\n%s", diff)
	}
	if pfCtrl.ReadCount() != 2 {
		t.Fatalf("expected 2 policyfile reads (1 per request), got %d", pfCtrl.ReadCount())
	}
	if diff := cmp.Diff([]domain.PromotionReceipt{wantReceipt}, ledCtrl.RecordedPromotions()); diff != "" {
		t.Fatalf("RecordedPromotions mismatch (-want +got):\n%s", diff)
	}
}

func TestIntegration_AuthorRiskDiamondSharesSingleflightWithAuthorTrust(t *testing.T) {
	baseTime := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	artClient, artCtrl := artifactstest.New(t)
	dirClient, dirCtrl := directorytest.New(t)
	repoClient, _ := gitrepotest.New(t)
	ks, ksCtrl := keystoretest.New(t)
	led, _ := ledgertest.New(t)
	clk, _ := clocktest.New(t, baseTime)

	var dryRun *DryRunHandler
	app := fxtest.New(t,
		fx.NopLogger,
		fx.Supply(artClient, dirClient, repoClient, ks, led, clk, FreshnessConfig{MaxProdAge: 24 * time.Hour}),
		auth.Module(),
		clock.Module(),
		ServiceModule(),
		fx.Populate(&dryRun),
	)
	app.RequireStart()
	defer app.RequireStop()

	// Risk score = 45 (1 incident) + 30 (untrained) = 75: still TrustStandard,
	// not TrustUntrusted, yet caught once at GateScope by highRiskPolicyPluginModule.
	dirCtrl.SeedAuthor(domain.AuthorProfile{Handle: "bob", TenureDays: 400, SecurityTrained: false, RecentIncidents: 1})
	artifactsList := []domain.ArtifactID{"api@v1", "worker@v1", "web@v1"}
	for _, id := range artifactsList {
		d := "sha256:" + string(id)
		artCtrl.SeedArtifact(domain.ArtifactRecord{
			ID: id, Digest: d, CommitSHA: "abc",
			KeyID: "releng-2026", Signature: ksCtrl.Sign("releng-2026", d),
			CreatedAt: baseTime.Add(-1 * time.Hour),
		})
		artCtrl.SeedVulnReport(d, domain.VulnReport{ArtifactID: id})
	}

	caller := domain.Caller{Subject: "ci", Team: "eng"}
	rec := scope.NewRecorder()
	ctx := scope.WithTracer(auth.WithCaller(t.Context(), caller), rec)

	got, err := dryRun.Handle(ctx, wire.InboundRequest{
		Body: []byte(`{"change":{"author":"bob","artifacts":["api@v1","worker@v1","web@v1"]},"target_track":"prod"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	want := domain.GateDecision{
		Allowed:        false,
		TargetEnv:      domain.EnvProd,
		Initiator:      "bob",
		InitiatorTrust: domain.TrustStandard,
		RequestedBy:    caller,
		Assessments: []domain.ArtifactAssessment{
			{ArtifactID: "api@v1", Digest: "sha256:api@v1", Allowed: true},
			{ArtifactID: "worker@v1", Digest: "sha256:worker@v1", Allowed: true},
			{ArtifactID: "web@v1", Digest: "sha256:web@v1", Allowed: true},
		},
		BlockingReasons: []string{
			"[author-risk]: author risk score 75 meets or exceeds prod limit 50",
		},
	}
	if diff := cmp.Diff(want, got, ignoreVerdicts); diff != "" {
		t.Fatalf("GateDecision mismatch (-want +got):\n%s", diff)
	}

	var found bool
	for _, st := range rec.Stats() {
		if st.Node == "authorRiskScore" {
			found = true
			if st.Computes != 1 || st.CacheHits != 1 {
				t.Fatalf("authorRiskScore stats = %+v, want computes=1 hits=1", st)
			}
		}
	}
	if !found {
		t.Fatal("expected authorRiskScore in trace stats")
	}
}

func TestIntegration_PromoteEnvAsyncTicketRoutingAndSingleflight(t *testing.T) {
	baseTime := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	artClient, artCtrl := artifactstest.New(t)
	dirClient, dirCtrl := directorytest.New(t)
	repoClient, _ := gitrepotest.New(t)
	ks, ksCtrl := keystoretest.New(t)
	led, ledCtrl := ledgertest.New(t)
	clk, _ := clocktest.New(t, baseTime)
	dirCtrl.SetLookupDelay(8 * time.Millisecond)

	var promote *PromoteHandler
	app := fxtest.New(t,
		fx.NopLogger,
		fx.Supply(artClient, dirClient, repoClient, ks, led, clk, FreshnessConfig{MaxProdAge: 24 * time.Hour}),
		auth.Module(),
		clock.Module(),
		ServiceModule(),
		fx.Populate(&promote),
	)
	app.RequireStart()
	defer app.RequireStop()

	dirCtrl.SeedAuthor(domain.AuthorProfile{Handle: "alice", TenureDays: 500, SecurityTrained: true})
	dirCtrl.SeedTicketRoute("REL-ROUTE-1", domain.EnvProd)
	artifactsList := []domain.ArtifactID{"api@v1", "worker@v1", "web@v1"}
	for _, id := range artifactsList {
		d := "sha256:" + string(id)
		artCtrl.SeedArtifact(domain.ArtifactRecord{
			ID: id, Digest: d, CommitSHA: "abc123",
			KeyID: "releng-2026", Signature: ksCtrl.Sign("releng-2026", d),
			CreatedAt: baseTime.Add(-1 * time.Hour),
		})
		artCtrl.SeedVulnReport(d, domain.VulnReport{ArtifactID: id})
	}

	caller := domain.Caller{Subject: "release-bot", Team: "releng"}
	ctx := auth.WithCaller(t.Context(), caller)

	routedGot, err := promote.Handle(ctx, wire.InboundRequest{
		Body: []byte(`{"release":{"initiator":"alice","bundle":{"refs":["api@v1","worker@v1","web@v1"]}}}`),
		Path: map[string]string{PathParamTicketID: "REL-ROUTE-1"},
	})
	if err != nil {
		t.Fatalf("routed Promote.Handle: %v", err)
	}
	wantRoutedReceipt := domain.PromotionReceipt{
		PromotionID:   "promo-0001",
		Env:           domain.EnvProd,
		ArtifactIDs:   artifactsList,
		PromotedBy:    "alice",
		ApprovedBy:    caller,
		TicketID:      "REL-ROUTE-1",
		RecordedAt:    baseTime,
		LedgerVersion: 1,
	}
	wantRouted := PromoteResult{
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
		t.Fatalf("routed PromoteResult mismatch (-want +got):\n%s", diff)
	}
	if got := dirCtrl.TicketRouteLookupCount("REL-ROUTE-1"); got != 1 {
		t.Fatalf("expected 1 singleflight ticket-route lookup across all plugins, got %d", got)
	}

	explicitGot, err := promote.Handle(ctx, wire.InboundRequest{
		Body: []byte(`{"release":{"initiator":"alice","bundle":{"refs":["api@v1"]}},"destination":{"env":"staging"}}`),
		Path: map[string]string{PathParamTicketID: "REL-EXPLICIT"},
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
	wantExplicit := PromoteResult{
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
		t.Fatalf("explicit PromoteResult mismatch (-want +got):\n%s", diff)
	}
	if got := dirCtrl.TicketRouteLookupCount("REL-EXPLICIT"); got != 0 {
		t.Fatalf("expected 0 ticket-route lookups when Destination.Env is set, got %d", got)
	}
	if diff := cmp.Diff([]domain.PromotionReceipt{wantRoutedReceipt, wantExplicitReceipt}, ledCtrl.RecordedPromotions()); diff != "" {
		t.Fatalf("RecordedPromotions mismatch (-want +got):\n%s", diff)
	}
}
