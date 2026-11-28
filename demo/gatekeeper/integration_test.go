package gatekeeper_test

import (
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
	"github.com/dustinheestand/godi/demo/collab/clock/clocktest"
	"github.com/dustinheestand/godi/demo/collab/directory/directorytest"
	"github.com/dustinheestand/godi/demo/collab/gitrepo/gitrepotest"
	"github.com/dustinheestand/godi/demo/collab/keystore/keystoretest"
	"github.com/dustinheestand/godi/demo/collab/ledger/ledgertest"
	"github.com/dustinheestand/godi/demo/collab/policyfile/policyfiletest"
	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/demo/gatekeeper"
	"github.com/dustinheestand/godi/demo/wire"
)

var ignoreVerdictsJSON = cmp.Options{
	cmpopts.IgnoreFields(domain.ArtifactAssessment{}, "Verdicts"),
	cmpopts.IgnoreFields(domain.GateDecision{}, "GateVerdicts"),
}

type integrationController struct {
	now        time.Time
	artifacts  *artifactstest.Controller
	directory  *directorytest.Controller
	gitRepo    *gitrepotest.Controller
	keystore   *keystoretest.Controller
	policyFile *policyfiletest.Controller
	ledger     *ledgertest.Controller
	clock      *clocktest.Controller
}

// setUpIntegration wires the unmodified production ServiceModule() against the
// behavioral *test modules owned by each outside-world collaborator package.
func setUpIntegration(t *testing.T) (http.Handler, *integrationController) {
	t.Helper()
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	artMod, artCtrl := artifactstest.Module(t)
	dirMod, dirCtrl := directorytest.Module(t)
	repoMod, repoCtrl := gitrepotest.Module(t)
	ksMod, ksCtrl := keystoretest.Module(t)
	pfMod, pfCtrl := policyfiletest.Module(t)
	ledMod, ledCtrl := ledgertest.Module(t)
	clkMod, clkCtrl := clocktest.Module(t, now)

	var handler http.Handler
	app := fxtest.New(t,
		fx.NopLogger,
		artMod, dirMod, repoMod, ksMod, pfMod, ledMod, clkMod,
		fx.Supply(
			&http.Client{},
			gatekeeper.FreshnessConfig{MaxProdAge: 24 * time.Hour},
			gatekeeper.HTTPConfig{MaxBodyBytes: wire.DefaultMaxBodyBytes},
		),
		auth.Module(),
		gatekeeper.ServiceModule(),
		fx.Populate(&handler),
	)
	app.RequireStart()
	t.Cleanup(app.RequireStop)

	return handler, &integrationController{
		now:        now,
		artifacts:  artCtrl,
		directory:  dirCtrl,
		gitRepo:    repoCtrl,
		keystore:   ksCtrl,
		policyFile: pfCtrl,
		ledger:     ledCtrl,
		clock:      clkCtrl,
	}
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

func TestIntegration_DryRunPromoteAndPolicies(t *testing.T) {
	handler, ctrl := setUpIntegration(t)
	ctrl.artifacts.SetLookupDelay(8 * time.Millisecond)

	ctrl.directory.SeedAuthor(domain.AuthorProfile{Handle: "alice", TenureDays: 500, SecurityTrained: true})
	artifactsList := []domain.ArtifactID{"api@v1", "worker@v1", "web@v1"}
	for _, id := range artifactsList {
		digest := "sha256:" + string(id)
		ctrl.artifacts.SeedArtifact(domain.ArtifactRecord{
			ID:        id,
			Digest:    digest,
			CommitSHA: "abc1234",
			KeyID:     "releng-2026",
			Signature: ctrl.keystore.Sign("releng-2026", digest),
			CreatedAt: ctrl.now.Add(-2 * time.Hour),
		})
		ctrl.artifacts.SeedVulnReport(digest, domain.VulnReport{ArtifactID: id, High: 1})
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
	if diff := cmp.Diff(wire.DryRunResponse{Decision: wantFullDecision}, dryGot, ignoreVerdictsJSON); diff != "" {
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
		RecordedAt:    ctrl.now,
		LedgerVersion: 1,
	}
	wantAudit := domain.PromotionAudit{
		PromotionID:       "promo-0001",
		LedgerVersion:     1,
		TicketID:          "REL-601",
		TargetEnv:         domain.EnvProd,
		Initiator:         "alice",
		InitiatorRisk:     0,
		EmergencyOverride: false,
		EnvPromotionCount: 1,
		Artifacts: []domain.PromotedArtifactAudit{
			{ArtifactID: "api@v1", Digest: "sha256:api@v1", CommitSHA: "abc1234"},
			{ArtifactID: "worker@v1", Digest: "sha256:worker@v1", CommitSHA: "abc1234"},
			{ArtifactID: "web@v1", Digest: "sha256:web@v1", CommitSHA: "abc1234"},
		},
	}
	if diff := cmp.Diff(wire.PromoteResponse{Decision: wantFullDecision, Receipt: &wantReceipt, Audit: &wantAudit}, promGot, ignoreVerdictsJSON); diff != "" {
		t.Fatalf("PromoteResponse mismatch (-want +got):\n%s", diff)
	}
	if got := ctrl.directory.AuthorLookupCount("alice"); got != 2 {
		t.Fatalf("expected 2 singleflight author lookups (1 per request), got %d", got)
	}
	if got := ctrl.artifacts.ArtifactLookupCount("api@v1"); got != 2 {
		t.Fatalf("api@v1: expected 2 lookups, got %d", got)
	}

	// Duplicate promotion returns 409 Conflict without duplicating ledger entries.
	dupRec := doJSONRequest(t, handler, "/v1/releases/REL-602/promote",
		`{"release":{"initiator":"alice","bundle":{"refs":["api@v1","worker@v1","web@v1"]}},"destination":{"env":"prod"}}`,
		headers,
	)
	if dupRec.Code != http.StatusConflict {
		t.Fatalf("duplicate promote status = %d, want 409 (body=%s)", dupRec.Code, dupRec.Body.String())
	}

	// Both multi-instance regex policies (no-wip-commits, no-dev-artifacts) fire independently.
	ctrl.artifacts.SeedArtifact(domain.ArtifactRecord{
		ID:        "api@v3-dev",
		Digest:    "sha256:wip",
		CommitSHA: "wip-999",
		KeyID:     "releng-2026",
		Signature: ctrl.keystore.Sign("releng-2026", "sha256:wip"),
		CreatedAt: ctrl.now.Add(-1 * time.Hour),
	})
	ctrl.artifacts.SeedVulnReport("sha256:wip", domain.VulnReport{ArtifactID: "api@v3-dev"})

	wipRec := doJSONRequest(t, handler, "/v1/releases/REL-603/promote",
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
	wantWip := wire.PromoteResponse{
		Decision: domain.GateDecision{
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
		},
	}
	if diff := cmp.Diff(wantWip, gotWip, ignoreVerdictsJSON); diff != "" {
		t.Fatalf("blocked PromoteResponse mismatch (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]domain.PromotionReceipt{wantReceipt}, ctrl.ledger.RecordedPromotions()); diff != "" {
		t.Fatalf("RecordedPromotions mismatch (-want +got):\n%s", diff)
	}
}

func TestIntegration_InboundIOFailureModesMapToHTTPStatus(t *testing.T) {
	handler, ctrl := setUpIntegration(t)

	sha := ctrl.gitRepo.SeedCommit("alice@example.com")
	ctrl.directory.SeedEmail("alice@example.com", "alice")
	ctrl.directory.SeedAuthor(domain.AuthorProfile{Handle: "alice", TenureDays: 500, SecurityTrained: true})
	ctrl.artifacts.SeedArtifact(domain.ArtifactRecord{
		ID: "api@v1", Digest: "sha256:api@v1", CommitSHA: "deadbeef",
		KeyID: "releng-2026", Signature: ctrl.keystore.Sign("releng-2026", "sha256:api@v1"),
		CreatedAt: ctrl.now.Add(-1 * time.Hour),
	})
	ctrl.artifacts.SeedVulnReport("sha256:api@v1", domain.VulnReport{ArtifactID: "api@v1"})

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
			body:       `{"ref":"refs/heads/main","head_commit":{"id":"` + string(sha) + `"},"artifacts":["api@v1"]}`,
			headers:    map[string]string{auth.HeaderCallerSubject: "git-webhook", gatekeeper.HeaderWebhookDelivery: "CI-1"},
			wantStatus: http.StatusBadRequest,
			wantSubstr: "refs/tags/",
		},
		{
			name:       "missing webhook delivery header blocks write",
			path:       "/webhooks/git-tag",
			body:       `{"ref":"refs/tags/prod/v1.0.0","head_commit":{"id":"` + string(sha) + `"},"artifacts":["api@v1"]}`,
			headers:    authed,
			wantStatus: http.StatusBadRequest,
			wantSubstr: gatekeeper.HeaderWebhookDelivery,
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
			headers:    map[string]string{auth.HeaderCallerSubject: "git-webhook", gatekeeper.HeaderWebhookDelivery: "CI-2"},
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
	if ctrl.ledger.CommitCount() != 0 {
		t.Fatalf("expected 0 ledger commits across error cases, got %d", ctrl.ledger.CommitCount())
	}
}

func TestIntegration_FreezeWindowReadsLivePolicyFileOncePerRequest(t *testing.T) {
	handler, ctrl := setUpIntegration(t)

	ctrl.policyFile.SetFreezeWindow(domain.FreezeWindow{
		Start:  ctrl.now.Add(-1 * time.Hour),
		End:    ctrl.now.Add(4 * time.Hour),
		Reason: "Black Friday freeze",
	})
	ctrl.directory.SeedAuthor(domain.AuthorProfile{Handle: "alice", TenureDays: 500, SecurityTrained: true})
	sig := ctrl.keystore.Sign("releng-2026", "sha256:aaa")
	ctrl.artifacts.SeedArtifact(domain.ArtifactRecord{
		ID: "api@v2", Digest: "sha256:aaa", CommitSHA: "abc123",
		KeyID: "releng-2026", Signature: sig, CreatedAt: ctrl.now.Add(-30 * time.Minute),
	})
	ctrl.artifacts.SeedVulnReport("sha256:aaa", domain.VulnReport{ArtifactID: "api@v2"})

	platformCaller := domain.Caller{Subject: "ci-bot", Team: "platform"}
	headers := map[string]string{
		auth.HeaderCallerSubject: "ci-bot",
		auth.HeaderCallerTeam:    "platform",
	}
	body := `{"release":{"initiator":"alice","bundle":{"refs":["api@v2"]}},"destination":{"env":"prod"}}`

	blockedRec := doJSONRequest(t, handler, "/v1/releases/REL-701/promote", body, headers)
	if blockedRec.Code != http.StatusOK {
		t.Fatalf("blocked status = %d, body = %s", blockedRec.Code, blockedRec.Body.String())
	}
	var blockedGot wire.PromoteResponse
	if err := json.Unmarshal(blockedRec.Body.Bytes(), &blockedGot); err != nil {
		t.Fatalf("unmarshal blocked: %v", err)
	}
	wantBlocked := wire.PromoteResponse{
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
	if diff := cmp.Diff(wantBlocked, blockedGot, ignoreVerdictsJSON); diff != "" {
		t.Fatalf("blocked PromoteResponse mismatch (-want +got):\n%s", diff)
	}
	if ctrl.ledger.CommitCount() != 0 {
		t.Fatalf("expected 0 ledger commits on blocked promotion, got %d", ctrl.ledger.CommitCount())
	}

	// Clearing freeze.json live on disk takes effect on the next request without restarting the server.
	ctrl.policyFile.Clear()
	okRec := doJSONRequest(t, handler, "/v1/releases/REL-701/promote", body, headers)
	if okRec.Code != http.StatusOK {
		t.Fatalf("allowed status = %d, body = %s", okRec.Code, okRec.Body.String())
	}
	var okGot wire.PromoteResponse
	if err := json.Unmarshal(okRec.Body.Bytes(), &okGot); err != nil {
		t.Fatalf("unmarshal allowed: %v", err)
	}
	wantReceipt := domain.PromotionReceipt{
		PromotionID:   "promo-0001",
		Env:           domain.EnvProd,
		ArtifactIDs:   []domain.ArtifactID{"api@v2"},
		PromotedBy:    "alice",
		ApprovedBy:    platformCaller,
		TicketID:      "REL-701",
		RecordedAt:    ctrl.now,
		LedgerVersion: 1,
	}
	wantAudit := domain.PromotionAudit{
		PromotionID:       "promo-0001",
		LedgerVersion:     1,
		TicketID:          "REL-701",
		TargetEnv:         domain.EnvProd,
		Initiator:         "alice",
		InitiatorRisk:     0,
		EmergencyOverride: false,
		EnvPromotionCount: 1,
		Artifacts: []domain.PromotedArtifactAudit{
			{ArtifactID: "api@v2", Digest: "sha256:aaa", CommitSHA: "abc123"},
		},
	}
	wantAllowed := wire.PromoteResponse{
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
		Audit:   &wantAudit,
	}
	if diff := cmp.Diff(wantAllowed, okGot, ignoreVerdictsJSON); diff != "" {
		t.Fatalf("allowed PromoteResponse mismatch (-want +got):\n%s", diff)
	}
	if ctrl.policyFile.ReadCount() != 2 {
		t.Fatalf("expected 2 policyfile reads (1 per request), got %d", ctrl.policyFile.ReadCount())
	}
	if diff := cmp.Diff([]domain.PromotionReceipt{wantReceipt}, ctrl.ledger.RecordedPromotions()); diff != "" {
		t.Fatalf("RecordedPromotions mismatch (-want +got):\n%s", diff)
	}
}

func TestIntegration_AuthorRiskDiamondSharesSingleflightWithAuthorTrust(t *testing.T) {
	handler, ctrl := setUpIntegration(t)

	// Risk score = 45 (1 incident) + 30 (untrained) = 75: still TrustStandard,
	// not TrustUntrusted, yet caught once at prod gate by author-risk policy.
	ctrl.directory.SeedAuthor(domain.AuthorProfile{Handle: "bob", TenureDays: 400, SecurityTrained: false, RecentIncidents: 1})
	artifactsList := []domain.ArtifactID{"api@v1", "worker@v1", "web@v1"}
	for _, id := range artifactsList {
		d := "sha256:" + string(id)
		ctrl.artifacts.SeedArtifact(domain.ArtifactRecord{
			ID: id, Digest: d, CommitSHA: "abc",
			KeyID: "releng-2026", Signature: ctrl.keystore.Sign("releng-2026", d),
			CreatedAt: ctrl.now.Add(-1 * time.Hour),
		})
		ctrl.artifacts.SeedVulnReport(d, domain.VulnReport{ArtifactID: id})
	}

	caller := domain.Caller{Subject: "ci", Team: "eng"}
	rec := doJSONRequest(t, handler, "/v1/dry-run",
		`{"change":{"author":"bob","artifacts":["api@v1","worker@v1","web@v1"]},"target_track":"prod"}`,
		map[string]string{
			auth.HeaderCallerSubject: "ci",
			auth.HeaderCallerTeam:    "eng",
		},
	)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var got wire.DryRunResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	want := wire.DryRunResponse{
		Decision: domain.GateDecision{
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
		},
	}
	if diff := cmp.Diff(want, got, ignoreVerdictsJSON); diff != "" {
		t.Fatalf("DryRunResponse mismatch (-want +got):\n%s", diff)
	}
	if got := ctrl.directory.AuthorLookupCount("bob"); got != 1 {
		t.Fatalf("expected 1 singleflight directory author lookup shared by author-trust & author-risk, got %d", got)
	}
}

func TestIntegration_PromoteEnvAsyncTicketRoutingAndSingleflight(t *testing.T) {
	handler, ctrl := setUpIntegration(t)
	ctrl.directory.SetLookupDelay(8 * time.Millisecond)

	ctrl.directory.SeedAuthor(domain.AuthorProfile{Handle: "alice", TenureDays: 500, SecurityTrained: true})
	ctrl.directory.SeedTicketRoute("REL-ROUTE-1", domain.EnvProd)
	artifactsList := []domain.ArtifactID{"api@v1", "worker@v1", "web@v1"}
	for _, id := range artifactsList {
		d := "sha256:" + string(id)
		ctrl.artifacts.SeedArtifact(domain.ArtifactRecord{
			ID: id, Digest: d, CommitSHA: "abc123",
			KeyID: "releng-2026", Signature: ctrl.keystore.Sign("releng-2026", d),
			CreatedAt: ctrl.now.Add(-1 * time.Hour),
		})
		ctrl.artifacts.SeedVulnReport(d, domain.VulnReport{ArtifactID: id})
	}

	caller := domain.Caller{Subject: "release-bot", Team: "releng"}
	headers := map[string]string{
		auth.HeaderCallerSubject: "release-bot",
		auth.HeaderCallerTeam:    "releng",
	}

	routedRec := doJSONRequest(t, handler, "/v1/releases/REL-ROUTE-1/promote",
		`{"release":{"initiator":"alice","bundle":{"refs":["api@v1","worker@v1","web@v1"]}}}`,
		headers,
	)
	if routedRec.Code != http.StatusOK {
		t.Fatalf("routed status = %d, body = %s", routedRec.Code, routedRec.Body.String())
	}
	var routedGot wire.PromoteResponse
	if err := json.Unmarshal(routedRec.Body.Bytes(), &routedGot); err != nil {
		t.Fatalf("unmarshal routed: %v", err)
	}
	wantRoutedReceipt := domain.PromotionReceipt{
		PromotionID:   "promo-0001",
		Env:           domain.EnvProd,
		ArtifactIDs:   artifactsList,
		PromotedBy:    "alice",
		ApprovedBy:    caller,
		TicketID:      "REL-ROUTE-1",
		RecordedAt:    ctrl.now,
		LedgerVersion: 1,
	}
	wantRoutedAudit := domain.PromotionAudit{
		PromotionID:       "promo-0001",
		LedgerVersion:     1,
		TicketID:          "REL-ROUTE-1",
		TargetEnv:         domain.EnvProd,
		Initiator:         "alice",
		InitiatorRisk:     0,
		EmergencyOverride: false,
		EnvPromotionCount: 1,
		Artifacts: []domain.PromotedArtifactAudit{
			{ArtifactID: "api@v1", Digest: "sha256:api@v1", CommitSHA: "abc123"},
			{ArtifactID: "worker@v1", Digest: "sha256:worker@v1", CommitSHA: "abc123"},
			{ArtifactID: "web@v1", Digest: "sha256:web@v1", CommitSHA: "abc123"},
		},
	}
	wantRouted := wire.PromoteResponse{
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
		Audit:   &wantRoutedAudit,
	}
	if diff := cmp.Diff(wantRouted, routedGot, ignoreVerdictsJSON); diff != "" {
		t.Fatalf("routed PromoteResponse mismatch (-want +got):\n%s", diff)
	}
	if got := ctrl.directory.TicketRouteLookupCount("REL-ROUTE-1"); got != 1 {
		t.Fatalf("expected 1 singleflight ticket-route lookup across all plugins, got %d", got)
	}

	explicitRec := doJSONRequest(t, handler, "/v1/releases/REL-EXPLICIT/promote",
		`{"release":{"initiator":"alice","bundle":{"refs":["api@v1"]}},"destination":{"env":"staging"}}`,
		headers,
	)
	if explicitRec.Code != http.StatusOK {
		t.Fatalf("explicit status = %d, body = %s", explicitRec.Code, explicitRec.Body.String())
	}
	var explicitGot wire.PromoteResponse
	if err := json.Unmarshal(explicitRec.Body.Bytes(), &explicitGot); err != nil {
		t.Fatalf("unmarshal explicit: %v", err)
	}
	wantExplicitReceipt := domain.PromotionReceipt{
		PromotionID:   "promo-0002",
		Env:           domain.EnvStaging,
		ArtifactIDs:   []domain.ArtifactID{"api@v1"},
		PromotedBy:    "alice",
		ApprovedBy:    caller,
		TicketID:      "REL-EXPLICIT",
		RecordedAt:    ctrl.now,
		LedgerVersion: 2,
	}
	wantExplicitAudit := domain.PromotionAudit{
		PromotionID:       "promo-0002",
		LedgerVersion:     2,
		TicketID:          "REL-EXPLICIT",
		TargetEnv:         domain.EnvStaging,
		Initiator:         "alice",
		InitiatorRisk:     0,
		EmergencyOverride: false,
		EnvPromotionCount: 1,
		Artifacts: []domain.PromotedArtifactAudit{
			{ArtifactID: "api@v1", Digest: "sha256:api@v1", CommitSHA: "abc123"},
		},
	}
	wantExplicit := wire.PromoteResponse{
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
		Audit:   &wantExplicitAudit,
	}
	if diff := cmp.Diff(wantExplicit, explicitGot, ignoreVerdictsJSON); diff != "" {
		t.Fatalf("explicit PromoteResponse mismatch (-want +got):\n%s", diff)
	}
	if got := ctrl.directory.TicketRouteLookupCount("REL-EXPLICIT"); got != 0 {
		t.Fatalf("expected 0 ticket-route lookups when destination.env is set, got %d", got)
	}

	missingRec := doJSONRequest(t, handler, "/v1/releases/REL-MISSING/promote",
		`{"release":{"initiator":"alice","bundle":{"refs":["api@v1"]}}}`,
		headers,
	)
	if missingRec.Code != http.StatusNotFound {
		t.Fatalf("missing ticket status = %d, want 404 (body=%s)", missingRec.Code, missingRec.Body.String())
	}
	if diff := cmp.Diff([]domain.PromotionReceipt{wantRoutedReceipt, wantExplicitReceipt}, ctrl.ledger.RecordedPromotions()); diff != "" {
		t.Fatalf("RecordedPromotions mismatch (-want +got):\n%s", diff)
	}
}

func TestIntegration_CommitPromoteLazyAsyncTreeAndSingleflight(t *testing.T) {
	handler, ctrl := setUpIntegration(t)
	ctrl.artifacts.SetLookupDelay(8 * time.Millisecond)
	ctrl.directory.SetLookupDelay(8 * time.Millisecond)

	sha := ctrl.gitRepo.SeedCommit("alice@example.com")
	ctrl.directory.SeedEmail("alice@example.com", "alice")
	ctrl.directory.SeedAuthor(domain.AuthorProfile{Handle: "alice", TenureDays: 500, SecurityTrained: true})
	artifactsList := []domain.ArtifactID{"api@v1", "worker@v1", "web@v1"}
	for _, id := range artifactsList {
		digest := "sha256:" + string(id)
		ctrl.artifacts.SeedArtifact(domain.ArtifactRecord{
			ID:        id,
			Digest:    digest,
			CommitSHA: sha,
			KeyID:     "releng-2026",
			Signature: ctrl.keystore.Sign("releng-2026", digest),
			CreatedAt: ctrl.now.Add(-2 * time.Hour),
		})
		ctrl.artifacts.SeedVulnReport(digest, domain.VulnReport{ArtifactID: id, High: 1})
	}

	caller := domain.Caller{Subject: "git-webhook", Team: "ci", IsBot: true}
	rec := doJSONRequest(t, handler, "/webhooks/git-tag",
		`{"ref":"refs/tags/prod/v1.0.0","head_commit":{"id":"`+string(sha)+`"},"artifacts":["api@v1","worker@v1","web@v1"],"repository":"acme/payments"}`,
		map[string]string{
			auth.HeaderCallerSubject:         "git-webhook",
			auth.HeaderCallerTeam:            "ci",
			auth.HeaderCallerBot:             "true",
			gatekeeper.HeaderWebhookDelivery: "CI-77",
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
		RecordedAt:    ctrl.now,
		LedgerVersion: 1,
	}
	wantAudit := domain.PromotionAudit{
		PromotionID:       "promo-0001",
		LedgerVersion:     1,
		TicketID:          "CI-77",
		TargetEnv:         domain.EnvProd,
		Initiator:         "alice",
		InitiatorRisk:     0,
		EmergencyOverride: false,
		EnvPromotionCount: 1,
		Artifacts: []domain.PromotedArtifactAudit{
			{ArtifactID: "api@v1", Digest: "sha256:api@v1", CommitSHA: sha},
			{ArtifactID: "worker@v1", Digest: "sha256:worker@v1", CommitSHA: sha},
			{ArtifactID: "web@v1", Digest: "sha256:web@v1", CommitSHA: sha},
		},
	}
	want := wire.PromoteResponse{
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
		Receipt: &wantReceipt,
		Audit:   &wantAudit,
	}
	if diff := cmp.Diff(want, got, ignoreVerdictsJSON); diff != "" {
		t.Fatalf("PromoteResponse mismatch (-want +got):\n%s", diff)
	}
	if ctrl.directory.EmailLookupCount("alice@example.com") != 1 {
		t.Fatalf("expected 1 directory email lookup, got %d", ctrl.directory.EmailLookupCount("alice@example.com"))
	}
	if ctrl.directory.AuthorLookupCount("alice") != 1 {
		t.Fatalf("expected 1 directory author lookup, got %d", ctrl.directory.AuthorLookupCount("alice"))
	}
	if ctrl.policyFile.ReadCount() != 1 {
		t.Fatalf("expected 1 freeze.json read across 3 artifacts, got %d", ctrl.policyFile.ReadCount())
	}
	if diff := cmp.Diff([]domain.PromotionReceipt{wantReceipt}, ctrl.ledger.RecordedPromotions()); diff != "" {
		t.Fatalf("RecordedPromotions mismatch (-want +got):\n%s", diff)
	}
}

func TestIntegration_BatchCheckSharesSingleAuthorLookupAcrossThreeLifetimes(t *testing.T) {
	handler, ctrl := setUpIntegration(t)
	ctrl.artifacts.SetLookupDelay(8 * time.Millisecond)
	ctrl.directory.SetLookupDelay(8 * time.Millisecond)

	// Active freeze must NOT affect batch-check (which reuses ArtifactAssessment
	// without GateScope policies or freeze.json).
	ctrl.policyFile.SetFreezeWindow(domain.FreezeWindow{
		Start:  ctrl.now.Add(-1 * time.Hour),
		End:    ctrl.now.Add(2 * time.Hour),
		Reason: "holiday freeze",
	})
	ctrl.directory.SeedAuthor(domain.AuthorProfile{Handle: "alice", TenureDays: 500, SecurityTrained: true})

	signedDigest := "sha256:api-v1"
	ctrl.artifacts.SeedArtifact(domain.ArtifactRecord{
		ID:        "api@v1",
		Digest:    signedDigest,
		CommitSHA: "abc123",
		KeyID:     "releng-2026",
		Signature: ctrl.keystore.Sign("releng-2026", signedDigest),
		CreatedAt: ctrl.now.Add(-2 * time.Hour),
	})
	ctrl.artifacts.SeedVulnReport(signedDigest, domain.VulnReport{ArtifactID: "api@v1", High: 1})

	// Unsigned artifact: allowed in staging for maintainer alice, blocked in prod.
	unsignedDigest := "sha256:canary-v1"
	ctrl.artifacts.SeedArtifact(domain.ArtifactRecord{
		ID:        "canary@v1",
		Digest:    unsignedDigest,
		CommitSHA: "def456",
		CreatedAt: ctrl.now.Add(-1 * time.Hour),
	})
	ctrl.artifacts.SeedVulnReport(unsignedDigest, domain.VulnReport{ArtifactID: "canary@v1"})

	caller := domain.Caller{Subject: "release-dashboard", Team: "platform"}
	rec := doJSONRequest(t, handler, "/v1/deployments/batch-check",
		`{"author":"alice","deployments":[{"env":"staging","artifacts":["api@v1","canary@v1"]},{"env":"prod","artifacts":["api@v1","canary@v1"]}]}`,
		map[string]string{
			auth.HeaderCallerSubject: "release-dashboard",
			auth.HeaderCallerTeam:    "platform",
		},
	)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var got wire.BatchCheckResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	want := wire.BatchCheckResponse{
		Result: domain.BatchCheckResult{
			Allowed:        false,
			Initiator:      "alice",
			InitiatorTrust: domain.TrustMaintainer,
			RequestedBy:    caller,
			Deployments: []domain.DeploymentCheck{
				{
					TargetEnv: domain.EnvStaging,
					Allowed:   true,
					Assessments: []domain.ArtifactAssessment{
						{ArtifactID: "api@v1", Digest: signedDigest, Allowed: true},
						{ArtifactID: "canary@v1", Digest: unsignedDigest, Allowed: true},
					},
				},
				{
					TargetEnv: domain.EnvProd,
					Allowed:   false,
					Assessments: []domain.ArtifactAssessment{
						{ArtifactID: "api@v1", Digest: signedDigest, Allowed: true},
						{ArtifactID: "canary@v1", Digest: unsignedDigest, Allowed: false},
					},
					BlockingReasons: []string{
						"canary@v1 [signature]: prod requires signed artifacts",
					},
				},
			},
		},
	}
	if diff := cmp.Diff(want, got, ignoreVerdictsJSON); diff != "" {
		t.Fatalf("BatchCheckResponse mismatch (-want +got):\n%s", diff)
	}
	if ctrl.directory.AuthorLookupCount("alice") != 1 {
		t.Fatalf("expected 1 directory author lookup across 2 deployments x 2 artifacts, got %d", ctrl.directory.AuthorLookupCount("alice"))
	}
	if ctrl.artifacts.ArtifactLookupCount("api@v1") != 1 || ctrl.artifacts.ArtifactLookupCount("canary@v1") != 1 {
		t.Fatalf("expected 1 artifact lookup per unique ID across staging+prod via EnterKeyed, got api=%d canary=%d",
			ctrl.artifacts.ArtifactLookupCount("api@v1"), ctrl.artifacts.ArtifactLookupCount("canary@v1"))
	}
	if ctrl.artifacts.VulnLookupCount(signedDigest) != 1 || ctrl.artifacts.VulnLookupCount(unsignedDigest) != 1 {
		t.Fatalf("expected 1 vuln lookup per unique digest across staging+prod, got api=%d canary=%d",
			ctrl.artifacts.VulnLookupCount(signedDigest), ctrl.artifacts.VulnLookupCount(unsignedDigest))
	}
	if ctrl.keystore.LookupCount("releng-2026") != 1 {
		t.Fatalf("expected 1 keystore verify for api@v1 across staging+prod, got %d", ctrl.keystore.LookupCount("releng-2026"))
	}
	if ctrl.policyFile.ReadCount() != 0 {
		t.Fatalf("expected 0 freeze.json reads during batch-check, got %d", ctrl.policyFile.ReadCount())
	}
	if ctrl.ledger.CommitCount() != 0 {
		t.Fatalf("expected 0 ledger commits during batch-check, got %d", ctrl.ledger.CommitCount())
	}
}

func TestIntegration_PromotedScopeReusesPreWriteCachesAndReadsPostWriteLedger(t *testing.T) {
	handler, ctrl := setUpIntegration(t)
	ctrl.directory.SeedAuthor(domain.AuthorProfile{Handle: "alice", TenureDays: 500, SecurityTrained: true})
	ctrl.policyFile.SetFreezeWindow(domain.FreezeWindow{
		Start:  ctrl.now.Add(-1 * time.Hour),
		End:    ctrl.now.Add(2 * time.Hour),
		Reason: "holiday freeze",
	})
	for _, id := range []domain.ArtifactID{"api@v1", "worker@v1"} {
		d := "sha256:" + string(id)
		ctrl.artifacts.SeedArtifact(domain.ArtifactRecord{
			ID:        id,
			Digest:    d,
			CommitSHA: domain.CommitSHA("sha-" + string(id)),
			BuiltBy:   "alice",
			KeyID:     "releng-2026",
			Signature: ctrl.keystore.Sign("releng-2026", d),
			CreatedAt: ctrl.now.Add(-1 * time.Hour),
		})
		ctrl.artifacts.SeedVulnReport(d, domain.VulnReport{ArtifactID: id})
	}

	oncallHeaders := map[string]string{
		auth.HeaderCallerSubject: "sre-alice",
		auth.HeaderCallerTeam:    "oncall",
	}
	rec1 := doJSONRequest(t, handler, "/v1/releases/REL-EMG-1/promote",
		`{"release":{"initiator":"alice","bundle":{"refs":["api@v1"]}},"destination":{"env":"prod"}}`,
		oncallHeaders,
	)
	if rec1.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec1.Code, rec1.Body.String())
	}
	var got1 wire.PromoteResponse
	if err := json.Unmarshal(rec1.Body.Bytes(), &got1); err != nil {
		t.Fatalf("unmarshal 1: %v", err)
	}
	wantAudit1 := &domain.PromotionAudit{
		PromotionID:       "promo-0001",
		LedgerVersion:     1,
		TicketID:          "REL-EMG-1",
		TargetEnv:         domain.EnvProd,
		Initiator:         "alice",
		InitiatorRisk:     0,
		EmergencyOverride: true,
		EnvPromotionCount: 1,
		Artifacts: []domain.PromotedArtifactAudit{
			{ArtifactID: "api@v1", Digest: "sha256:api@v1", CommitSHA: "sha-api@v1", BuiltBy: "alice"},
		},
	}
	if diff := cmp.Diff(wantAudit1, got1.Audit); diff != "" {
		t.Fatalf("emergency Audit mismatch (-want +got):\n%s", diff)
	}
	if ctrl.directory.AuthorLookupCount("alice") != 1 {
		t.Fatalf("expected 1 author lookup (reused by PromotedScope), got %d", ctrl.directory.AuthorLookupCount("alice"))
	}
	if ctrl.policyFile.ReadCount() != 1 {
		t.Fatalf("expected 1 freeze.json read (reused by PromotedScope), got %d", ctrl.policyFile.ReadCount())
	}
	if ctrl.artifacts.ArtifactLookupCount("api@v1") != 1 {
		t.Fatalf("expected 1 artifact lookup (reused via ArtifactEntityScope), got %d", ctrl.artifacts.ArtifactLookupCount("api@v1"))
	}

	// Clear freeze and promote a second artifact to prod; post-write EnvPromotionCount becomes 2.
	ctrl.policyFile.Clear()
	rec2 := doJSONRequest(t, handler, "/v1/releases/REL-2/promote",
		`{"release":{"initiator":"alice","bundle":{"refs":["worker@v1"]}},"destination":{"env":"prod"}}`,
		oncallHeaders,
	)
	if rec2.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec2.Code, rec2.Body.String())
	}
	var got2 wire.PromoteResponse
	if err := json.Unmarshal(rec2.Body.Bytes(), &got2); err != nil {
		t.Fatalf("unmarshal 2: %v", err)
	}
	if got2.Audit == nil || got2.Audit.EmergencyOverride || got2.Audit.EnvPromotionCount != 2 {
		t.Fatalf("unexpected second audit: %+v", got2.Audit)
	}
}

func TestIntegration_BuilderRiskSharesAuthorEntityKeyedPoolWithInitiator(t *testing.T) {
	handler, ctrl := setUpIntegration(t)
	ctrl.directory.SeedAuthor(domain.AuthorProfile{Handle: "alice", TenureDays: 500, SecurityTrained: true})                     // risk 0
	ctrl.directory.SeedAuthor(domain.AuthorProfile{Handle: "bob", TenureDays: 400, SecurityTrained: false, RecentIncidents: 1}) // risk 75

	seedBuilt := func(id domain.ArtifactID, builder domain.AuthorHandle) {
		d := "sha256:" + string(id)
		ctrl.artifacts.SeedArtifact(domain.ArtifactRecord{
			ID:        id,
			Digest:    d,
			CommitSHA: "aaa111",
			BuiltBy:   builder,
			KeyID:     "releng-2026",
			Signature: ctrl.keystore.Sign("releng-2026", d),
			CreatedAt: ctrl.now.Add(-1 * time.Hour),
		})
		ctrl.artifacts.SeedVulnReport(d, domain.VulnReport{ArtifactID: id})
	}
	seedBuilt("alice1@v1", "alice")
	seedBuilt("alice2@v1", "alice")
	seedBuilt("bob1@v1", "bob")
	seedBuilt("bob2@v1", "bob")

	headers := map[string]string{
		auth.HeaderCallerSubject: "ci-runner",
		auth.HeaderCallerTeam:    "platform",
	}

	// Alice initiates prod dry-run of 2 alice-built + 2 bob-built artifacts:
	// AuthorEntityScope coalesces initiator + builder lookups to 1x alice and 1x bob.
	rec := doJSONRequest(t, handler, "/v1/dry-run",
		`{"change":{"author":"alice","artifacts":["alice1@v1","alice2@v1","bob1@v1","bob2@v1"]},"target_track":"prod"}`,
		headers,
	)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var got wire.DryRunResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	wantBlockers := []string{
		`bob1@v1 [artifact-builder-risk]: artifact builder "bob" risk score 75 meets or exceeds prod limit 50`,
		`bob2@v1 [artifact-builder-risk]: artifact builder "bob" risk score 75 meets or exceeds prod limit 50`,
	}
	if got.Decision.Allowed {
		t.Fatal("expected high-risk builder to block prod dry-run")
	}
	if diff := cmp.Diff(wantBlockers, got.Decision.BlockingReasons); diff != "" {
		t.Fatalf("BlockingReasons mismatch (-want +got):\n%s", diff)
	}
	if ctrl.directory.AuthorLookupCount("alice") != 1 {
		t.Fatalf("expected 1 coalesced alice lookup (initiator + 2 artifacts), got %d", ctrl.directory.AuthorLookupCount("alice"))
	}
	if ctrl.directory.AuthorLookupCount("bob") != 1 {
		t.Fatalf("expected 1 coalesced bob lookup (2 artifacts), got %d", ctrl.directory.AuthorLookupCount("bob"))
	}
}
