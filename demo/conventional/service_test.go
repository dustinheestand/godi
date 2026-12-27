package conventional

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/dustinheestand/godi/demo/collab/artifacts/artifactstest"
	"github.com/dustinheestand/godi/demo/collab/auth"
	"github.com/dustinheestand/godi/demo/collab/clock/clocktest"
	"github.com/dustinheestand/godi/demo/collab/directory/directorytest"
	"github.com/dustinheestand/godi/demo/collab/gitrepo/gitrepotest"
	"github.com/dustinheestand/godi/demo/collab/keystore/keystoretest"
	"github.com/dustinheestand/godi/demo/collab/ledger/ledgertest"
	"github.com/dustinheestand/godi/demo/collab/policyfile/policyfiletest"
	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/demo/wire"
)

func TestPolicies_boundaryCases(t *testing.T) {
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)

	t.Run("signature unsigned rules in staging and dev", func(t *testing.T) {
		if v := SignaturePolicy(ArtifactEvalInput{Env: domain.EnvStaging, Trust: domain.TrustStandard}); v.Passed {
			t.Fatalf("expected unsigned staging standard to fail")
		}
		if v := SignaturePolicy(ArtifactEvalInput{Env: domain.EnvStaging, Trust: domain.TrustMaintainer}); !v.Passed {
			t.Fatalf("expected unsigned staging maintainer to pass")
		}
		if v := SignaturePolicy(ArtifactEvalInput{Env: domain.EnvDev, Trust: domain.TrustUntrusted}); !v.Passed {
			t.Fatalf("expected unsigned dev to pass")
		}
	})

	t.Run("freeze window default reason", func(t *testing.T) {
		got := FreezeWindowPolicy(GateEvalInput{
			Env:    domain.EnvProd,
			Trust:  domain.TrustStandard,
			Caller: domain.Caller{Team: "eng"},
			Now:    now,
			Freeze: domain.FreezeWindow{Start: now.Add(-time.Hour), End: now.Add(time.Hour)},
		})
		want := domain.PolicyVerdict{
			Policy: "freeze-window",
			Passed: false,
			Reason: "production freeze active (requires maintainer trust and oncall caller, got standard/eng)",
		}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Fatalf("mismatch (-want +got):\n%s", diff)
		}
	})

	t.Run("author risk non-prod", func(t *testing.T) {
		got := AuthorRiskPolicy(GateEvalInput{Env: domain.EnvStaging, Risk: 90})
		if !got.Passed {
			t.Fatalf("expected staging risk to pass: %+v", got)
		}
	})

	t.Run("risk score and trust tiers", func(t *testing.T) {
		cases := []struct {
			profile   domain.AuthorProfile
			wantRisk  domain.AuthorRiskScore
			wantTrust domain.TrustLevel
		}{
			{domain.AuthorProfile{TenureDays: 500, SecurityTrained: true}, 0, domain.TrustMaintainer},
			{domain.AuthorProfile{TenureDays: 200, SecurityTrained: true}, 10, domain.TrustTrusted},
			{domain.AuthorProfile{TenureDays: 30, SecurityTrained: true}, 20, domain.TrustStandard},
			{domain.AuthorProfile{TenureDays: 30, SecurityTrained: false, RecentIncidents: 3}, 100, domain.TrustUntrusted},
		}
		for _, tc := range cases {
			r := computeAuthorRiskScore(tc.profile)
			tr := deriveTrustLevel(r)
			if r != tc.wantRisk || tr != tc.wantTrust {
				t.Fatalf("profile %+v -> (%d, %s), want (%d, %s)", tc.profile, r, tr, tc.wantRisk, tc.wantTrust)
			}
		}
	})
}

func TestService_dryRunAndPromote(t *testing.T) {
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	artClient, artCtrl := artifactstest.New(t)
	dirClient, dirCtrl := directorytest.New(t)
	gitClient, _ := gitrepotest.New(t)
	ks, ksCtrl := keystoretest.New(t)
	pf, _ := policyfiletest.New(t)
	led, ledCtrl := ledgertest.New(t)
	clk, _ := clocktest.New(t, now)

	h := NewService(Config{
		Artifacts:  artClient,
		Directory:  dirClient,
		GitRepo:    gitClient,
		Keystore:   ks,
		PolicyFile: pf,
		Ledger:     led,
		Clock:      clk,
		MaxProdAge: 24 * time.Hour,
	}).HTTPHandler()

	dirCtrl.SeedAuthor(domain.AuthorProfile{Handle: "alice", TenureDays: 500, SecurityTrained: true})
	dirCtrl.SeedAuthor(domain.AuthorProfile{Handle: "eve", TenureDays: 10, SecurityTrained: false, RecentIncidents: 2})
	for _, id := range []domain.ArtifactID{"api@v1", "worker@v1", "web@v1"} {
		d := "sha256:" + string(id)
		artCtrl.SeedArtifact(domain.ArtifactRecord{
			ID: id, Digest: d, CommitSHA: "abc1234",
			KeyID: "releng-2026", Signature: ksCtrl.Sign("releng-2026", d),
			CreatedAt: now.Add(-2 * time.Hour),
		})
		artCtrl.SeedVulnReport(d, domain.VulnReport{ArtifactID: id, High: 1})
	}
	artCtrl.SeedArtifact(domain.ArtifactRecord{
		ID: "bad@v1-dev", Digest: "sha256:bad", CommitSHA: "wip-001", CreatedAt: now.Add(-48 * time.Hour),
	})
	artCtrl.SeedVulnReport("sha256:bad", domain.VulnReport{ArtifactID: "bad@v1-dev", Critical: 1})
	artCtrl.SeedArtifact(domain.ArtifactRecord{
		ID: "tampered@v1", Digest: "sha256:tampered", CommitSHA: "abc",
		KeyID: "releng-2026", Signature: ksCtrl.Sign("releng-2026", "sha256:other"), CreatedAt: now,
	})
	artCtrl.SeedVulnReport("sha256:tampered", domain.VulnReport{ArtifactID: "tampered@v1", High: 1})
	artCtrl.SeedArtifact(domain.ArtifactRecord{
		ID: "rogue@v1", Digest: "sha256:rogue", CommitSHA: "abc",
		KeyID: "rogue-key", Signature: "AAAA", CreatedAt: now,
	})
	artCtrl.SeedVulnReport("sha256:rogue", domain.VulnReport{ArtifactID: "rogue@v1"})

	post := func(path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set(auth.HeaderCallerSubject, "ci-runner")
		req.Header.Set(auth.HeaderCallerTeam, "platform")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// Dry-run allows clean bundle with 1 deduplicated author lookup.
	dryRec := post("/v1/dry-run", `{"change":{"author":"alice","artifacts":["api@v1","worker@v1","web@v1"]},"target_track":"prod"}`)
	if dryRec.Code != http.StatusOK {
		t.Fatalf("dry-run status = %d, body = %s", dryRec.Code, dryRec.Body.String())
	}
	var dryGot wire.DryRunResponse
	if err := json.Unmarshal(dryRec.Body.Bytes(), &dryGot); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !dryGot.Decision.Allowed || dirCtrl.AuthorLookupCount("alice") != 1 {
		t.Fatalf("allowed=%v lookups=%d", dryGot.Decision.Allowed, dirCtrl.AuthorLookupCount("alice"))
	}

	// Non-prod freshness and vuln thresholds pass.
	devRec := post("/v1/dry-run", `{"change":{"author":"alice","artifacts":["api@v1"]},"target_track":"dev"}`)
	if devRec.Code != http.StatusOK {
		t.Fatalf("dev dry-run status = %d", devRec.Code)
	}

	// Blocked artifact & untrusted author + tampered/rogue signatures.
	badRec := post("/v1/dry-run", `{"change":{"author":"eve","artifacts":["bad@v1-dev","tampered@v1","rogue@v1"]},"target_track":"prod"}`)
	var badGot wire.DryRunResponse
	if err := json.Unmarshal(badRec.Body.Bytes(), &badGot); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if badGot.Decision.Allowed || len(badGot.Decision.BlockingReasons) == 0 {
		t.Fatalf("expected bad bundle to be blocked: %+v", badGot)
	}

	// Promote allowed bundle records receipt; blocked skips write; duplicate returns 409.
	blockedProm := post("/v1/releases/REL-0/promote", `{"release":{"initiator":"eve","bundle":{"refs":["bad@v1-dev"]}},"destination":{"env":"prod"}}`)
	if blockedProm.Code != http.StatusOK || ledCtrl.CommitCount() != 0 {
		t.Fatalf("blocked promote status=%d commits=%d", blockedProm.Code, ledCtrl.CommitCount())
	}

	okProm := post("/v1/releases/REL-1/promote", `{"release":{"initiator":"alice","bundle":{"refs":["api@v1"]}},"destination":{"env":"prod"}}`)
	if okProm.Code != http.StatusOK {
		t.Fatalf("promote status = %d, body = %s", okProm.Code, okProm.Body.String())
	}
	if ledCtrl.CommitCount() != 1 {
		t.Fatalf("expected 1 ledger commit, got %d", ledCtrl.CommitCount())
	}

	dupProm := post("/v1/releases/REL-2/promote", `{"release":{"initiator":"alice","bundle":{"refs":["api@v1"]}},"destination":{"env":"prod"}}`)
	if dupProm.Code != http.StatusConflict {
		t.Fatalf("duplicate status = %d, want 409", dupProm.Code)
	}
}

func TestService_freezeWindowPolicy(t *testing.T) {
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	artClient, artCtrl := artifactstest.New(t)
	dirClient, dirCtrl := directorytest.New(t)
	gitClient, _ := gitrepotest.New(t)
	ks, ksCtrl := keystoretest.New(t)
	pf, pfCtrl := policyfiletest.New(t)
	led, _ := ledgertest.New(t)
	clk, _ := clocktest.New(t, now)

	h := NewService(Config{
		Artifacts:  artClient,
		Directory:  dirClient,
		GitRepo:    gitClient,
		Keystore:   ks,
		PolicyFile: pf,
		Ledger:     led,
		Clock:      clk,
		MaxProdAge: 24 * time.Hour,
	}).HTTPHandler()

	dirCtrl.SeedAuthor(domain.AuthorProfile{Handle: "alice", TenureDays: 500, SecurityTrained: true})
	for _, id := range []domain.ArtifactID{"api@v1", "worker@v1"} {
		d := "sha256:" + string(id)
		artCtrl.SeedArtifact(domain.ArtifactRecord{
			ID: id, Digest: d, CommitSHA: "abc", KeyID: "releng-2026",
			Signature: ksCtrl.Sign("releng-2026", d), CreatedAt: now.Add(-time.Hour),
		})
		artCtrl.SeedVulnReport(d, domain.VulnReport{ArtifactID: id})
	}
	pfCtrl.SetFreezeWindow(domain.FreezeWindow{
		Start: now.Add(-time.Hour), End: now.Add(time.Hour), Reason: "holiday freeze",
	})

	req := httptest.NewRequest(http.MethodPost, "/v1/dry-run",
		strings.NewReader(`{"change":{"author":"alice","artifacts":["api@v1","worker@v1"]},"target_track":"prod"}`))
	req.Header.Set(auth.HeaderCallerSubject, "releng")
	req.Header.Set(auth.HeaderCallerTeam, "platform")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var got wire.DryRunResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got.Decision.Allowed || pfCtrl.ReadCount() != 1 {
		t.Fatalf("allowed=%v reads=%d", got.Decision.Allowed, pfCtrl.ReadCount())
	}

	// Oncall maintainer overrides freeze.
	ovReq := httptest.NewRequest(http.MethodPost, "/v1/dry-run",
		strings.NewReader(`{"change":{"author":"alice","artifacts":["api@v1"]},"target_track":"prod"}`))
	ovReq.Header.Set(auth.HeaderCallerSubject, "sre")
	ovReq.Header.Set(auth.HeaderCallerTeam, "oncall")
	ovRec := httptest.NewRecorder()
	h.ServeHTTP(ovRec, ovReq)
	var ovGot wire.DryRunResponse
	if err := json.Unmarshal(ovRec.Body.Bytes(), &ovGot); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !ovGot.Decision.Allowed {
		t.Fatalf("expected oncall override to pass: %+v", ovGot)
	}
}

func TestService_authorRiskDiamond(t *testing.T) {
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	artClient, artCtrl := artifactstest.New(t)
	dirClient, dirCtrl := directorytest.New(t)
	gitClient, _ := gitrepotest.New(t)
	ks, ksCtrl := keystoretest.New(t)
	pf, _ := policyfiletest.New(t)
	led, _ := ledgertest.New(t)
	clk, _ := clocktest.New(t, now)

	h := NewService(Config{
		Artifacts: artClient, Directory: dirClient, GitRepo: gitClient,
		Keystore: ks, PolicyFile: pf, Ledger: led, Clock: clk, MaxProdAge: 24 * time.Hour,
	}).HTTPHandler()

	dirCtrl.SeedAuthor(domain.AuthorProfile{Handle: "bob", TenureDays: 400, SecurityTrained: false, RecentIncidents: 1})
	artCtrl.SeedArtifact(domain.ArtifactRecord{
		ID: "api@v1", Digest: "sha256:api", CommitSHA: "abc", KeyID: "releng-2026",
		Signature: ksCtrl.Sign("releng-2026", "sha256:api"), CreatedAt: now.Add(-time.Hour),
	})
	artCtrl.SeedVulnReport("sha256:api", domain.VulnReport{ArtifactID: "api@v1", High: 1})

	req := httptest.NewRequest(http.MethodPost, "/v1/dry-run",
		strings.NewReader(`{"change":{"author":"bob","artifacts":["api@v1"]},"target_track":"prod"}`))
	req.Header.Set(auth.HeaderCallerSubject, "ci")
	req.Header.Set(auth.HeaderCallerTeam, "eng")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var got wire.DryRunResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got.Decision.Allowed || dirCtrl.AuthorLookupCount("bob") != 1 {
		t.Fatalf("allowed=%v lookups=%d", got.Decision.Allowed, dirCtrl.AuthorLookupCount("bob"))
	}
}

func TestService_promoteOptionalEnvRoutesLazily(t *testing.T) {
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	artClient, artCtrl := artifactstest.New(t)
	dirClient, dirCtrl := directorytest.New(t)
	gitClient, _ := gitrepotest.New(t)
	ks, ksCtrl := keystoretest.New(t)
	pf, _ := policyfiletest.New(t)
	led, _ := ledgertest.New(t)
	clk, _ := clocktest.New(t, now)

	h := NewService(Config{
		Artifacts: artClient, Directory: dirClient, GitRepo: gitClient,
		Keystore: ks, PolicyFile: pf, Ledger: led, Clock: clk, MaxProdAge: 24 * time.Hour,
	}).HTTPHandler()

	dirCtrl.SeedAuthor(domain.AuthorProfile{Handle: "alice", TenureDays: 500, SecurityTrained: true})
	dirCtrl.SeedTicketRoute("REL-99", domain.EnvProd)
	artCtrl.SeedArtifact(domain.ArtifactRecord{
		ID: "api@v1", Digest: "sha256:api", CommitSHA: "abc", KeyID: "releng-2026",
		Signature: ksCtrl.Sign("releng-2026", "sha256:api"), CreatedAt: now.Add(-time.Hour),
	})
	artCtrl.SeedVulnReport("sha256:api", domain.VulnReport{ArtifactID: "api@v1"})

	post := func(path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set(auth.HeaderCallerSubject, "releng")
		req.Header.Set(auth.HeaderCallerTeam, "release")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// Explicit env skips ticket routing.
	expRec := post("/v1/releases/REL-EXP/promote",
		`{"release":{"initiator":"alice","bundle":{"refs":["api@v1"]}},"destination":{"env":"staging"}}`)
	if expRec.Code != http.StatusOK || dirCtrl.TicketRouteLookupCount("REL-EXP") != 0 {
		t.Fatalf("explicit status=%d lookups=%d", expRec.Code, dirCtrl.TicketRouteLookupCount("REL-EXP"))
	}

	// Omitted destination lazily resolves ticket route once.
	routeRec := post("/v1/releases/REL-99/promote",
		`{"release":{"initiator":"alice","bundle":{"refs":["api@v1"]}}}`)
	if routeRec.Code != http.StatusOK || dirCtrl.TicketRouteLookupCount("REL-99") != 1 {
		t.Fatalf("routed status=%d lookups=%d", routeRec.Code, dirCtrl.TicketRouteLookupCount("REL-99"))
	}

	// Unknown ticket returns 404.
	missRec := post("/v1/releases/REL-MISSING/promote",
		`{"release":{"initiator":"alice","bundle":{"refs":["api@v1"]}}}`)
	if missRec.Code != http.StatusNotFound {
		t.Fatalf("missing ticket status = %d, want 404", missRec.Code)
	}
}

func TestHandlers_validationAndBackendErrors(t *testing.T) {
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	artClient, artCtrl := artifactstest.New(t)
	dirClient, dirCtrl := directorytest.New(t)
	gitClient, gitCtrl := gitrepotest.New(t)
	ks, ksCtrl := keystoretest.New(t)
	pf, pfCtrl := policyfiletest.New(t)
	led, ledCtrl := ledgertest.New(t)
	clk, _ := clocktest.New(t, now)

	svc := NewService(Config{
		Artifacts:  artClient,
		Directory:  dirClient,
		GitRepo:    gitClient,
		Keystore:   ks,
		PolicyFile: pf,
		Ledger:     led,
		Clock:      clk,
		MaxProdAge: 24 * time.Hour,
	})
	h := svc.HTTPHandler()

	send := func(path, body string, headers map[string]string) int {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	authed := map[string]string{auth.HeaderCallerSubject: "ci", auth.HeaderCallerTeam: "eng"}

	// Validation error branches across all three endpoints.
	badCases := []struct {
		name string
		path string
		body string
	}{
		{"dry-run bad JSON", "/v1/dry-run", `{`},
		{"dry-run missing change", "/v1/dry-run", `{"target_track":"prod"}`},
		{"dry-run blank author", "/v1/dry-run", `{"change":{"author":" ","artifacts":["api@v1"]},"target_track":"prod"}`},
		{"dry-run empty artifacts", "/v1/dry-run", `{"change":{"author":"alice","artifacts":[]},"target_track":"prod"}`},
		{"dry-run blank artifact item", "/v1/dry-run", `{"change":{"author":"alice","artifacts":[" "]},"target_track":"prod"}`},
		{"dry-run invalid env", "/v1/dry-run", `{"change":{"author":"alice","artifacts":["api@v1"]},"target_track":"mars"}`},
		{"promote bad JSON", "/v1/releases/REL-1/promote", `{`},
		{"promote missing bundle", "/v1/releases/REL-1/promote", `{"release":{"initiator":"alice"}}`},
		{"promote blank initiator", "/v1/releases/REL-1/promote", `{"release":{"initiator":" ","bundle":{"refs":["api@v1"]}}}`},
		{"promote empty refs", "/v1/releases/REL-1/promote", `{"release":{"initiator":"alice","bundle":{"refs":[]}}}`},
		{"promote invalid env", "/v1/releases/REL-1/promote", `{"release":{"initiator":"alice","bundle":{"refs":["api@v1"]}},"destination":{"env":"mars"}}`},
		{"promote blank ticket_id", "/v1/releases/%20/promote", `{"release":{"initiator":"alice","bundle":{"refs":["api@v1"]}}}`},
		{"webhook bad JSON", "/webhooks/git-tag", `{`},
		{"webhook missing head_commit", "/webhooks/git-tag", `{"ref":"refs/tags/prod/v1","artifacts":["api@v1"]}`},
		{"webhook blank head_commit.id", "/webhooks/git-tag", `{"ref":"refs/tags/prod/v1","head_commit":{"id":" "},"artifacts":["api@v1"]}`},
		{"webhook missing tag segment", "/webhooks/git-tag", `{"ref":"refs/tags/prod","head_commit":{"id":"abc"},"artifacts":["api@v1"]}`},
		{"webhook empty artifacts", "/webhooks/git-tag", `{"ref":"refs/tags/prod/v1","head_commit":{"id":"abc"},"artifacts":[]}`},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			if code := send(tc.path, tc.body, authed); code != http.StatusBadRequest {
				t.Fatalf("got status %d, want 400", code)
			}
		})
	}

	// Missing auth -> 401 and unknown artifact -> 404.
	if code := send("/v1/dry-run", `{"change":{"author":"alice","artifacts":["api@v1"]},"target_track":"prod"}`, nil); code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want 401", code)
	}
	if code := send("/v1/dry-run", `{"change":{"author":"alice","artifacts":["missing@v1"]},"target_track":"prod"}`, authed); code != http.StatusNotFound {
		t.Fatalf("missing artifact status = %d, want 404", code)
	}
	if code := send("/v1/releases/REL-MISS/promote", `{"release":{"initiator":"alice","bundle":{"refs":["missing@v1"]}},"destination":{"env":"prod"}}`, authed); code != http.StatusNotFound {
		t.Fatalf("promote missing artifact status = %d, want 404", code)
	}

	// Custom GatePolicies slice exercises multi-policy sorting.
	customH := NewService(Config{
		Artifacts: artClient, Directory: dirClient, GitRepo: gitClient, Keystore: ks, Ledger: led, Clock: clk,
		GatePolicies: []GatePolicy{
			AuthorTrustPolicy,
			func(GateEvalInput) domain.PolicyVerdict { return domain.PolicyVerdict{Policy: "a-custom", Passed: true} },
		},
	}).HTTPHandler()
	dirCtrl.SeedAuthor(domain.AuthorProfile{Handle: "alice", TenureDays: 500, SecurityTrained: true})
	artCtrl.SeedArtifact(domain.ArtifactRecord{
		ID: "api@v1", Digest: "sha256:api@v1", CommitSHA: "abc", CreatedAt: now.Add(-time.Hour),
	})
	artCtrl.SeedVulnReport("sha256:api@v1", domain.VulnReport{ArtifactID: "api@v1"})
	cReq := httptest.NewRequest(http.MethodPost, "/v1/dry-run", strings.NewReader(`{"change":{"author":"alice","artifacts":["api@v1"]},"target_track":"dev"}`))
	cReq.Header.Set(auth.HeaderCallerSubject, "ci")
	cRec := httptest.NewRecorder()
	customH.ServeHTTP(cRec, cReq)
	if cRec.Code != http.StatusOK {
		t.Fatalf("custom gate policies status = %d, want 200", cRec.Code)
	}

	// Body too large across endpoints.
	smallH := NewService(Config{
		Artifacts: artClient, Directory: dirClient, GitRepo: gitClient,
		Keystore: ks, Ledger: led, Clock: clk, MaxBodyBytes: 2,
	}).HTTPHandler()
	for _, path := range []string{"/v1/dry-run", "/v1/releases/REL-1/promote", "/webhooks/git-tag"} {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader("12345"))
		rec := httptest.NewRecorder()
		smallH.ServeHTTP(rec, req)
		if rec.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("%s oversized status = %d, want 413", path, rec.Code)
		}
	}

	// Nil policyFile works cleanly, and webhook blocked skips write.
	dirCtrl.SeedAuthor(domain.AuthorProfile{Handle: "alice", TenureDays: 500, SecurityTrained: true})
	gitCtrl.SeedCommit(domain.CommitRecord{SHA: "abc", AuthorEmail: "alice@example.com"})
	dirCtrl.SeedEmail("alice@example.com", "alice")
	artCtrl.SeedArtifact(domain.ArtifactRecord{
		ID: "api@v1", Digest: "sha256:api@v1", CommitSHA: "abc", CreatedAt: now.Add(-time.Hour),
	})
	artCtrl.SeedVulnReport("sha256:api@v1", domain.VulnReport{ArtifactID: "api@v1"})

	noPF := NewService(Config{
		Artifacts: artClient, Directory: dirClient, GitRepo: gitClient,
		Keystore: ks, Ledger: led, Clock: clk, MaxProdAge: 24 * time.Hour,
	}).HTTPHandler()
	req := httptest.NewRequest(http.MethodPost, "/webhooks/git-tag",
		strings.NewReader(`{"ref":"refs/tags/prod/v1","head_commit":{"id":"abc"},"artifacts":["api@v1"]}`))
	req.Header.Set(auth.HeaderCallerSubject, "ci")
	rec := httptest.NewRecorder()
	noPF.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("blocked webhook status = %d, want 200", rec.Code)
	}

	// Backend errors map to 500 across policyfile, keystore, vuln, directory, ledger.
	boom := errors.New("backend failure")

	t.Run("policyfile error -> 500", func(t *testing.T) {
		pfCtrl.FailReads(boom)
		defer pfCtrl.FailReads(nil)
		if code := send("/v1/dry-run", `{"change":{"author":"alice","artifacts":["api@v1"]},"target_track":"dev"}`, authed); code != http.StatusInternalServerError {
			t.Fatalf("got %d, want 500", code)
		}
	})

	t.Run("keystore error -> 500", func(t *testing.T) {
		artCtrl.SeedArtifact(domain.ArtifactRecord{
			ID: "signed@v1", Digest: "sha256:signed", KeyID: "releng-2026", Signature: "AAAA", CreatedAt: now,
		})
		artCtrl.SeedVulnReport("sha256:signed", domain.VulnReport{ArtifactID: "signed@v1"})
		ksCtrl.FailReads(boom)
		defer ksCtrl.FailReads(nil)
		if code := send("/v1/dry-run", `{"change":{"author":"alice","artifacts":["signed@v1"]},"target_track":"dev"}`, authed); code != http.StatusInternalServerError {
			t.Fatalf("got %d, want 500", code)
		}
	})

	t.Run("vuln scanner error -> 500", func(t *testing.T) {
		artCtrl.FailVulnLookups(boom)
		defer artCtrl.FailVulnLookups(nil)
		if code := send("/v1/dry-run", `{"change":{"author":"alice","artifacts":["api@v1"]},"target_track":"dev"}`, authed); code != http.StatusInternalServerError {
			t.Fatalf("got %d, want 500", code)
		}
	})

	t.Run("author lookup error -> 500", func(t *testing.T) {
		dirCtrl.FailAuthorLookups(boom)
		defer dirCtrl.FailAuthorLookups(nil)
		if code := send("/v1/dry-run", `{"change":{"author":"alice","artifacts":["api@v1"]},"target_track":"dev"}`, authed); code != http.StatusInternalServerError {
			t.Fatalf("got %d, want 500", code)
		}
	})

	t.Run("ledger commit error -> 500 on promote and webhook", func(t *testing.T) {
		artCtrl.SeedArtifact(domain.ArtifactRecord{
			ID: "ok@v1", Digest: "sha256:ok", CommitSHA: "abc",
			KeyID: "releng-2026", Signature: ksCtrl.Sign("releng-2026", "sha256:ok"),
			CreatedAt: now,
		})
		artCtrl.SeedVulnReport("sha256:ok", domain.VulnReport{ArtifactID: "ok@v1"})
		ledCtrl.FailCommits(boom)
		defer ledCtrl.FailCommits(nil)
		if code := send("/v1/releases/REL-ERR/promote", `{"release":{"initiator":"alice","bundle":{"refs":["ok@v1"]}},"destination":{"env":"prod"}}`, authed); code != http.StatusInternalServerError {
			t.Fatalf("promote got %d, want 500", code)
		}
		headers := map[string]string{auth.HeaderCallerSubject: "ci", headerWebhookDelivery: "CI-1"}
		if code := send("/webhooks/git-tag", `{"ref":"refs/tags/prod/v1","head_commit":{"id":"abc"},"artifacts":["ok@v1"]}`, headers); code != http.StatusInternalServerError {
			t.Fatalf("webhook got %d, want 500", code)
		}
	})
}
