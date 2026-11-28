package conventional

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dustinheestand/godi/demo/collab/artifacts"
	"github.com/dustinheestand/godi/demo/collab/auth"
	"github.com/dustinheestand/godi/demo/collab/clock"
	"github.com/dustinheestand/godi/demo/collab/directory"
	"github.com/dustinheestand/godi/demo/collab/gitrepo"
	"github.com/dustinheestand/godi/demo/collab/keystore"
	"github.com/dustinheestand/godi/demo/collab/ledger"
	"github.com/dustinheestand/godi/demo/collab/policyfile"
	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/demo/wire"
)

// integrationEnv wires an end-to-end test harness directly around
// real production clients: inline httptest.Server HTTP servers for Artifacts
// and Directory, real on-disk Ed25519 PEM keys and freeze.json in t.TempDir(),
// a real git init/commit repo for gitrepo.Client, and a real JSONL Ledger.
type integrationEnv struct {
	t         *testing.T
	now       time.Time
	keysDir   string
	configDir string
	repoDir   string

	mu              sync.Mutex
	artifacts       map[domain.ArtifactID]domain.ArtifactRecord
	vulns           map[string]domain.VulnReport
	authors         map[domain.AuthorHandle]domain.AuthorProfile
	emails          map[string]domain.AuthorHandle
	ticketRoutes    map[domain.TicketID]domain.Environment
	signingPrivs    map[string]ed25519.PrivateKey
	authorLookups   map[domain.AuthorHandle]int
	ticketLookups   map[domain.TicketID]int
	emailLookups    map[string]int
	artifactLookups map[domain.ArtifactID]int
	vulnLookups     map[string]int
	failVulns       bool
	failAuthors     bool

	artifactsClient *artifacts.Client
	directoryClient *directory.Client
	gitRepoClient   *gitrepo.Client
	keystoreStore   *keystore.Store
	policyStore     *policyfile.Store
	ledger          *ledger.Ledger
	nowFn           clock.NowFunc
	handler         http.Handler
}

func newIntegrationEnv(t *testing.T) *integrationEnv {
	t.Helper()
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	root := t.TempDir()
	keysDir := filepath.Join(root, "keys")
	configDir := filepath.Join(root, "config")
	repoDir := filepath.Join(root, "repo")
	for _, dir := range []string{keysDir, configDir, repoDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}

	initGitRepo(t, repoDir)

	led, err := ledger.Open(filepath.Join(root, "promotions.jsonl"))
	if err != nil {
		t.Fatalf("open ledger: %v", err)
	}

	env := &integrationEnv{
		t:               t,
		now:             now,
		keysDir:         keysDir,
		configDir:       configDir,
		repoDir:         repoDir,
		artifacts:       make(map[domain.ArtifactID]domain.ArtifactRecord),
		vulns:           make(map[string]domain.VulnReport),
		authors:         make(map[domain.AuthorHandle]domain.AuthorProfile),
		emails:          make(map[string]domain.AuthorHandle),
		ticketRoutes:    make(map[domain.TicketID]domain.Environment),
		signingPrivs:    make(map[string]ed25519.PrivateKey),
		authorLookups:   make(map[domain.AuthorHandle]int),
		ticketLookups:   make(map[domain.TicketID]int),
		emailLookups:    make(map[string]int),
		artifactLookups: make(map[domain.ArtifactID]int),
		vulnLookups:     make(map[string]int),
		keystoreStore:   &keystore.Store{FS: os.DirFS(keysDir)},
		policyStore:     &policyfile.Store{FS: os.DirFS(configDir), FreezePath: policyfile.DefaultFreezePath},
		gitRepoClient:   &gitrepo.Client{RepoDir: repoDir},
		ledger:          led,
		nowFn:           func() time.Time { return now },
	}

	artSrv := httptest.NewServer(env.artifactsMux())
	t.Cleanup(artSrv.Close)
	dirSrv := httptest.NewServer(env.directoryMux())
	t.Cleanup(dirSrv.Close)

	env.artifactsClient = &artifacts.Client{
		BaseURL:    artSrv.URL,
		HTTPClient: artSrv.Client(),
	}
	env.directoryClient = &directory.Client{
		BaseURL:    dirSrv.URL,
		HTTPClient: dirSrv.Client(),
	}
	env.handler = NewService(Config{
		Artifacts:    env.artifactsClient,
		Directory:    env.directoryClient,
		GitRepo:      env.gitRepoClient,
		Keystore:     env.keystoreStore,
		PolicyFile:   env.policyStore,
		Ledger:       env.ledger,
		Now:          env.nowFn,
		MaxProdAge:   24 * time.Hour,
		MaxBodyBytes: wire.DefaultMaxBodyBytes,
	}).HTTPHandler()
	return env
}

func (e *integrationEnv) artifactsMux() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/artifacts/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := domain.ArtifactID(r.PathValue("id"))
		e.mu.Lock()
		e.artifactLookups[id]++
		art, ok := e.artifacts[id]
		e.mu.Unlock()
		if !ok {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":         art.ID,
			"digest":     art.Digest,
			"commit_sha": art.CommitSHA,
			"built_by":   art.BuiltBy,
			"key_id":     art.KeyID,
			"signature":  art.Signature,
			"created_at": art.CreatedAt,
		})
	})
	mux.HandleFunc("GET /v1/scans/{digest}", func(w http.ResponseWriter, r *http.Request) {
		digest := r.PathValue("digest")
		e.mu.Lock()
		e.vulnLookups[digest]++
		fail := e.failVulns
		rep, ok := e.vulns[digest]
		e.mu.Unlock()
		if fail {
			http.Error(w, "scanner unavailable", http.StatusInternalServerError)
			return
		}
		if !ok {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"artifact_id": rep.ArtifactID,
			"findings": map[string]int{
				"critical": rep.Critical,
				"high":     rep.High,
				"medium":   rep.Medium,
			},
		})
	})
	return mux
}

func (e *integrationEnv) directoryMux() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/authors/{handle}", func(w http.ResponseWriter, r *http.Request) {
		h := domain.AuthorHandle(r.PathValue("handle"))
		e.mu.Lock()
		e.authorLookups[h]++
		fail := e.failAuthors
		prof, ok := e.authors[h]
		e.mu.Unlock()
		if fail {
			http.Error(w, "directory unavailable", http.StatusInternalServerError)
			return
		}
		if !ok {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"handle":           prof.Handle,
			"tenure_days":      prof.TenureDays,
			"recent_incidents": prof.RecentIncidents,
			"security_trained": prof.SecurityTrained,
		})
	})
	mux.HandleFunc("GET /v1/users", func(w http.ResponseWriter, r *http.Request) {
		email := r.URL.Query().Get("email")
		e.mu.Lock()
		e.emailLookups[email]++
		h, ok := e.emails[email]
		e.mu.Unlock()
		if !ok {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"handle": string(h)})
	})
	mux.HandleFunc("GET /v1/tickets/{id}/route", func(w http.ResponseWriter, r *http.Request) {
		id := domain.TicketID(r.PathValue("id"))
		e.mu.Lock()
		e.ticketLookups[id]++
		env, ok := e.ticketRoutes[id]
		e.mu.Unlock()
		if !ok {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"env": string(env)})
	})
	return mux
}

func (e *integrationEnv) sign(keyID, digest string) string {
	e.t.Helper()
	e.mu.Lock()
	priv, ok := e.signingPrivs[keyID]
	e.mu.Unlock()
	if !ok {
		pub, generated, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			e.t.Fatalf("generate ed25519 key: %v", err)
		}
		pemBytes, err := keystore.EncodePublicKeyPEM(pub)
		if err != nil {
			e.t.Fatalf("encode PEM: %v", err)
		}
		if err := os.WriteFile(filepath.Join(e.keysDir, keyID+".pub"), pemBytes, 0o600); err != nil {
			e.t.Fatalf("write pub key: %v", err)
		}
		e.mu.Lock()
		e.signingPrivs[keyID] = generated
		priv = generated
		e.mu.Unlock()
	}
	return base64.StdEncoding.EncodeToString(ed25519.Sign(priv, []byte(digest)))
}

func (e *integrationEnv) seedAuthor(p domain.AuthorProfile) {
	e.mu.Lock()
	e.authors[p.Handle] = p
	e.mu.Unlock()
}

func (e *integrationEnv) seedEmail(email string, handle domain.AuthorHandle) {
	e.mu.Lock()
	e.emails[email] = handle
	e.mu.Unlock()
}

func (e *integrationEnv) seedTicketRoute(id domain.TicketID, env domain.Environment) {
	e.mu.Lock()
	e.ticketRoutes[id] = env
	e.mu.Unlock()
}

func (e *integrationEnv) seedArtifact(a domain.ArtifactRecord) {
	e.mu.Lock()
	e.artifacts[a.ID] = a
	e.mu.Unlock()
}

func (e *integrationEnv) seedVuln(digest string, rep domain.VulnReport) {
	e.mu.Lock()
	e.vulns[digest] = rep
	e.mu.Unlock()
}

func (e *integrationEnv) writeFreezeWindow(w domain.FreezeWindow) {
	e.t.Helper()
	raw, err := json.Marshal(map[string]any{
		"start":  w.Start.UTC().Format(time.RFC3339),
		"end":    w.End.UTC().Format(time.RFC3339),
		"reason": w.Reason,
	})
	if err != nil {
		e.t.Fatalf("marshal freeze.json: %v", err)
	}
	if err := os.WriteFile(filepath.Join(e.configDir, policyfile.DefaultFreezePath), raw, 0o600); err != nil {
		e.t.Fatalf("write freeze.json: %v", err)
	}
}

func (e *integrationEnv) clearFreezeWindow() {
	_ = os.Remove(filepath.Join(e.configDir, policyfile.DefaultFreezePath))
}

func (e *integrationEnv) createGitCommit(email, msg string) domain.CommitSHA {
	e.t.Helper()
	cmd := exec.Command("git", "-C", e.repoDir, "-c", "commit.gpgsign=false", "commit", "--allow-empty", "-q", "-m", msg)
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Release Author",
		"GIT_AUTHOR_EMAIL="+email,
		"GIT_COMMITTER_NAME=Release Author",
		"GIT_COMMITTER_EMAIL="+email,
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		e.t.Fatalf("git commit: %v\n%s", err, string(out))
	}
	rev := exec.Command("git", "-C", e.repoDir, "rev-parse", "HEAD")
	out, err := rev.CombinedOutput()
	if err != nil {
		e.t.Fatalf("git rev-parse: %v\n%s", err, string(out))
	}
	return domain.CommitSHA(strings.TrimSpace(string(out)))
}

func initGitRepo(t *testing.T, dir string) {
	t.Helper()
	cmd := exec.Command("git", "init", "-q", "-b", "main", dir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, string(out))
	}
}

func (e *integrationEnv) post(path, body string, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	e.handler.ServeHTTP(rec, req)
	return rec
}

func TestIntegration_DryRunAndPromote(t *testing.T) {
	env := newIntegrationEnv(t)
	env.seedAuthor(domain.AuthorProfile{Handle: "alice", TenureDays: 500, SecurityTrained: true})
	env.seedAuthor(domain.AuthorProfile{Handle: "eve", TenureDays: 10, SecurityTrained: false, RecentIncidents: 2})

	for _, id := range []domain.ArtifactID{"api@v1", "worker@v1", "web@v1"} {
		d := "sha256:" + string(id)
		env.seedArtifact(domain.ArtifactRecord{
			ID: id, Digest: d, CommitSHA: "abc1234",
			KeyID: "releng-2026", Signature: env.sign("releng-2026", d),
			CreatedAt: env.now.Add(-2 * time.Hour),
		})
		env.seedVuln(d, domain.VulnReport{ArtifactID: id, High: 1})
	}
	env.seedArtifact(domain.ArtifactRecord{
		ID: "bad@v1-dev", Digest: "sha256:bad", CommitSHA: "wip-001", CreatedAt: env.now.Add(-48 * time.Hour),
	})
	env.seedVuln("sha256:bad", domain.VulnReport{ArtifactID: "bad@v1-dev", Critical: 1})
	env.seedArtifact(domain.ArtifactRecord{
		ID: "tampered@v1", Digest: "sha256:tampered", CommitSHA: "abc",
		KeyID: "releng-2026", Signature: env.sign("releng-2026", "sha256:other"), CreatedAt: env.now,
	})
	env.seedVuln("sha256:tampered", domain.VulnReport{ArtifactID: "tampered@v1", High: 1})
	env.seedArtifact(domain.ArtifactRecord{
		ID: "rogue@v1", Digest: "sha256:rogue", CommitSHA: "abc",
		KeyID: "rogue-key", Signature: "AAAA", CreatedAt: env.now,
	})
	env.seedVuln("sha256:rogue", domain.VulnReport{ArtifactID: "rogue@v1"})

	authed := map[string]string{auth.HeaderCallerSubject: "ci-runner", auth.HeaderCallerTeam: "platform"}

	dryRec := env.post("/v1/dry-run", `{"change":{"author":"alice","artifacts":["api@v1","worker@v1","web@v1"]},"target_track":"prod"}`, authed)
	if dryRec.Code != http.StatusOK {
		t.Fatalf("dry-run status = %d, body = %s", dryRec.Code, dryRec.Body.String())
	}
	var dryGot wire.DryRunResponse
	if err := json.Unmarshal(dryRec.Body.Bytes(), &dryGot); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !dryGot.Decision.Allowed || env.authorLookups["alice"] != 1 {
		t.Fatalf("allowed=%v lookups=%d", dryGot.Decision.Allowed, env.authorLookups["alice"])
	}

	devRec := env.post("/v1/dry-run", `{"change":{"author":"alice","artifacts":["api@v1"]},"target_track":"dev"}`, authed)
	if devRec.Code != http.StatusOK {
		t.Fatalf("dev dry-run status = %d", devRec.Code)
	}

	badRec := env.post("/v1/dry-run", `{"change":{"author":"eve","artifacts":["bad@v1-dev","tampered@v1","rogue@v1"]},"target_track":"prod"}`, authed)
	var badGot wire.DryRunResponse
	if err := json.Unmarshal(badRec.Body.Bytes(), &badGot); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if badGot.Decision.Allowed || len(badGot.Decision.BlockingReasons) == 0 {
		t.Fatalf("expected bad bundle to be blocked: %+v", badGot)
	}

	blockedProm := env.post("/v1/releases/REL-0/promote", `{"release":{"initiator":"eve","bundle":{"refs":["bad@v1-dev"]}},"destination":{"env":"prod"}}`, authed)
	if blockedProm.Code != http.StatusOK || len(env.ledger.ListPromotions()) != 0 {
		t.Fatalf("blocked promote status=%d commits=%d", blockedProm.Code, len(env.ledger.ListPromotions()))
	}

	okProm := env.post("/v1/releases/REL-1/promote", `{"release":{"initiator":"alice","bundle":{"refs":["api@v1"]}},"destination":{"env":"prod"}}`, authed)
	if okProm.Code != http.StatusOK || len(env.ledger.ListPromotions()) != 1 {
		t.Fatalf("promote status=%d commits=%d", okProm.Code, len(env.ledger.ListPromotions()))
	}

	dupProm := env.post("/v1/releases/REL-2/promote", `{"release":{"initiator":"alice","bundle":{"refs":["api@v1"]}},"destination":{"env":"prod"}}`, authed)
	if dupProm.Code != http.StatusConflict {
		t.Fatalf("duplicate status = %d, want 409", dupProm.Code)
	}
}

func TestIntegration_FreezeWindowLiveDiskReload(t *testing.T) {
	env := newIntegrationEnv(t)
	env.seedAuthor(domain.AuthorProfile{Handle: "alice", TenureDays: 500, SecurityTrained: true})
	for _, id := range []domain.ArtifactID{"api@v1", "worker@v1"} {
		d := "sha256:" + string(id)
		env.seedArtifact(domain.ArtifactRecord{
			ID: id, Digest: d, CommitSHA: "abc", KeyID: "releng-2026",
			Signature: env.sign("releng-2026", d), CreatedAt: env.now.Add(-time.Hour),
		})
		env.seedVuln(d, domain.VulnReport{ArtifactID: id})
	}
	env.writeFreezeWindow(domain.FreezeWindow{
		Start: env.now.Add(-time.Hour), End: env.now.Add(time.Hour), Reason: "holiday freeze",
	})

	rec := env.post("/v1/dry-run", `{"change":{"author":"alice","artifacts":["api@v1","worker@v1"]},"target_track":"prod"}`,
		map[string]string{auth.HeaderCallerSubject: "releng", auth.HeaderCallerTeam: "platform"})
	var got wire.DryRunResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got.Decision.Allowed {
		t.Fatalf("expected active freeze to block non-oncall caller")
	}

	ovRec := env.post("/v1/dry-run", `{"change":{"author":"alice","artifacts":["api@v1"]},"target_track":"prod"}`,
		map[string]string{auth.HeaderCallerSubject: "sre", auth.HeaderCallerTeam: "oncall"})
	var ovGot wire.DryRunResponse
	if err := json.Unmarshal(ovRec.Body.Bytes(), &ovGot); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !ovGot.Decision.Allowed {
		t.Fatalf("expected oncall maintainer to override freeze: %+v", ovGot)
	}

	env.clearFreezeWindow()
	unblocked := env.post("/v1/dry-run", `{"change":{"author":"alice","artifacts":["api@v1"]},"target_track":"prod"}`,
		map[string]string{auth.HeaderCallerSubject: "releng", auth.HeaderCallerTeam: "platform"})
	var unGot wire.DryRunResponse
	if err := json.Unmarshal(unblocked.Body.Bytes(), &unGot); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !unGot.Decision.Allowed {
		t.Fatalf("expected cleared freeze.json to unblock immediately")
	}
}

func TestIntegration_AuthorRiskDiamond(t *testing.T) {
	env := newIntegrationEnv(t)
	env.seedAuthor(domain.AuthorProfile{Handle: "bob", TenureDays: 400, SecurityTrained: false, RecentIncidents: 1})
	env.seedArtifact(domain.ArtifactRecord{
		ID: "api@v1", Digest: "sha256:api", CommitSHA: "abc", KeyID: "releng-2026",
		Signature: env.sign("releng-2026", "sha256:api"), CreatedAt: env.now.Add(-time.Hour),
	})
	env.seedVuln("sha256:api", domain.VulnReport{ArtifactID: "api@v1", High: 1})

	rec := env.post("/v1/dry-run", `{"change":{"author":"bob","artifacts":["api@v1"]},"target_track":"prod"}`,
		map[string]string{auth.HeaderCallerSubject: "ci", auth.HeaderCallerTeam: "eng"})
	var got wire.DryRunResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got.Decision.Allowed || env.authorLookups["bob"] != 1 {
		t.Fatalf("allowed=%v lookups=%d", got.Decision.Allowed, env.authorLookups["bob"])
	}
}

func TestIntegration_PromoteOptionalEnvRoutesLazily(t *testing.T) {
	env := newIntegrationEnv(t)
	env.seedAuthor(domain.AuthorProfile{Handle: "alice", TenureDays: 500, SecurityTrained: true})
	env.seedTicketRoute("REL-99", domain.EnvProd)
	env.seedArtifact(domain.ArtifactRecord{
		ID: "api@v1", Digest: "sha256:api", CommitSHA: "abc", KeyID: "releng-2026",
		Signature: env.sign("releng-2026", "sha256:api"), CreatedAt: env.now.Add(-time.Hour),
	})
	env.seedVuln("sha256:api", domain.VulnReport{ArtifactID: "api@v1"})

	headers := map[string]string{auth.HeaderCallerSubject: "releng", auth.HeaderCallerTeam: "release"}

	expRec := env.post("/v1/releases/REL-EXP/promote",
		`{"release":{"initiator":"alice","bundle":{"refs":["api@v1"]}},"destination":{"env":"staging"}}`, headers)
	if expRec.Code != http.StatusOK || env.ticketLookups["REL-EXP"] != 0 {
		t.Fatalf("explicit status=%d lookups=%d", expRec.Code, env.ticketLookups["REL-EXP"])
	}

	routeRec := env.post("/v1/releases/REL-99/promote",
		`{"release":{"initiator":"alice","bundle":{"refs":["api@v1"]}}}`, headers)
	if routeRec.Code != http.StatusOK || env.ticketLookups["REL-99"] != 1 {
		t.Fatalf("routed status=%d lookups=%d", routeRec.Code, env.ticketLookups["REL-99"])
	}

	missRec := env.post("/v1/releases/REL-MISSING/promote",
		`{"release":{"initiator":"alice","bundle":{"refs":["api@v1"]}}}`, headers)
	if missRec.Code != http.StatusNotFound {
		t.Fatalf("missing ticket status = %d, want 404", missRec.Code)
	}
}

func TestIntegration_WebhookGitTagUsesRealGitRepoAndDirectory(t *testing.T) {
	env := newIntegrationEnv(t)
	sha := env.createGitCommit("alice@example.com", "Release v2.4.0")
	env.seedEmail("alice@example.com", "alice")
	env.seedAuthor(domain.AuthorProfile{Handle: "alice", TenureDays: 500, SecurityTrained: true})
	for _, id := range []domain.ArtifactID{"api@v1", "worker@v1"} {
		d := "sha256:" + string(id)
		env.seedArtifact(domain.ArtifactRecord{
			ID: id, Digest: d, CommitSHA: sha, KeyID: "releng-2026",
			Signature: env.sign("releng-2026", d), CreatedAt: env.now.Add(-time.Hour),
		})
		env.seedVuln(d, domain.VulnReport{ArtifactID: id})
	}

	body := `{"ref":"refs/tags/prod/v2.4.0","head_commit":{"id":"` + string(sha) + `"},"artifacts":["api@v1","worker@v1"],"repository":"acme/payments"}`
	rec := env.post("/webhooks/git-tag", body, map[string]string{
		auth.HeaderCallerSubject: "git-webhook",
		auth.HeaderCallerTeam:    "ci",
		headerWebhookDelivery:    "CI-77",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("webhook status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var got wire.PromoteResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !got.Decision.Allowed || got.Decision.Initiator != "alice" || got.Receipt == nil || got.Receipt.TicketID != "CI-77" {
		t.Fatalf("unexpected webhook response: %+v", got)
	}
	if env.emailLookups["alice@example.com"] != 1 || env.authorLookups["alice"] != 1 {
		t.Fatalf("expected 1 email & 1 author lookup, got email=%d author=%d",
			env.emailLookups["alice@example.com"], env.authorLookups["alice"])
	}
}

func TestIntegration_BatchCheckSharesSingleAuthorLookup(t *testing.T) {
	env := newIntegrationEnv(t)
	env.writeFreezeWindow(domain.FreezeWindow{
		Start:  env.now.Add(-time.Hour),
		End:    env.now.Add(2 * time.Hour),
		Reason: "holiday freeze",
	})
	env.seedAuthor(domain.AuthorProfile{Handle: "alice", TenureDays: 500, SecurityTrained: true})
	env.seedArtifact(domain.ArtifactRecord{
		ID: "api@v1", Digest: "sha256:api", CommitSHA: "abc", KeyID: "releng-2026",
		Signature: env.sign("releng-2026", "sha256:api"), CreatedAt: env.now.Add(-time.Hour),
	})
	env.seedVuln("sha256:api", domain.VulnReport{ArtifactID: "api@v1", High: 1})
	env.seedArtifact(domain.ArtifactRecord{
		ID: "canary@v1", Digest: "sha256:canary", CommitSHA: "def", CreatedAt: env.now.Add(-time.Hour),
	})
	env.seedVuln("sha256:canary", domain.VulnReport{ArtifactID: "canary@v1"})

	rec := env.post("/v1/deployments/batch-check",
		`{"author":"alice","deployments":[{"env":"staging","artifacts":["api@v1","canary@v1"]},{"env":"prod","artifacts":["api@v1","canary@v1"]}]}`,
		map[string]string{auth.HeaderCallerSubject: "release-dashboard", auth.HeaderCallerTeam: "platform"},
	)
	if rec.Code != http.StatusOK {
		t.Fatalf("batch-check status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var got wire.BatchCheckResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got.Result.Allowed || len(got.Result.Deployments) != 2 || !got.Result.Deployments[0].Allowed || got.Result.Deployments[1].Allowed {
		t.Fatalf("unexpected batch-check result: %+v", got.Result)
	}
	if env.authorLookups["alice"] != 1 {
		t.Fatalf("expected 1 author lookup across 2 deployments x 2 artifacts, got %d", env.authorLookups["alice"])
	}
	if env.artifactLookups["api@v1"] != 1 || env.artifactLookups["canary@v1"] != 1 {
		t.Fatalf("expected 1 artifact lookup per unique ID across staging+prod, got api=%d canary=%d",
			env.artifactLookups["api@v1"], env.artifactLookups["canary@v1"])
	}
	if env.vulnLookups["sha256:api"] != 1 || env.vulnLookups["sha256:canary"] != 1 {
		t.Fatalf("expected 1 vuln lookup per unique digest across staging+prod, got api=%d canary=%d",
			env.vulnLookups["sha256:api"], env.vulnLookups["sha256:canary"])
	}
}

func TestIntegration_PostWritePromotionAuditReusesPreWriteLookups(t *testing.T) {
	env := newIntegrationEnv(t)
	env.seedAuthor(domain.AuthorProfile{Handle: "alice", TenureDays: 500, SecurityTrained: true})
	env.writeFreezeWindow(domain.FreezeWindow{
		Start:  env.now.Add(-time.Hour),
		End:    env.now.Add(2 * time.Hour),
		Reason: "holiday freeze",
	})
	for _, id := range []domain.ArtifactID{"api@v1", "worker@v1"} {
		d := "sha256:" + string(id)
		env.seedArtifact(domain.ArtifactRecord{
			ID: id, Digest: d, CommitSHA: domain.CommitSHA("sha-" + string(id)), BuiltBy: "alice",
			KeyID: "releng-2026", Signature: env.sign("releng-2026", d), CreatedAt: env.now.Add(-time.Hour),
		})
		env.seedVuln(d, domain.VulnReport{ArtifactID: id})
	}

	oncallHeaders := map[string]string{auth.HeaderCallerSubject: "sre-alice", auth.HeaderCallerTeam: "oncall"}

	// First prod promotion during active freeze (oncall maintainer override).
	rec1 := env.post("/v1/releases/REL-EMG-1/promote",
		`{"release":{"initiator":"alice","bundle":{"refs":["api@v1"]}},"destination":{"env":"prod"}}`, oncallHeaders)
	if rec1.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec1.Code, rec1.Body.String())
	}
	var got1 wire.PromoteResponse
	if err := json.Unmarshal(rec1.Body.Bytes(), &got1); err != nil {
		t.Fatalf("unmarshal 1: %v", err)
	}
	if got1.Audit == nil || !got1.Audit.EmergencyOverride || got1.Audit.EnvPromotionCount != 1 || len(got1.Audit.Artifacts) != 1 || got1.Audit.Artifacts[0].CommitSHA != "sha-api@v1" {
		t.Fatalf("unexpected emergency audit: %+v", got1.Audit)
	}
	if env.authorLookups["alice"] != 1 || env.artifactLookups["api@v1"] != 1 {
		t.Fatalf("expected 1 author & 1 artifact lookup, got author=%d artifact=%d", env.authorLookups["alice"], env.artifactLookups["api@v1"])
	}

	// Second prod promotion after freeze clears increments EnvPromotionCount to 2.
	env.writeFreezeWindow(domain.FreezeWindow{})
	rec2 := env.post("/v1/releases/REL-2/promote",
		`{"release":{"initiator":"alice","bundle":{"refs":["worker@v1"]}},"destination":{"env":"prod"}}`, oncallHeaders)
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

func TestIntegration_ArtifactBuilderRiskAcrossAllEndpoints(t *testing.T) {
	env := newIntegrationEnv(t)
	sha := env.createGitCommit("alice@example.com", "Release v3.0.0")
	env.seedEmail("alice@example.com", "alice")
	env.seedTicketRoute("REL-PROD", domain.EnvProd)

	env.seedAuthor(domain.AuthorProfile{Handle: "alice", TenureDays: 500, SecurityTrained: true})                     // risk 0
	env.seedAuthor(domain.AuthorProfile{Handle: "carol", TenureDays: 500, SecurityTrained: true, RecentIncidents: 1}) // risk 45
	env.seedAuthor(domain.AuthorProfile{Handle: "dave", TenureDays: 30, SecurityTrained: false, RecentIncidents: 0})  // risk 50
	env.seedAuthor(domain.AuthorProfile{Handle: "bob", TenureDays: 400, SecurityTrained: false, RecentIncidents: 1})  // risk 75

	seedBuilt := func(id domain.ArtifactID, builder domain.AuthorHandle) {
		d := "sha256:" + string(id)
		env.seedArtifact(domain.ArtifactRecord{
			ID:        id,
			Digest:    d,
			CommitSHA: sha,
			BuiltBy:   builder,
			KeyID:     "releng-2026",
			Signature: env.sign("releng-2026", d),
			CreatedAt: env.now.Add(-time.Hour),
		})
		env.seedVuln(d, domain.VulnReport{ArtifactID: id})
	}
	seedBuilt("safe@v1", "carol")
	seedBuilt("border@v1", "dave")
	seedBuilt("risky@v1", "bob")
	seedBuilt("risky2@v1", "bob")
	seedBuilt("ghost@v1", "ghost-builder")

	headers := map[string]string{
		auth.HeaderCallerSubject: "sre-alice",
		auth.HeaderCallerTeam:    "oncall",
	}

	// 1. Dry-run: builder risk 45 passes prod; risk 50 and 75 block prod; bob deduplicated across 2 artifacts.
	safeDry := env.post("/v1/dry-run", `{"change":{"author":"alice","artifacts":["safe@v1"]},"target_track":"prod"}`, headers)
	if safeDry.Code != http.StatusOK {
		t.Fatalf("safe dry-run status = %d, body = %s", safeDry.Code, safeDry.Body.String())
	}
	var safeDryGot wire.DryRunResponse
	if err := json.Unmarshal(safeDry.Body.Bytes(), &safeDryGot); err != nil {
		t.Fatalf("unmarshal safe dry-run: %v", err)
	}
	if !safeDryGot.Decision.Allowed {
		t.Fatalf("expected risk-45 builder to pass prod, blockers=%v", safeDryGot.Decision.BlockingReasons)
	}

	riskyDry := env.post("/v1/dry-run", `{"change":{"author":"alice","artifacts":["safe@v1","border@v1","risky@v1","risky2@v1"]},"target_track":"prod"}`, headers)
	if riskyDry.Code != http.StatusOK {
		t.Fatalf("risky dry-run status = %d, body = %s", riskyDry.Code, riskyDry.Body.String())
	}
	var riskyDryGot wire.DryRunResponse
	if err := json.Unmarshal(riskyDry.Body.Bytes(), &riskyDryGot); err != nil {
		t.Fatalf("unmarshal risky dry-run: %v", err)
	}
	if riskyDryGot.Decision.Allowed {
		t.Fatal("expected high-risk artifact builders to block prod dry-run")
	}
	if !riskyDryGot.Decision.Assessments[0].Allowed || riskyDryGot.Decision.Assessments[1].Allowed || riskyDryGot.Decision.Assessments[2].Allowed || riskyDryGot.Decision.Assessments[3].Allowed {
		t.Fatalf("unexpected assessments: %+v", riskyDryGot.Decision.Assessments)
	}
	if env.authorLookups["bob"] != 1 {
		t.Fatalf("expected 1 deduplicated bob lookup across risky@v1 and risky2@v1, got %d", env.authorLookups["bob"])
	}

	stagingDry := env.post("/v1/dry-run", `{"change":{"author":"alice","artifacts":["risky@v1"]},"target_track":"staging"}`, headers)
	if stagingDry.Code != http.StatusOK {
		t.Fatalf("staging dry-run status = %d, body = %s", stagingDry.Code, stagingDry.Body.String())
	}
	var stagingDryGot wire.DryRunResponse
	if err := json.Unmarshal(stagingDry.Body.Bytes(), &stagingDryGot); err != nil {
		t.Fatalf("unmarshal staging dry-run: %v", err)
	}
	if !stagingDryGot.Decision.Allowed {
		t.Fatalf("expected staging dry-run to allow risk-75 builder, blockers=%v", stagingDryGot.Decision.BlockingReasons)
	}

	// 2. Promote: blocks prod (via ticket routing) with 0 commits; allows staging.
	promBlocked := env.post("/v1/releases/REL-PROD/promote",
		`{"release":{"initiator":"alice","bundle":{"refs":["risky@v1"]}}}`, headers)
	if promBlocked.Code != http.StatusOK {
		t.Fatalf("blocked promote status = %d, body = %s", promBlocked.Code, promBlocked.Body.String())
	}
	var promBlockedGot wire.PromoteResponse
	if err := json.Unmarshal(promBlocked.Body.Bytes(), &promBlockedGot); err != nil {
		t.Fatalf("unmarshal blocked promote: %v", err)
	}
	if promBlockedGot.Decision.Allowed || promBlockedGot.Receipt != nil || promBlockedGot.Audit != nil {
		t.Fatalf("expected blocked promote with nil Receipt/Audit: %+v", promBlockedGot)
	}
	if len(env.ledger.ListPromotions()) != 0 {
		t.Fatalf("expected 0 ledger commits on blocked promote, got %d", len(env.ledger.ListPromotions()))
	}

	promStaging := env.post("/v1/releases/REL-STG/promote",
		`{"release":{"initiator":"alice","bundle":{"refs":["risky@v1"]}},"destination":{"env":"staging"}}`, headers)
	if promStaging.Code != http.StatusOK {
		t.Fatalf("staging promote status = %d, body = %s", promStaging.Code, promStaging.Body.String())
	}
	if len(env.ledger.ListPromotions()) != 1 {
		t.Fatalf("expected 1 ledger commit for staging promote, got %d", len(env.ledger.ListPromotions()))
	}

	// 3. Git-tag webhook: blocks prod for risk-50 builder without writing to ledger; allows risk-45 builder.
	whHeaders := map[string]string{
		auth.HeaderCallerSubject: "git-webhook",
		auth.HeaderCallerTeam:    "ci",
		headerWebhookDelivery:    "CI-300",
	}
	whBlocked := env.post("/webhooks/git-tag",
		`{"ref":"refs/tags/prod/v3.0.0","head_commit":{"id":"`+string(sha)+`"},"artifacts":["border@v1"]}`, whHeaders)
	if whBlocked.Code != http.StatusOK {
		t.Fatalf("blocked webhook status = %d, body = %s", whBlocked.Code, whBlocked.Body.String())
	}
	var whBlockedGot wire.PromoteResponse
	if err := json.Unmarshal(whBlocked.Body.Bytes(), &whBlockedGot); err != nil {
		t.Fatalf("unmarshal blocked webhook: %v", err)
	}
	if whBlockedGot.Decision.Allowed || whBlockedGot.Receipt != nil || len(env.ledger.ListPromotions()) != 1 {
		t.Fatalf("expected blocked webhook without commit: %+v (commits=%d)", whBlockedGot, len(env.ledger.ListPromotions()))
	}

	whAllowed := env.post("/webhooks/git-tag",
		`{"ref":"refs/tags/prod/v3.0.1","head_commit":{"id":"`+string(sha)+`"},"artifacts":["safe@v1"]}`, whHeaders)
	if whAllowed.Code != http.StatusOK {
		t.Fatalf("allowed webhook status = %d, body = %s", whAllowed.Code, whAllowed.Body.String())
	}
	var whAllowedGot wire.PromoteResponse
	if err := json.Unmarshal(whAllowed.Body.Bytes(), &whAllowedGot); err != nil {
		t.Fatalf("unmarshal allowed webhook: %v", err)
	}
	if !whAllowedGot.Decision.Allowed || whAllowedGot.Receipt == nil || len(env.ledger.ListPromotions()) != 2 {
		t.Fatalf("expected allowed webhook commit: %+v (commits=%d)", whAllowedGot, len(env.ledger.ListPromotions()))
	}

	// 4. Batch-check: allows dev & staging, blocks prod, deduplicates builder lookup across deployments.
	bobBefore := env.authorLookups["bob"]
	batchRec := env.post("/v1/deployments/batch-check",
		`{"author":"alice","deployments":[{"env":"dev","artifacts":["safe@v1","risky@v1"]},{"env":"staging","artifacts":["safe@v1","risky@v1"]},{"env":"prod","artifacts":["safe@v1","risky@v1"]}]}`,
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
	if env.authorLookups["bob"]-bobBefore != 1 {
		t.Fatalf("expected 1 bob lookup across 3 batch deployments, got %d", env.authorLookups["bob"]-bobBefore)
	}

	// 5. Missing builder in Directory returns 404 across all 4 endpoints with no ledger writes.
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
			path:    "/v1/releases/REL-GHOST/promote",
			body:    `{"release":{"initiator":"alice","bundle":{"refs":["ghost@v1"]}},"destination":{"env":"prod"}}`,
			headers: headers,
		},
		{
			name:    "git-tag missing builder -> 404",
			path:    "/webhooks/git-tag",
			body:    `{"ref":"refs/tags/prod/v3.0.2","head_commit":{"id":"` + string(sha) + `"},"artifacts":["ghost@v1"]}`,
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
			rec := env.post(tc.path, tc.body, tc.headers)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("status = %d, want 404 (body=%s)", rec.Code, rec.Body.String())
			}
		})
	}
	if len(env.ledger.ListPromotions()) != 2 {
		t.Fatalf("expected no additional ledger commits on 404s, got %d", len(env.ledger.ListPromotions()))
	}
}
