package conventional

import (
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
)

func TestPolicies_boundaryCases(t *testing.T) {
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)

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
		{"dry-run missing change", "/v1/dry-run", `{"target_track":"prod"}`},
		{"dry-run blank author", "/v1/dry-run", `{"change":{"author":" ","artifacts":["api@v1"]},"target_track":"prod"}`},
		{"dry-run empty artifacts", "/v1/dry-run", `{"change":{"author":"alice","artifacts":[]},"target_track":"prod"}`},
		{"dry-run blank artifact item", "/v1/dry-run", `{"change":{"author":"alice","artifacts":[" "]},"target_track":"prod"}`},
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

	// Body too large across promote and webhook endpoints.
	smallH := NewService(Config{
		Artifacts: artClient, Directory: dirClient, GitRepo: gitClient,
		Keystore: ks, Ledger: led, Clock: clk, MaxBodyBytes: 2,
	}).HTTPHandler()
	for _, path := range []string{"/v1/releases/REL-1/promote", "/webhooks/git-tag"} {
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

	t.Run("ledger commit error -> 500 on webhook", func(t *testing.T) {
		artCtrl.SeedArtifact(domain.ArtifactRecord{
			ID: "ok@v1", Digest: "sha256:ok", CommitSHA: "abc",
			KeyID: "releng-2026", Signature: ksCtrl.Sign("releng-2026", "sha256:ok"),
			CreatedAt: now,
		})
		artCtrl.SeedVulnReport("sha256:ok", domain.VulnReport{ArtifactID: "ok@v1"})
		ledCtrl.FailCommits(boom)
		defer ledCtrl.FailCommits(nil)
		headers := map[string]string{auth.HeaderCallerSubject: "ci", headerWebhookDelivery: "CI-1"}
		if code := send("/webhooks/git-tag", `{"ref":"refs/tags/prod/v1","head_commit":{"id":"abc"},"artifacts":["ok@v1"]}`, headers); code != http.StatusInternalServerError {
			t.Fatalf("got %d, want 500", code)
		}
	})
}
