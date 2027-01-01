package conventional

import (
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/dustinheestand/godi/demo/collab/auth"
	"github.com/dustinheestand/godi/demo/collab/keystore"
	"github.com/dustinheestand/godi/demo/collab/ledger"
	"github.com/dustinheestand/godi/demo/collab/policyfile"
	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/demo/wire"
)

type errFS struct{ err error }

func (f errFS) Open(string) (fs.File, error) { return nil, f.err }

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

func TestHandlers_validationAndBackendErrors(t *testing.T) {
	env := newIntegrationEnv(t)
	authed := map[string]string{auth.HeaderCallerSubject: "ci", auth.HeaderCallerTeam: "eng"}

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
		{"webhook bad ref prefix", "/webhooks/git-tag", `{"ref":"refs/heads/main","head_commit":{"id":"abc"},"artifacts":["api@v1"]}`},
		{"webhook missing tag segment", "/webhooks/git-tag", `{"ref":"refs/tags/prod","head_commit":{"id":"abc"},"artifacts":["api@v1"]}`},
		{"webhook empty artifacts", "/webhooks/git-tag", `{"ref":"refs/tags/prod/v1","head_commit":{"id":"abc"},"artifacts":[]}`},
		{"batch-check bad JSON", "/v1/deployments/batch-check", `{`},
		{"batch-check blank author", "/v1/deployments/batch-check", `{"author":" ","deployments":[{"env":"prod","artifacts":["api@v1"]}]}`},
		{"batch-check empty deployments", "/v1/deployments/batch-check", `{"author":"alice","deployments":[]}`},
		{"batch-check invalid env", "/v1/deployments/batch-check", `{"author":"alice","deployments":[{"env":"mars","artifacts":["api@v1"]}]}`},
		{"batch-check empty artifacts", "/v1/deployments/batch-check", `{"author":"alice","deployments":[{"env":"prod","artifacts":[]}]}`},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			if rec := env.post(tc.path, tc.body, authed); rec.Code != http.StatusBadRequest {
				t.Fatalf("got status %d, want 400", rec.Code)
			}
		})
	}

	if rec := env.post("/v1/dry-run", `{"change":{"author":"alice","artifacts":["api@v1"]},"target_track":"prod"}`, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want 401", rec.Code)
	}
	if rec := env.post("/v1/deployments/batch-check", `{"author":"alice","deployments":[{"env":"prod","artifacts":["api@v1"]}]}`, nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("batch-check unauthenticated status = %d, want 401", rec.Code)
	}
	if rec := env.post("/v1/dry-run", `{"change":{"author":"alice","artifacts":["missing@v1"]},"target_track":"prod"}`, authed); rec.Code != http.StatusNotFound {
		t.Fatalf("missing artifact status = %d, want 404", rec.Code)
	}
	if rec := env.post("/v1/deployments/batch-check", `{"author":"alice","deployments":[{"env":"prod","artifacts":["missing@v1"]}]}`, authed); rec.Code != http.StatusNotFound {
		t.Fatalf("batch-check missing artifact status = %d, want 404", rec.Code)
	}
	if rec := env.post("/v1/releases/REL-MISS/promote", `{"release":{"initiator":"alice","bundle":{"refs":["missing@v1"]}},"destination":{"env":"prod"}}`, authed); rec.Code != http.StatusNotFound {
		t.Fatalf("promote missing artifact status = %d, want 404", rec.Code)
	}
	if rec := env.post("/webhooks/git-tag", `{"ref":"refs/tags/prod/v1","head_commit":{"id":"0000000"},"artifacts":["api@v1"]}`, authed); rec.Code != http.StatusNotFound {
		t.Fatalf("webhook unknown commit status = %d, want 404", rec.Code)
	}

	// Custom GatePolicies slice exercises multi-policy sorting.
	customH := NewService(Config{
		Artifacts: env.artifactsClient, Directory: env.directoryClient, GitRepo: env.gitRepoClient,
		Keystore: env.keystoreStore, PolicyFile: env.policyStore, Ledger: env.ledger, Now: env.nowFn,
		MaxBodyBytes: wire.DefaultMaxBodyBytes,
		GatePolicies: []GatePolicy{
			AuthorTrustPolicy,
			func(GateEvalInput) domain.PolicyVerdict {
				return domain.PolicyVerdict{Policy: "a-custom", Passed: true}
			},
		},
	}).HTTPHandler()
	env.seedAuthor(domain.AuthorProfile{Handle: "alice", TenureDays: 500, SecurityTrained: true})
	sha := env.createGitCommit("alice@example.com", "base")
	env.seedEmail("alice@example.com", "alice")
	env.seedArtifact(domain.ArtifactRecord{
		ID: "api@v1", Digest: "sha256:api@v1", CommitSHA: sha, CreatedAt: env.now.Add(-time.Hour),
	})
	env.seedVuln("sha256:api@v1", domain.VulnReport{ArtifactID: "api@v1"})
	cReq := httptest.NewRequest(http.MethodPost, "/v1/dry-run", strings.NewReader(`{"change":{"author":"alice","artifacts":["api@v1"]},"target_track":"dev"}`))
	cReq.Header.Set(auth.HeaderCallerSubject, "ci")
	cRec := httptest.NewRecorder()
	customH.ServeHTTP(cRec, cReq)
	if cRec.Code != http.StatusOK {
		t.Fatalf("custom gate policies status = %d, want 200", cRec.Code)
	}

	// Body too large across all three endpoints.
	smallH := NewService(Config{
		Artifacts: env.artifactsClient, Directory: env.directoryClient, GitRepo: env.gitRepoClient,
		Keystore: env.keystoreStore, PolicyFile: env.policyStore, Ledger: env.ledger, Now: env.nowFn, MaxBodyBytes: 2,
	}).HTTPHandler()
	for _, path := range []string{"/v1/dry-run", "/v1/releases/REL-1/promote", "/webhooks/git-tag", "/v1/deployments/batch-check"} {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader("12345"))
		rec := httptest.NewRecorder()
		smallH.ServeHTTP(rec, req)
		if rec.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("%s oversized status = %d, want 413", path, rec.Code)
		}
	}

	// Blocked webhook skips write and returns 200 with Allowed=false.
	if rec := env.post("/webhooks/git-tag",
		`{"ref":"refs/tags/prod/v1","head_commit":{"id":"`+string(sha)+`"},"artifacts":["api@v1"]}`,
		authed,
	); rec.Code != http.StatusOK {
		t.Fatalf("blocked webhook status = %d, want 200", rec.Code)
	}

	// Missing X-Webhook-Delivery header on allowed webhook returns 400.
	env.seedArtifact(domain.ArtifactRecord{
		ID: "ok@v1", Digest: "sha256:ok", CommitSHA: sha,
		KeyID: "releng-2026", Signature: env.sign("releng-2026", "sha256:ok"),
		CreatedAt: env.now,
	})
	env.seedVuln("sha256:ok", domain.VulnReport{ArtifactID: "ok@v1"})
	if missHdr := env.post("/webhooks/git-tag", `{"ref":"refs/tags/prod/v1","head_commit":{"id":"`+string(sha)+`"},"artifacts":["ok@v1"]}`, authed); missHdr.Code != http.StatusBadRequest {
		t.Fatalf("missing webhook delivery status = %d, want 400", missHdr.Code)
	}

	// Backend errors map to 500 across policyfile, keystore, vuln, directory, ledger.
	boom := errors.New("backend failure")

	t.Run("policyfile error -> 500", func(t *testing.T) {
		h := NewService(Config{
			Artifacts: env.artifactsClient, Directory: env.directoryClient, GitRepo: env.gitRepoClient,
			Keystore:   env.keystoreStore,
			PolicyFile: &policyfile.Store{FS: errFS{boom}, FreezePath: policyfile.DefaultFreezePath},
			Ledger:     env.ledger, Now: env.nowFn, MaxBodyBytes: wire.DefaultMaxBodyBytes,
		}).HTTPHandler()
		r := httptest.NewRequest(http.MethodPost, "/v1/dry-run", strings.NewReader(`{"change":{"author":"alice","artifacts":["api@v1"]},"target_track":"dev"}`))
		r.Header.Set(auth.HeaderCallerSubject, "ci")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusInternalServerError {
			t.Fatalf("got %d, want 500", w.Code)
		}
	})

	t.Run("keystore error -> 500", func(t *testing.T) {
		h := NewService(Config{
			Artifacts: env.artifactsClient, Directory: env.directoryClient, GitRepo: env.gitRepoClient,
			Keystore: &keystore.Store{FS: errFS{boom}}, PolicyFile: env.policyStore,
			Ledger: env.ledger, Now: env.nowFn, MaxBodyBytes: wire.DefaultMaxBodyBytes,
		}).HTTPHandler()
		r := httptest.NewRequest(http.MethodPost, "/v1/dry-run", strings.NewReader(`{"change":{"author":"alice","artifacts":["ok@v1"]},"target_track":"dev"}`))
		r.Header.Set(auth.HeaderCallerSubject, "ci")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusInternalServerError {
			t.Fatalf("got %d, want 500", w.Code)
		}
	})

	t.Run("vuln scanner error -> 500", func(t *testing.T) {
		env.mu.Lock()
		env.failVulns = true
		env.mu.Unlock()
		defer func() {
			env.mu.Lock()
			env.failVulns = false
			env.mu.Unlock()
		}()
		if r := env.post("/v1/dry-run", `{"change":{"author":"alice","artifacts":["api@v1"]},"target_track":"dev"}`, authed); r.Code != http.StatusInternalServerError {
			t.Fatalf("got %d, want 500", r.Code)
		}
		if r := env.post("/v1/deployments/batch-check", `{"author":"alice","deployments":[{"env":"dev","artifacts":["api@v1"]}]}`, authed); r.Code != http.StatusInternalServerError {
			t.Fatalf("batch-check got %d, want 500", r.Code)
		}
	})

	t.Run("author lookup error -> 500", func(t *testing.T) {
		env.mu.Lock()
		env.failAuthors = true
		env.mu.Unlock()
		defer func() {
			env.mu.Lock()
			env.failAuthors = false
			env.mu.Unlock()
		}()
		if r := env.post("/v1/dry-run", `{"change":{"author":"alice","artifacts":["api@v1"]},"target_track":"dev"}`, authed); r.Code != http.StatusInternalServerError {
			t.Fatalf("got %d, want 500", r.Code)
		}
		if r := env.post("/v1/deployments/batch-check", `{"author":"alice","deployments":[{"env":"dev","artifacts":["api@v1"]}]}`, authed); r.Code != http.StatusInternalServerError {
			t.Fatalf("batch-check got %d, want 500", r.Code)
		}
	})

	t.Run("ledger commit error -> 500 on promote and webhook", func(t *testing.T) {
		failLedger, err := ledger.Open(filepath.Join(t.TempDir(), "missing", "promotions.jsonl"))
		if err != nil {
			t.Fatalf("open failing ledger: %v", err)
		}
		h := NewService(Config{
			Artifacts: env.artifactsClient, Directory: env.directoryClient, GitRepo: env.gitRepoClient,
			Keystore: env.keystoreStore, PolicyFile: env.policyStore,
			Ledger: failLedger, Now: env.nowFn, MaxBodyBytes: wire.DefaultMaxBodyBytes,
		}).HTTPHandler()
		r1 := httptest.NewRequest(http.MethodPost, "/v1/releases/REL-ERR/promote", strings.NewReader(`{"release":{"initiator":"alice","bundle":{"refs":["ok@v1"]}},"destination":{"env":"prod"}}`))
		r1.Header.Set(auth.HeaderCallerSubject, "ci")
		w1 := httptest.NewRecorder()
		h.ServeHTTP(w1, r1)
		if w1.Code != http.StatusInternalServerError {
			t.Fatalf("promote got %d, want 500", w1.Code)
		}
		r2 := httptest.NewRequest(http.MethodPost, "/webhooks/git-tag", strings.NewReader(`{"ref":"refs/tags/prod/v1","head_commit":{"id":"`+string(sha)+`"},"artifacts":["ok@v1"]}`))
		r2.Header.Set(auth.HeaderCallerSubject, "ci")
		r2.Header.Set(headerWebhookDelivery, "CI-1")
		w2 := httptest.NewRecorder()
		h.ServeHTTP(w2, r2)
		if w2.Code != http.StatusInternalServerError {
			t.Fatalf("webhook got %d, want 500", w2.Code)
		}
	})
}
