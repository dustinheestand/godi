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
	"github.com/dustinheestand/godi/demo/collab/keystore/keystoretest"
	"github.com/dustinheestand/godi/demo/collab/ledger/ledgertest"
	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/demo/gatekeeper"
	"github.com/dustinheestand/godi/demo/wire"
)

var ignoreVerdictsJSON = cmp.Options{
	cmpopts.IgnoreFields(domain.ArtifactAssessment{}, "Verdicts"),
	cmpopts.IgnoreFields(domain.GateDecision{}, "GateVerdicts"),
}

type integrationController struct {
	now       time.Time
	artifacts *artifactstest.Controller
	directory *directorytest.Controller
	keystore  *keystoretest.Controller
	ledger    *ledgertest.Controller
	clock     *clocktest.Controller
}

// setUpIntegration wires the unmodified production ServiceModule() against the
// behavioral *test modules owned by each outside-world collaborator package.
func setUpIntegration(t *testing.T) (http.Handler, *integrationController) {
	t.Helper()
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	artMod, artCtrl := artifactstest.Module(t)
	dirMod, dirCtrl := directorytest.Module(t)
	ksMod, ksCtrl := keystoretest.Module(t)
	ledMod, ledCtrl := ledgertest.Module(t)
	clkMod, clkCtrl := clocktest.Module(t, now)

	var handler http.Handler
	app := fxtest.New(t,
		fx.NopLogger,
		artMod, dirMod, ksMod, ledMod, clkMod,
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
		now:       now,
		artifacts: artCtrl,
		directory: dirCtrl,
		keystore:  ksCtrl,
		ledger:    ledCtrl,
		clock:     clkCtrl,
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
	if diff := cmp.Diff(wire.PromoteResponse{Decision: wantFullDecision, Receipt: &wantReceipt}, promGot, ignoreVerdictsJSON); diff != "" {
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
	if ctrl.ledger.CommitCount() != 0 {
		t.Fatalf("expected 0 ledger commits across error cases, got %d", ctrl.ledger.CommitCount())
	}
}
