// Package contracttest defines a shared black-box HTTP contract test suite for
// any Release Gatekeeper implementation.
//
// In addition to verifying HTTP status codes and JSON responses, the suite
// enforces production invariants—singleflight/deduplication counts, parallel
// branch execution, lazy skipping of unused lookups, live filesystem policy
// reloads, and real Ed25519 signature checks—so implementations can be compared
// apples-to-apples without shortcuts.
package contracttest

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/dustinheestand/godi/demo/collab/artifacts"
	"github.com/dustinheestand/godi/demo/collab/artifacts/artifactstest"
	"github.com/dustinheestand/godi/demo/collab/auth"
	"github.com/dustinheestand/godi/demo/collab/clock"
	"github.com/dustinheestand/godi/demo/collab/clock/clocktest"
	"github.com/dustinheestand/godi/demo/collab/directory"
	"github.com/dustinheestand/godi/demo/collab/directory/directorytest"
	"github.com/dustinheestand/godi/demo/collab/gitrepo"
	"github.com/dustinheestand/godi/demo/collab/gitrepo/gitrepotest"
	"github.com/dustinheestand/godi/demo/collab/keystore"
	"github.com/dustinheestand/godi/demo/collab/keystore/keystoretest"
	"github.com/dustinheestand/godi/demo/collab/ledger"
	"github.com/dustinheestand/godi/demo/collab/ledger/ledgertest"
	"github.com/dustinheestand/godi/demo/collab/policyfile"
	"github.com/dustinheestand/godi/demo/collab/policyfile/policyfiletest"
	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/demo/wire"
)

// Deps provides all real outbound collaborators and static configuration for
// building an http.Handler under test.
type Deps struct {
	Artifacts    *artifacts.Client
	Directory    *directory.Client
	GitRepo      *gitrepo.Client
	Keystore     *keystore.Store
	PolicyFile   *policyfile.Store
	Ledger       *ledger.Ledger
	Now          clock.NowFunc
	MaxProdAge   time.Duration
	MaxBodyBytes int64
}

// Factory constructs a Release Gatekeeper http.Handler wired with deps.
type Factory func(t *testing.T, deps Deps) http.Handler

type harness struct {
	handler http.Handler
	now     time.Time
	art     *artifactstest.Controller
	dir     *directorytest.Controller
	git     *gitrepotest.Controller
	ks      *keystoretest.Controller
	pf      *policyfiletest.Controller
	led     *ledgertest.Controller
	clk     *clocktest.Controller
}

func newHarness(t *testing.T, newHandler Factory, maxBody int64) *harness {
	t.Helper()
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	artClient, artCtrl := artifactstest.New(t)
	dirClient, dirCtrl := directorytest.New(t)
	gitClient, gitCtrl := gitrepotest.New(t)
	ks, ksCtrl := keystoretest.New(t)
	pf, pfCtrl := policyfiletest.New(t)
	led, ledCtrl := ledgertest.New(t)
	nowFn, clkCtrl := clocktest.New(t, now)

	h := newHandler(t, Deps{
		Artifacts:    artClient,
		Directory:    dirClient,
		GitRepo:      gitClient,
		Keystore:     ks,
		PolicyFile:   pf,
		Ledger:       led,
		Now:          nowFn,
		MaxProdAge:   24 * time.Hour,
		MaxBodyBytes: maxBody,
	})
	return &harness{
		handler: h,
		now:     now,
		art:     artCtrl,
		dir:     dirCtrl,
		git:     gitCtrl,
		ks:      ksCtrl,
		pf:      pfCtrl,
		led:     ledCtrl,
		clk:     clkCtrl,
	}
}

func (h *harness) post(t *testing.T, path, body string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.handler.ServeHTTP(rec, req)
	return rec
}

func (h *harness) seedSignedBundle(ids ...domain.ArtifactID) {
	for _, id := range ids {
		d := "sha256:" + string(id)
		h.art.SeedArtifact(domain.ArtifactRecord{
			ID:        id,
			Digest:    d,
			CommitSHA: "abc1234",
			BuiltBy:   "alice",
			KeyID:     "releng-2026",
			Signature: h.ks.Sign("releng-2026", d),
			CreatedAt: h.now.Add(-2 * time.Hour),
		})
		h.art.SeedVulnReport(d, domain.VulnReport{ArtifactID: id, High: 1})
	}
}

var ignoreVerdicts = cmp.Options{
	cmpopts.IgnoreFields(domain.ArtifactAssessment{}, "Verdicts"),
	cmpopts.IgnoreFields(domain.GateDecision{}, "GateVerdicts"),
}

// Run executes the complete black-box HTTP contract suite against newHandler.
func Run(t *testing.T, newHandler Factory) {
	t.Run("DryRun_evaluatesAllowedAndBlockedArtifactsWithDedup", func(t *testing.T) {
		h := newHarness(t, newHandler, wire.DefaultMaxBodyBytes)
		h.dir.SeedAuthor(domain.AuthorProfile{Handle: "alice", TenureDays: 500, SecurityTrained: true})
		h.seedSignedBundle("api@v1", "worker@v1", "web@v1")

		headers := map[string]string{
			auth.HeaderCallerSubject: "ci-runner",
			auth.HeaderCallerTeam:    "platform",
			auth.HeaderCallerBot:     "true",
		}
		rec := h.post(t, "/v1/dry-run",
			`{"change":{"author":"alice","artifacts":["api@v1","worker@v1","web@v1"]},"target_track":"prod"}`,
			headers,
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
				Allowed:        true,
				TargetEnv:      domain.EnvProd,
				Initiator:      "alice",
				InitiatorTrust: domain.TrustMaintainer,
				RequestedBy:    domain.Caller{Subject: "ci-runner", Team: "platform", IsBot: true},
				Assessments: []domain.ArtifactAssessment{
					{ArtifactID: "api@v1", Digest: "sha256:api@v1", Allowed: true},
					{ArtifactID: "worker@v1", Digest: "sha256:worker@v1", Allowed: true},
					{ArtifactID: "web@v1", Digest: "sha256:web@v1", Allowed: true},
				},
			},
		}
		if diff := cmp.Diff(want, got, ignoreVerdicts); diff != "" {
			t.Fatalf("DryRunResponse mismatch (-want +got):\n%s", diff)
		}
		if h.dir.AuthorLookupCount("alice") != 1 {
			t.Fatalf("expected 1 author lookup across 3 artifacts, got %d", h.dir.AuthorLookupCount("alice"))
		}
		if h.pf.ReadCount() != 1 {
			t.Fatalf("expected 1 freeze.json read across 3 artifacts, got %d", h.pf.ReadCount())
		}
		if h.led.CommitCount() != 0 {
			t.Fatalf("expected 0 ledger commits on dry-run, got %d", h.led.CommitCount())
		}

		// Artifact failing all 5 artifact policies produces deterministic sorted blockers.
		h.art.SeedArtifact(domain.ArtifactRecord{
			ID:        "bad@v1-dev",
			Digest:    "sha256:bad",
			CommitSHA: "wip-001",
			CreatedAt: h.now.Add(-48 * time.Hour),
		})
		h.art.SeedVulnReport("sha256:bad", domain.VulnReport{ArtifactID: "bad@v1-dev", Critical: 1})

		badRec := h.post(t, "/v1/dry-run",
			`{"change":{"author":"alice","artifacts":["bad@v1-dev"]},"target_track":"prod"}`,
			headers,
		)
		if badRec.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", badRec.Code, badRec.Body.String())
		}
		var badGot wire.DryRunResponse
		if err := json.Unmarshal(badRec.Body.Bytes(), &badGot); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		wantReasons := []string{
			"bad@v1-dev [freshness]: artifact age 48h0m0s exceeds max 24h0m0s",
			"bad@v1-dev [no-dev-artifacts]: dev-tagged artifacts cannot be promoted",
			"bad@v1-dev [no-wip-commits]: artifacts built from WIP commits cannot be promoted",
			"bad@v1-dev [signature]: prod requires signed artifacts",
			"bad@v1-dev [vulnerabilities]: 1 critical vulnerabilities found",
		}
		if badGot.Decision.Allowed {
			t.Fatal("expected bad artifact to be blocked")
		}
		if diff := cmp.Diff(wantReasons, badGot.Decision.BlockingReasons); diff != "" {
			t.Fatalf("BlockingReasons mismatch (-want +got):\n%s", diff)
		}
	})

	t.Run("GatePolicies_blockOncePerRequestAndReadLiveFreezeFile", func(t *testing.T) {
		h := newHarness(t, newHandler, wire.DefaultMaxBodyBytes)
		h.dir.SeedAuthor(domain.AuthorProfile{Handle: "alice", TenureDays: 500, SecurityTrained: true})
		h.dir.SeedAuthor(domain.AuthorProfile{Handle: "bob", TenureDays: 400, SecurityTrained: false, RecentIncidents: 1})
		h.dir.SeedAuthor(domain.AuthorProfile{Handle: "eve", TenureDays: 10, SecurityTrained: false, RecentIncidents: 2})
		h.seedSignedBundle("api@v1", "worker@v1", "web@v1")
		h.pf.SetFreezeWindow(domain.FreezeWindow{
			Start:  h.now.Add(-1 * time.Hour),
			End:    h.now.Add(3 * time.Hour),
			Reason: "holiday prod freeze",
		})

		platformHeaders := map[string]string{
			auth.HeaderCallerSubject: "releng-bot",
			auth.HeaderCallerTeam:    "platform",
		}
		rec := h.post(t, "/v1/releases/REL-1/promote",
			`{"release":{"initiator":"alice","bundle":{"refs":["api@v1","worker@v1","web@v1"]}},"destination":{"env":"prod"}}`,
			platformHeaders,
		)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
		}
		var frozen wire.PromoteResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &frozen); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if frozen.Decision.Allowed || frozen.Receipt != nil {
			t.Fatalf("expected frozen promotion to be blocked without receipt: %+v", frozen)
		}
		wantFreezeReasons := []string{
			"[freeze-window]: holiday prod freeze (requires maintainer trust and oncall caller, got maintainer/platform)",
		}
		if diff := cmp.Diff(wantFreezeReasons, frozen.Decision.BlockingReasons); diff != "" {
			t.Fatalf("freeze BlockingReasons mismatch (-want +got):\n%s", diff)
		}
		for _, a := range frozen.Decision.Assessments {
			if !a.Allowed {
				t.Fatalf("expected artifact %s Allowed=true when only gate freeze blocked", a.ArtifactID)
			}
		}
		if h.pf.ReadCount() != 1 {
			t.Fatalf("expected 1 freeze.json read across 3 artifacts, got %d", h.pf.ReadCount())
		}
		if h.led.CommitCount() != 0 {
			t.Fatalf("expected 0 ledger commits when blocked, got %d", h.led.CommitCount())
		}

		// Oncall maintainer overrides active freeze.
		oncallRec := h.post(t, "/v1/dry-run",
			`{"change":{"author":"alice","artifacts":["api@v1"]},"target_track":"prod"}`,
			map[string]string{auth.HeaderCallerSubject: "sre-alice", auth.HeaderCallerTeam: "oncall"},
		)
		var oncallGot wire.DryRunResponse
		if err := json.Unmarshal(oncallRec.Body.Bytes(), &oncallGot); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if !oncallGot.Decision.Allowed {
			t.Fatalf("expected oncall maintainer to override freeze, blockers=%v", oncallGot.Decision.BlockingReasons)
		}

		// Clearing freeze.json live on disk unblocks immediately on the next request.
		h.pf.Clear()
		clearRec := h.post(t, "/v1/dry-run",
			`{"change":{"author":"bob","artifacts":["api@v1","worker@v1","web@v1"]},"target_track":"prod"}`,
			platformHeaders,
		)
		var bobGot wire.DryRunResponse
		if err := json.Unmarshal(clearRec.Body.Bytes(), &bobGot); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if bobGot.Decision.Allowed {
			t.Fatal("expected high-risk bob to be blocked in prod")
		}
		wantBobReasons := []string{
			"[author-risk]: author risk score 75 meets or exceeds prod limit 50",
			"api@v1 [vulnerabilities]: 1 high vulnerabilities exceed prod limit 0 for standard",
			"worker@v1 [vulnerabilities]: 1 high vulnerabilities exceed prod limit 0 for standard",
			"web@v1 [vulnerabilities]: 1 high vulnerabilities exceed prod limit 0 for standard",
		}
		if diff := cmp.Diff(wantBobReasons, bobGot.Decision.BlockingReasons); diff != "" {
			t.Fatalf("bob BlockingReasons mismatch (-want +got):\n%s", diff)
		}
		if h.dir.AuthorLookupCount("bob") != 1 {
			t.Fatalf("expected 1 author lookup for bob, got %d", h.dir.AuthorLookupCount("bob"))
		}

		// Untrusted author triggers both [author-risk] and [author-trust] once each.
		h.art.SeedVulnReport("sha256:api@v1", domain.VulnReport{ArtifactID: "api@v1"})
		eveRec := h.post(t, "/v1/dry-run",
			`{"change":{"author":"eve","artifacts":["api@v1"]},"target_track":"prod"}`,
			platformHeaders,
		)
		var eveGot wire.DryRunResponse
		if err := json.Unmarshal(eveRec.Body.Bytes(), &eveGot); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		wantEveReasons := []string{
			"[author-risk]: author risk score 100 meets or exceeds prod limit 50",
			`[author-trust]: author "eve" has untrusted standing for prod`,
		}
		if diff := cmp.Diff(wantEveReasons, eveGot.Decision.BlockingReasons); diff != "" {
			t.Fatalf("eve BlockingReasons mismatch (-want +got):\n%s", diff)
		}
	})

	t.Run("Promote_explicitEnvSkipsTicketLookupAndOmittedEnvRoutesLazily", func(t *testing.T) {
		h := newHarness(t, newHandler, wire.DefaultMaxBodyBytes)
		h.dir.SeedAuthor(domain.AuthorProfile{Handle: "alice", TenureDays: 500, SecurityTrained: true})
		h.dir.SeedTicketRoute("REL-ROUTED", domain.EnvProd)
		h.seedSignedBundle("api@v1", "worker@v1", "web@v1")
		headers := map[string]string{auth.HeaderCallerSubject: "releng-bot", auth.HeaderCallerTeam: "release"}

		// Explicit env must NOT query ticket routing.
		expRec := h.post(t, "/v1/releases/REL-EXPLICIT/promote",
			`{"release":{"initiator":"alice","bundle":{"refs":["api@v1"]}},"destination":{"env":"staging"}}`,
			headers,
		)
		if expRec.Code != http.StatusOK {
			t.Fatalf("explicit promote status = %d, body = %s", expRec.Code, expRec.Body.String())
		}
		var expGot wire.PromoteResponse
		if err := json.Unmarshal(expRec.Body.Bytes(), &expGot); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if expGot.Receipt == nil || expGot.Receipt.Env != "staging" || expGot.Receipt.TicketID != "REL-EXPLICIT" {
			t.Fatalf("unexpected explicit receipt: %+v", expGot.Receipt)
		}
		if h.dir.TicketRouteLookupCount("REL-EXPLICIT") != 0 {
			t.Fatalf("expected 0 ticket-route lookups when env is explicit, got %d", h.dir.TicketRouteLookupCount("REL-EXPLICIT"))
		}

		// Omitted destination.env lazily routes once across all 3 artifacts.
		routeRec := h.post(t, "/v1/releases/REL-ROUTED/promote",
			`{"release":{"initiator":"alice","bundle":{"refs":["api@v1","worker@v1","web@v1"]}}}`,
			headers,
		)
		if routeRec.Code != http.StatusOK {
			t.Fatalf("routed promote status = %d, body = %s", routeRec.Code, routeRec.Body.String())
		}
		var routeGot wire.PromoteResponse
		if err := json.Unmarshal(routeRec.Body.Bytes(), &routeGot); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if routeGot.Receipt == nil || routeGot.Receipt.Env != "prod" || routeGot.Receipt.LedgerVersion != 2 {
			t.Fatalf("unexpected routed receipt: %+v", routeGot.Receipt)
		}
		if h.dir.TicketRouteLookupCount("REL-ROUTED") != 1 {
			t.Fatalf("expected 1 deduplicated ticket-route lookup, got %d", h.dir.TicketRouteLookupCount("REL-ROUTED"))
		}

		// Re-promoting to prod returns 409 Conflict.
		dupRec := h.post(t, "/v1/releases/REL-DUP/promote",
			`{"release":{"initiator":"alice","bundle":{"refs":["api@v1"]}},"destination":{"env":"prod"}}`,
			headers,
		)
		if dupRec.Code != http.StatusConflict {
			t.Fatalf("duplicate status = %d, want 409 (body=%s)", dupRec.Code, dupRec.Body.String())
		}
	})

	t.Run("CommitPromote_runsAuthorAndArtifactBranchesInParallelWithSingleflight", func(t *testing.T) {
		h := newHarness(t, newHandler, wire.DefaultMaxBodyBytes)
		sha := h.git.SeedCommit("alice@example.com")
		h.dir.SeedEmail("alice@example.com", "alice")
		h.dir.SeedAuthor(domain.AuthorProfile{Handle: "alice", TenureDays: 500, SecurityTrained: true})
		ids := []domain.ArtifactID{"api@v1", "worker@v1", "web@v1"}
		h.seedSignedBundle(ids...)

		const delay = 25 * time.Millisecond
		h.dir.SetLookupDelay(delay)
		h.art.SetLookupDelay(delay)

		start := time.Now()
		rec := h.post(t, "/webhooks/git-tag",
			`{"ref":"refs/tags/prod/v1.0.0","head_commit":{"id":"`+string(sha)+`"},"artifacts":["api@v1","worker@v1","web@v1"],"repository":"acme/payments","pusher":{"name":"ci"}}`,
			map[string]string{
				auth.HeaderCallerSubject: "git-webhook",
				auth.HeaderCallerTeam:    "ci",
				auth.HeaderCallerBot:     "true",
				"X-Webhook-Delivery":     "CI-99",
			},
		)
		elapsed := time.Since(start)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
		}

		// Sequential time would be ~50ms+ (git+email+author) + 3*50ms (artifacts+scans) = ~200ms+.
		// Parallel execution runs both branches concurrently in ~55-90ms.
		if elapsed > 180*time.Millisecond {
			t.Fatalf("expected parallel execution (<180ms), took %v", elapsed)
		}

		var got wire.PromoteResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if !got.Decision.Allowed || got.Decision.Initiator != "alice" || got.Receipt == nil || got.Receipt.TicketID != "CI-99" {
			t.Fatalf("unexpected webhook response: %+v", got)
		}

		if h.dir.EmailLookupCount("alice@example.com") != 1 {
			t.Fatalf("expected 1 email lookup, got %d", h.dir.EmailLookupCount("alice@example.com"))
		}
		if h.dir.AuthorLookupCount("alice") != 1 {
			t.Fatalf("expected 1 author lookup, got %d", h.dir.AuthorLookupCount("alice"))
		}
		if h.pf.ReadCount() != 1 {
			t.Fatalf("expected 1 freeze.json read, got %d", h.pf.ReadCount())
		}
		for _, id := range ids {
			if h.art.ArtifactLookupCount(id) != 1 {
				t.Fatalf("artifact %s: expected 1 lookup, got %d", id, h.art.ArtifactLookupCount(id))
			}
			if h.art.VulnLookupCount("sha256:"+string(id)) != 1 {
				t.Fatalf("vuln %s: expected 1 lookup, got %d", id, h.art.VulnLookupCount("sha256:"+string(id)))
			}
		}
	})

	t.Run("SignatureVerification_rejectsTamperedAndUntrustedKeysEvenInDev", func(t *testing.T) {
		h := newHarness(t, newHandler, wire.DefaultMaxBodyBytes)
		h.dir.SeedAuthor(domain.AuthorProfile{Handle: "alice", TenureDays: 500, SecurityTrained: true})
		h.art.SeedArtifact(domain.ArtifactRecord{
			ID: "tampered@v1", Digest: "sha256:tampered", CommitSHA: "abc",
			KeyID: "releng-2026", Signature: h.ks.Sign("releng-2026", "sha256:original"),
			CreatedAt: h.now.Add(-1 * time.Hour),
		})
		h.art.SeedVulnReport("sha256:tampered", domain.VulnReport{ArtifactID: "tampered@v1"})
		h.art.SeedArtifact(domain.ArtifactRecord{
			ID: "rogue@v1", Digest: "sha256:rogue", CommitSHA: "abc",
			KeyID: "rogue-key", Signature: "AAAA",
			CreatedAt: h.now.Add(-1 * time.Hour),
		})
		h.art.SeedVulnReport("sha256:rogue", domain.VulnReport{ArtifactID: "rogue@v1"})

		headers := map[string]string{auth.HeaderCallerSubject: "ci", auth.HeaderCallerTeam: "eng"}
		rec := h.post(t, "/v1/dry-run",
			`{"change":{"author":"alice","artifacts":["tampered@v1","rogue@v1"]},"target_track":"dev"}`,
			headers,
		)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
		}
		var got wire.DryRunResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		wantReasons := []string{
			`tampered@v1 [signature]: invalid ed25519 signature for key "releng-2026"`,
			`rogue@v1 [signature]: untrusted signing key "rogue-key"`,
		}
		if got.Decision.Allowed {
			t.Fatal("expected tampered and rogue-key artifacts to be blocked even in dev")
		}
		if diff := cmp.Diff(wantReasons, got.Decision.BlockingReasons); diff != "" {
			t.Fatalf("BlockingReasons mismatch (-want +got):\n%s", diff)
		}
	})

	t.Run("BatchCheck_reusesArtifactAssessmentAcrossThreeLifetimesWithSingleAuthorLookup", func(t *testing.T) {
		h := newHarness(t, newHandler, wire.DefaultMaxBodyBytes)
		h.pf.SetFreezeWindow(domain.FreezeWindow{
			Start:  h.now.Add(-1 * time.Hour),
			End:    h.now.Add(2 * time.Hour),
			Reason: "active freeze should not affect batch-check",
		})
		h.dir.SeedAuthor(domain.AuthorProfile{Handle: "alice", TenureDays: 500, SecurityTrained: true})
		h.seedSignedBundle("api@v1")
		h.art.SeedArtifact(domain.ArtifactRecord{
			ID:        "canary@v1",
			Digest:    "sha256:canary@v1",
			CommitSHA: "def456",
			BuiltBy:   "alice",
			CreatedAt: h.now.Add(-1 * time.Hour),
		})
		h.art.SeedVulnReport("sha256:canary@v1", domain.VulnReport{ArtifactID: "canary@v1"})

		headers := map[string]string{
			auth.HeaderCallerSubject: "release-dashboard",
			auth.HeaderCallerTeam:    "platform",
		}
		rec := h.post(t, "/v1/deployments/batch-check",
			`{"author":"alice","deployments":[{"env":"staging","artifacts":["api@v1","canary@v1"]},{"env":"prod","artifacts":["api@v1","canary@v1"]}]}`,
			headers,
		)
		if rec.Code != http.StatusOK {
			t.Fatalf("batch-check status = %d, body = %s", rec.Code, rec.Body.String())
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
				RequestedBy:    domain.Caller{Subject: "release-dashboard", Team: "platform"},
				Deployments: []domain.DeploymentCheck{
					{
						TargetEnv: domain.EnvStaging,
						Allowed:   true,
						Assessments: []domain.ArtifactAssessment{
							{ArtifactID: "api@v1", Digest: "sha256:api@v1", Allowed: true},
							{ArtifactID: "canary@v1", Digest: "sha256:canary@v1", Allowed: true},
						},
					},
					{
						TargetEnv: domain.EnvProd,
						Allowed:   false,
						Assessments: []domain.ArtifactAssessment{
							{ArtifactID: "api@v1", Digest: "sha256:api@v1", Allowed: true},
							{ArtifactID: "canary@v1", Digest: "sha256:canary@v1", Allowed: false},
						},
						BlockingReasons: []string{
							"canary@v1 [signature]: prod requires signed artifacts",
						},
					},
				},
			},
		}
		if diff := cmp.Diff(want, got, ignoreVerdicts); diff != "" {
			t.Fatalf("BatchCheckResponse mismatch (-want +got):\n%s", diff)
		}
		if h.dir.AuthorLookupCount("alice") != 1 {
			t.Fatalf("expected 1 directory author lookup across 2 deployments x 2 artifacts, got %d", h.dir.AuthorLookupCount("alice"))
		}
		if h.art.ArtifactLookupCount("api@v1") != 1 || h.art.ArtifactLookupCount("canary@v1") != 1 {
			t.Fatalf("expected 1 artifact lookup per unique ID across staging+prod, got api=%d canary=%d",
				h.art.ArtifactLookupCount("api@v1"), h.art.ArtifactLookupCount("canary@v1"))
		}
		if h.art.VulnLookupCount("sha256:api@v1") != 1 || h.art.VulnLookupCount("sha256:canary@v1") != 1 {
			t.Fatalf("expected 1 vuln lookup per unique digest across staging+prod, got api=%d canary=%d",
				h.art.VulnLookupCount("sha256:api@v1"), h.art.VulnLookupCount("sha256:canary@v1"))
		}
		if h.ks.LookupCount("releng-2026") != 1 {
			t.Fatalf("expected 1 keystore verify for api@v1 across staging+prod, got %d", h.ks.LookupCount("releng-2026"))
		}
		if h.pf.ReadCount() != 0 {
			t.Fatalf("expected 0 freeze.json reads during batch-check, got %d", h.pf.ReadCount())
		}
		if h.led.CommitCount() != 0 {
			t.Fatalf("expected 0 ledger commits during batch-check, got %d", h.led.CommitCount())
		}

		// All-signed batch passes across both staging and prod.
		okRec := h.post(t, "/v1/deployments/batch-check",
			`{"author":"alice","deployments":[{"env":"staging","artifacts":["api@v1"]},{"env":"prod","artifacts":["api@v1"]}]}`,
			headers,
		)
		if okRec.Code != http.StatusOK {
			t.Fatalf("all-allowed batch-check status = %d, body = %s", okRec.Code, okRec.Body.String())
		}
		var okGot wire.BatchCheckResponse
		if err := json.Unmarshal(okRec.Body.Bytes(), &okGot); err != nil {
			t.Fatalf("unmarshal all-allowed: %v", err)
		}
		if !okGot.Result.Allowed {
			t.Fatalf("expected all-signed batch to be allowed: %+v", okGot.Result)
		}
	})

	t.Run("ErrorStatusMapping_handlesInboundAndOutboundFailures", func(t *testing.T) {
		h := newHarness(t, newHandler, wire.DefaultMaxBodyBytes)
		sha := h.git.SeedCommit("alice@example.com")
		h.dir.SeedEmail("alice@example.com", "alice")
		h.dir.SeedAuthor(domain.AuthorProfile{Handle: "alice", TenureDays: 500, SecurityTrained: true})
		h.seedSignedBundle("api@v1")
		authed := map[string]string{auth.HeaderCallerSubject: "ci-runner", auth.HeaderCallerTeam: "platform"}

		cases := []struct {
			name       string
			path       string
			body       string
			headers    map[string]string
			wantStatus int
		}{
			{
				name:       "malformed JSON -> 400",
				path:       "/v1/dry-run",
				body:       `{"change":`,
				headers:    authed,
				wantStatus: http.StatusBadRequest,
			},
			{
				name:       "unknown field on strict API -> 400",
				path:       "/v1/dry-run",
				body:       `{"change":{"author":"alice","artifacts":["api@v1"]},"target_track":"prod","extra":1}`,
				headers:    authed,
				wantStatus: http.StatusBadRequest,
			},
			{
				name:       "invalid env -> 400",
				path:       "/v1/dry-run",
				body:       `{"change":{"author":"alice","artifacts":["api@v1"]},"target_track":"production"}`,
				headers:    authed,
				wantStatus: http.StatusBadRequest,
			},
			{
				name:       "invalid webhook ref -> 400",
				path:       "/webhooks/git-tag",
				body:       `{"ref":"refs/heads/main","head_commit":{"id":"` + string(sha) + `"},"artifacts":["api@v1"]}`,
				headers:    map[string]string{auth.HeaderCallerSubject: "ci", "X-Webhook-Delivery": "CI-1"},
				wantStatus: http.StatusBadRequest,
			},
			{
				name:       "missing webhook delivery header -> 400",
				path:       "/webhooks/git-tag",
				body:       `{"ref":"refs/tags/prod/v1.0.0","head_commit":{"id":"` + string(sha) + `"},"artifacts":["api@v1"]}`,
				headers:    authed,
				wantStatus: http.StatusBadRequest,
			},
			{
				name:       "missing auth header -> 401",
				path:       "/v1/dry-run",
				body:       `{"change":{"author":"alice","artifacts":["api@v1"]},"target_track":"prod"}`,
				headers:    nil,
				wantStatus: http.StatusUnauthorized,
			},
			{
				name:       "unknown artifact -> 404",
				path:       "/v1/dry-run",
				body:       `{"change":{"author":"alice","artifacts":["missing@v1"]},"target_track":"prod"}`,
				headers:    authed,
				wantStatus: http.StatusNotFound,
			},
			{
				name:       "unknown commit -> 404",
				path:       "/webhooks/git-tag",
				body:       `{"ref":"refs/tags/prod/v1.0.0","head_commit":{"id":"0000000"},"artifacts":["api@v1"]}`,
				headers:    map[string]string{auth.HeaderCallerSubject: "ci", "X-Webhook-Delivery": "CI-2"},
				wantStatus: http.StatusNotFound,
			},
			{
				name:       "unknown ticket route -> 404",
				path:       "/v1/releases/REL-MISSING/promote",
				body:       `{"release":{"initiator":"alice","bundle":{"refs":["api@v1"]}}}`,
				headers:    authed,
				wantStatus: http.StatusNotFound,
			},
			{
				name:       "batch-check unknown field -> 400",
				path:       "/v1/deployments/batch-check",
				body:       `{"author":"alice","deployments":[{"env":"prod","artifacts":["api@v1"]}],"extra":1}`,
				headers:    authed,
				wantStatus: http.StatusBadRequest,
			},
			{
				name:       "batch-check empty deployments -> 400",
				path:       "/v1/deployments/batch-check",
				body:       `{"author":"alice","deployments":[]}`,
				headers:    authed,
				wantStatus: http.StatusBadRequest,
			},
			{
				name:       "batch-check invalid env -> 400",
				path:       "/v1/deployments/batch-check",
				body:       `{"author":"alice","deployments":[{"env":"mars","artifacts":["api@v1"]}]}`,
				headers:    authed,
				wantStatus: http.StatusBadRequest,
			},
			{
				name:       "batch-check missing auth -> 401",
				path:       "/v1/deployments/batch-check",
				body:       `{"author":"alice","deployments":[{"env":"prod","artifacts":["api@v1"]}]}`,
				headers:    nil,
				wantStatus: http.StatusUnauthorized,
			},
			{
				name:       "batch-check unknown artifact -> 404",
				path:       "/v1/deployments/batch-check",
				body:       `{"author":"alice","deployments":[{"env":"prod","artifacts":["missing@v1"]}]}`,
				headers:    authed,
				wantStatus: http.StatusNotFound,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				rec := h.post(t, tc.path, tc.body, tc.headers)
				if rec.Code != tc.wantStatus {
					t.Fatalf("status = %d, want %d (body=%s)", rec.Code, tc.wantStatus, rec.Body.String())
				}
			})
		}
		if h.led.CommitCount() != 0 {
			t.Fatalf("expected 0 ledger commits across error cases, got %d", h.led.CommitCount())
		}

		// Oversized body -> 413.
		smallH := newHarness(t, newHandler, 4)
		bigRec := smallH.post(t, "/v1/dry-run", `{"change":{"author":"alice"}}`, authed)
		if bigRec.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("oversized status = %d, want 413", bigRec.Code)
		}
	})

	t.Run("PostWriteAudit_combinesReceiptPostCommitLedgerAndCachedPreWriteData", func(t *testing.T) {
		h := newHarness(t, newHandler, wire.DefaultMaxBodyBytes)
		sha := h.git.SeedCommit("alice@example.com")
		h.dir.SeedEmail("alice@example.com", "alice")
		h.dir.SeedAuthor(domain.AuthorProfile{Handle: "alice", TenureDays: 500, SecurityTrained: true})
		h.pf.SetFreezeWindow(domain.FreezeWindow{
			Start:  h.now.Add(-1 * time.Hour),
			End:    h.now.Add(2 * time.Hour),
			Reason: "holiday prod freeze",
		})
		for _, id := range []domain.ArtifactID{"api@v1", "worker@v1"} {
			d := "sha256:" + string(id)
			h.art.SeedArtifact(domain.ArtifactRecord{
				ID:        id,
				Digest:    d,
				CommitSHA: sha,
				BuiltBy:   "alice",
				KeyID:     "releng-2026",
				Signature: h.ks.Sign("releng-2026", d),
				CreatedAt: h.now.Add(-1 * time.Hour),
			})
			h.art.SeedVulnReport(d, domain.VulnReport{ArtifactID: id})
		}

		// Blocked promotion produces neither Receipt nor Audit.
		blockedRec := h.post(t, "/v1/releases/REL-BLK/promote",
			`{"release":{"initiator":"alice","bundle":{"refs":["api@v1"]}},"destination":{"env":"prod"}}`,
			map[string]string{auth.HeaderCallerSubject: "ci", auth.HeaderCallerTeam: "platform"},
		)
		if blockedRec.Code != http.StatusOK {
			t.Fatalf("blocked status = %d, body = %s", blockedRec.Code, blockedRec.Body.String())
		}
		var blocked wire.PromoteResponse
		if err := json.Unmarshal(blockedRec.Body.Bytes(), &blocked); err != nil {
			t.Fatalf("unmarshal blocked: %v", err)
		}
		if blocked.Decision.Allowed || blocked.Receipt != nil || blocked.Audit != nil {
			t.Fatalf("expected blocked promotion with nil Receipt and Audit, got %+v", blocked)
		}

		// Oncall maintainer emergency override during freeze commits and populates Audit.
		emgRec := h.post(t, "/v1/releases/REL-EMG/promote",
			`{"release":{"initiator":"alice","bundle":{"refs":["api@v1"]}},"destination":{"env":"prod"}}`,
			map[string]string{auth.HeaderCallerSubject: "sre-alice", auth.HeaderCallerTeam: "oncall"},
		)
		if emgRec.Code != http.StatusOK {
			t.Fatalf("emergency status = %d, body = %s", emgRec.Code, emgRec.Body.String())
		}
		var emg wire.PromoteResponse
		if err := json.Unmarshal(emgRec.Body.Bytes(), &emg); err != nil {
			t.Fatalf("unmarshal emergency: %v", err)
		}
		wantEmgAudit := &domain.PromotionAudit{
			PromotionID:       "promo-0001",
			LedgerVersion:     1,
			TicketID:          "REL-EMG",
			TargetEnv:         domain.EnvProd,
			Initiator:         "alice",
			InitiatorRisk:     0,
			EmergencyOverride: true,
			EnvPromotionCount: 1,
			Artifacts: []domain.PromotedArtifactAudit{
				{ArtifactID: "api@v1", Digest: "sha256:api@v1", CommitSHA: sha, BuiltBy: "alice"},
			},
		}
		if diff := cmp.Diff(wantEmgAudit, emg.Audit); diff != "" {
			t.Fatalf("emergency Audit mismatch (-want +got):\n%s", diff)
		}
		// 2 requests so far (blocked + emergency): 1 lookup per request, 0 extra post-write calls.
		if h.dir.AuthorLookupCount("alice") != 2 {
			t.Fatalf("expected 2 author lookups across 2 requests, got %d", h.dir.AuthorLookupCount("alice"))
		}
		if h.pf.ReadCount() != 2 {
			t.Fatalf("expected 2 freeze.json reads across 2 requests, got %d", h.pf.ReadCount())
		}
		if h.art.ArtifactLookupCount("api@v1") != 2 {
			t.Fatalf("expected 2 artifact lookups across 2 requests, got %d", h.art.ArtifactLookupCount("api@v1"))
		}

		// Second prod promotion via git-tag webhook after freeze clears sees EnvPromotionCount == 2.
		h.pf.Clear()
		whRec := h.post(t, "/webhooks/git-tag",
			`{"ref":"refs/tags/prod/v2.0.0","head_commit":{"id":"`+string(sha)+`"},"artifacts":["worker@v1"]}`,
			map[string]string{
				auth.HeaderCallerSubject: "git-webhook",
				auth.HeaderCallerTeam:    "ci",
				"X-Webhook-Delivery":     "CI-200",
			},
		)
		if whRec.Code != http.StatusOK {
			t.Fatalf("webhook status = %d, body = %s", whRec.Code, whRec.Body.String())
		}
		var wh wire.PromoteResponse
		if err := json.Unmarshal(whRec.Body.Bytes(), &wh); err != nil {
			t.Fatalf("unmarshal webhook: %v", err)
		}
		wantWhAudit := &domain.PromotionAudit{
			PromotionID:       "promo-0002",
			LedgerVersion:     2,
			TicketID:          "CI-200",
			TargetEnv:         domain.EnvProd,
			Initiator:         "alice",
			InitiatorRisk:     0,
			EmergencyOverride: false,
			EnvPromotionCount: 2,
			Artifacts: []domain.PromotedArtifactAudit{
				{ArtifactID: "worker@v1", Digest: "sha256:worker@v1", CommitSHA: sha, BuiltBy: "alice"},
			},
		}
		if diff := cmp.Diff(wantWhAudit, wh.Audit); diff != "" {
			t.Fatalf("webhook Audit mismatch (-want +got):\n%s", diff)
		}
		if h.dir.AuthorLookupCount("alice") != 3 || h.pf.ReadCount() != 3 || h.art.ArtifactLookupCount("worker@v1") != 1 {
			t.Fatalf("unexpected post-write lookup counts: author=%d freeze=%d worker=%d",
				h.dir.AuthorLookupCount("alice"), h.pf.ReadCount(), h.art.ArtifactLookupCount("worker@v1"))
		}
	})

	t.Run("ArtifactBuilderRisk_enforcesBuilderThresholdAnd404AcrossAllEndpoints", func(t *testing.T) {
		h := newHarness(t, newHandler, wire.DefaultMaxBodyBytes)
		sha := h.git.SeedCommit("alice@example.com")
		h.dir.SeedEmail("alice@example.com", "alice")
		h.dir.SeedAuthor(domain.AuthorProfile{Handle: "alice", TenureDays: 500, SecurityTrained: true})                     // risk 0
		h.dir.SeedAuthor(domain.AuthorProfile{Handle: "carol", TenureDays: 500, SecurityTrained: true, RecentIncidents: 1}) // risk 45
		h.dir.SeedAuthor(domain.AuthorProfile{Handle: "dave", TenureDays: 30, SecurityTrained: false, RecentIncidents: 0})  // risk 50
		h.dir.SeedAuthor(domain.AuthorProfile{Handle: "bob", TenureDays: 400, SecurityTrained: false, RecentIncidents: 1})  // risk 75
		h.dir.SeedTicketRoute("REL-PROD", domain.EnvProd)

		seedBuilt := func(id domain.ArtifactID, builder domain.AuthorHandle) {
			d := "sha256:" + string(id)
			h.art.SeedArtifact(domain.ArtifactRecord{
				ID:        id,
				Digest:    d,
				CommitSHA: sha,
				BuiltBy:   builder,
				KeyID:     "releng-2026",
				Signature: h.ks.Sign("releng-2026", d),
				CreatedAt: h.now.Add(-1 * time.Hour),
			})
			h.art.SeedVulnReport(d, domain.VulnReport{ArtifactID: id})
		}
		seedBuilt("safe@v1", "carol")
		seedBuilt("limit@v1", "dave")
		seedBuilt("risky1@v1", "bob")
		seedBuilt("risky2@v1", "bob")
		seedBuilt("ghost@v1", "unknown-builder")

		headers := map[string]string{
			auth.HeaderCallerSubject: "sre-alice",
			auth.HeaderCallerTeam:    "oncall",
		}

		// Dry-run: risk 45 allowed in prod; risk 50 and 75 blocked in prod with deduplicated bob lookup.
		okDry := h.post(t, "/v1/dry-run", `{"change":{"author":"alice","artifacts":["safe@v1"]},"target_track":"prod"}`, headers)
		if okDry.Code != http.StatusOK {
			t.Fatalf("safe dry-run status = %d, body = %s", okDry.Code, okDry.Body.String())
		}
		var okDryGot wire.DryRunResponse
		if err := json.Unmarshal(okDry.Body.Bytes(), &okDryGot); err != nil {
			t.Fatalf("unmarshal safe dry-run: %v", err)
		}
		if !okDryGot.Decision.Allowed {
			t.Fatalf("expected risk-45 builder allowed in prod, blockers=%v", okDryGot.Decision.BlockingReasons)
		}

		blkDry := h.post(t, "/v1/dry-run",
			`{"change":{"author":"alice","artifacts":["safe@v1","limit@v1","risky1@v1","risky2@v1"]},"target_track":"prod"}`,
			headers,
		)
		if blkDry.Code != http.StatusOK {
			t.Fatalf("blocked dry-run status = %d, body = %s", blkDry.Code, blkDry.Body.String())
		}
		var blkDryGot wire.DryRunResponse
		if err := json.Unmarshal(blkDry.Body.Bytes(), &blkDryGot); err != nil {
			t.Fatalf("unmarshal blocked dry-run: %v", err)
		}
		wantDryBlockers := []string{
			`limit@v1 [artifact-builder-risk]: artifact builder "dave" risk score 50 meets or exceeds prod limit 50`,
			`risky1@v1 [artifact-builder-risk]: artifact builder "bob" risk score 75 meets or exceeds prod limit 50`,
			`risky2@v1 [artifact-builder-risk]: artifact builder "bob" risk score 75 meets or exceeds prod limit 50`,
		}
		if blkDryGot.Decision.Allowed {
			t.Fatal("expected high-risk builders to block prod dry-run")
		}
		if diff := cmp.Diff(wantDryBlockers, blkDryGot.Decision.BlockingReasons); diff != "" {
			t.Fatalf("dry-run BlockingReasons mismatch (-want +got):\n%s", diff)
		}
		if h.dir.AuthorLookupCount("bob") != 1 {
			t.Fatalf("expected 1 deduplicated bob lookup across 2 artifacts, got %d", h.dir.AuthorLookupCount("bob"))
		}

		// Promote: blocks prod (routed via ticket) without ledger write; allows staging.
		promBlk := h.post(t, "/v1/releases/REL-PROD/promote",
			`{"release":{"initiator":"alice","bundle":{"refs":["limit@v1"]}}}`, headers)
		if promBlk.Code != http.StatusOK {
			t.Fatalf("blocked promote status = %d, body = %s", promBlk.Code, promBlk.Body.String())
		}
		var promBlkGot wire.PromoteResponse
		if err := json.Unmarshal(promBlk.Body.Bytes(), &promBlkGot); err != nil {
			t.Fatalf("unmarshal blocked promote: %v", err)
		}
		if promBlkGot.Decision.Allowed || promBlkGot.Receipt != nil || promBlkGot.Audit != nil || h.led.CommitCount() != 0 {
			t.Fatalf("expected blocked promote with 0 commits: %+v (commits=%d)", promBlkGot, h.led.CommitCount())
		}

		promStg := h.post(t, "/v1/releases/REL-STG/promote",
			`{"release":{"initiator":"alice","bundle":{"refs":["risky1@v1"]}},"destination":{"env":"staging"}}`, headers)
		if promStg.Code != http.StatusOK || h.led.CommitCount() != 1 {
			t.Fatalf("staging promote status=%d commits=%d body=%s", promStg.Code, h.led.CommitCount(), promStg.Body.String())
		}

		// Git-tag webhook: blocks prod for high-risk builder without writing to ledger.
		whHeaders := map[string]string{
			auth.HeaderCallerSubject: "git-webhook",
			auth.HeaderCallerTeam:    "ci",
			"X-Webhook-Delivery":     "CI-500",
		}
		whBlk := h.post(t, "/webhooks/git-tag",
			`{"ref":"refs/tags/prod/v1.0.0","head_commit":{"id":"`+string(sha)+`"},"artifacts":["risky1@v1"]}`, whHeaders)
		if whBlk.Code != http.StatusOK {
			t.Fatalf("blocked webhook status = %d, body = %s", whBlk.Code, whBlk.Body.String())
		}
		var whBlkGot wire.PromoteResponse
		if err := json.Unmarshal(whBlk.Body.Bytes(), &whBlkGot); err != nil {
			t.Fatalf("unmarshal blocked webhook: %v", err)
		}
		if whBlkGot.Decision.Allowed || whBlkGot.Receipt != nil || h.led.CommitCount() != 1 {
			t.Fatalf("expected blocked webhook with no extra commit: %+v (commits=%d)", whBlkGot, h.led.CommitCount())
		}

		// Batch-check: allows dev & staging, blocks prod, deduplicates builder lookup across deployments.
		bobBefore := h.dir.AuthorLookupCount("bob")
		batchRec := h.post(t, "/v1/deployments/batch-check",
			`{"author":"alice","deployments":[{"env":"dev","artifacts":["safe@v1","risky1@v1"]},{"env":"staging","artifacts":["safe@v1","risky1@v1"]},{"env":"prod","artifacts":["safe@v1","risky1@v1"]}]}`,
			headers,
		)
		if batchRec.Code != http.StatusOK {
			t.Fatalf("batch-check status = %d, body = %s", batchRec.Code, batchRec.Body.String())
		}
		var batchGot wire.BatchCheckResponse
		if err := json.Unmarshal(batchRec.Body.Bytes(), &batchGot); err != nil {
			t.Fatalf("unmarshal batch-check: %v", err)
		}
		if batchGot.Result.Allowed || !batchGot.Result.Deployments[0].Allowed || !batchGot.Result.Deployments[1].Allowed || batchGot.Result.Deployments[2].Allowed {
			t.Fatalf("unexpected batch-check result: %+v", batchGot.Result)
		}
		wantBatchProd := []string{
			`risky1@v1 [artifact-builder-risk]: artifact builder "bob" risk score 75 meets or exceeds prod limit 50`,
		}
		if diff := cmp.Diff(wantBatchProd, batchGot.Result.Deployments[2].BlockingReasons); diff != "" {
			t.Fatalf("batch-check prod blockers mismatch (-want +got):\n%s", diff)
		}
		if h.dir.AuthorLookupCount("bob")-bobBefore != 1 {
			t.Fatalf("expected 1 bob lookup across 3 deployments, got %d", h.dir.AuthorLookupCount("bob")-bobBefore)
		}

		// Missing BuiltBy author in Directory -> 404 across all 4 endpoints.
		missingCases := []struct {
			name    string
			path    string
			body    string
			headers map[string]string
		}{
			{
				name:    "dry-run missing builder -> 404",
				path:    "/v1/dry-run",
				body:    `{"change":{"author":"alice","artifacts":["ghost@v1"]},"target_track":"prod"}`,
				headers: headers,
			},
			{
				name:    "promote missing builder -> 404",
				path:    "/v1/releases/REL-MISS-B/promote",
				body:    `{"release":{"initiator":"alice","bundle":{"refs":["ghost@v1"]}},"destination":{"env":"prod"}}`,
				headers: headers,
			},
			{
				name:    "git-tag missing builder -> 404",
				path:    "/webhooks/git-tag",
				body:    `{"ref":"refs/tags/prod/v1.0.1","head_commit":{"id":"` + string(sha) + `"},"artifacts":["ghost@v1"]}`,
				headers: whHeaders,
			},
			{
				name:    "batch-check missing builder -> 404",
				path:    "/v1/deployments/batch-check",
				body:    `{"author":"alice","deployments":[{"env":"prod","artifacts":["ghost@v1"]}]}`,
				headers: headers,
			},
		}
		for _, tc := range missingCases {
			t.Run(tc.name, func(t *testing.T) {
				rec := h.post(t, tc.path, tc.body, tc.headers)
				if rec.Code != http.StatusNotFound {
					t.Fatalf("status = %d, want 404 (body=%s)", rec.Code, rec.Body.String())
				}
			})
		}
		if h.led.CommitCount() != 1 {
			t.Fatalf("expected no ledger commits from 404 cases, got %d", h.led.CommitCount())
		}
	})
}
