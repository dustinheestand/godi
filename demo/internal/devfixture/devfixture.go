// Package devfixture bootstraps local-development state and an in-process
// localhost upstream HTTP+JSON server so `go run .` works out-of-the-box while
// genuinely exercising outbound HTTP+JSON, filesystem reads, Ed25519 signing,
// real `git` subprocess execution, and durable JSONL ledger writes.
package devfixture

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/dustinheestand/godi/demo/collab/keystore"
	"github.com/dustinheestand/godi/demo/collab/policyfile"
)

// KeyID is the signing key identifier seeded into the local dev fixture.
const KeyID = "releng-2026"

// Env holds paths and endpoints prepared for running the Release Gatekeeper
// locally with real outbound I/O.
type Env struct {
	ConfigDir    string
	KeysDir      string
	RepoDir      string
	LedgerPath   string
	CommitSHA    string
	ArtifactsURL string
	DirectoryURL string

	upstreamSrv *http.Server
	tempDir     string
}

// Bootstrap creates or reuses stateDir (defaulting to a temporary directory),
// seeds freeze.json, an Ed25519 PKIX PEM public key, and a real local git repo,
// and starts a local upstream HTTP+JSON server for any unset service URLs.
func Bootstrap(stateDir, artifactsURL, directoryURL string, now time.Time) (*Env, error) {
	dir := stateDir
	tempDir := ""
	if dir == "" {
		var err error
		dir, err = os.MkdirTemp("", "gatekeeper-*")
		if err != nil {
			return nil, fmt.Errorf("devfixture: create state dir: %w", err)
		}
		tempDir = dir
	}

	configDir := filepath.Join(dir, "config")
	keysDir := filepath.Join(dir, "keys")
	repoDir := filepath.Join(dir, "repo")
	for _, d := range []string{configDir, keysDir, repoDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return nil, err
		}
	}

	// 1. Live freeze.json file on disk (preserve existing edits if reusing -state-dir).
	freezePath := filepath.Join(configDir, policyfile.DefaultFreezePath)
	if _, err := os.Stat(freezePath); errors.Is(err, os.ErrNotExist) {
		freezeJSON, err := json.MarshalIndent(map[string]any{
			"start":  now.Add(-1 * time.Hour),
			"end":    now.Add(3 * time.Hour),
			"reason": "holiday prod freeze",
		}, "", "  ")
		if err != nil {
			return nil, err
		}
		if err := os.WriteFile(freezePath, append(freezeJSON, '\n'), 0o644); err != nil {
			return nil, err
		}
	}

	// 2. Real Ed25519 keypair + PKIX PEM public key on disk.
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	pemBytes, err := keystore.EncodePublicKeyPEM(pub)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(keysDir, KeyID+".pub"), pemBytes, 0o644); err != nil {
		return nil, err
	}

	// 3. Real local git repo with a deterministic commit SHA.
	sha, err := ensureSeededGitRepo(repoDir)
	if err != nil {
		return nil, err
	}

	env := &Env{
		ConfigDir:    configDir,
		KeysDir:      keysDir,
		RepoDir:      repoDir,
		LedgerPath:   filepath.Join(dir, "promotions.jsonl"),
		CommitSHA:    sha,
		ArtifactsURL: artifactsURL,
		DirectoryURL: directoryURL,
		tempDir:      tempDir,
	}

	// 4. Local upstream HTTP+JSON server if external URLs were not provided.
	if env.ArtifactsURL == "" || env.DirectoryURL == "" {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return nil, fmt.Errorf("devfixture: listen upstream: %w", err)
		}
		upstreamURL := "http://" + ln.Addr().String()
		if env.ArtifactsURL == "" {
			env.ArtifactsURL = upstreamURL
		}
		if env.DirectoryURL == "" {
			env.DirectoryURL = upstreamURL
		}
		env.upstreamSrv = &http.Server{
			Handler:           newUpstreamHandler(now, sha, priv),
			ReadHeaderTimeout: 5 * time.Second,
		}
		go func() {
			if err := env.upstreamSrv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
				log.Printf("local upstream error: %v", err)
			}
		}()
	}

	return env, nil
}

// Shutdown stops the local upstream server (if started) and removes any
// auto-created temporary state directory.
func (e *Env) Shutdown(ctx context.Context) error {
	var err error
	if e.upstreamSrv != nil {
		err = e.upstreamSrv.Shutdown(ctx)
	}
	if e.tempDir != "" {
		err = errors.Join(err, os.RemoveAll(e.tempDir))
	}
	return err
}

func ensureSeededGitRepo(repoDir string) (string, error) {
	if _, err := os.Stat(filepath.Join(repoDir, ".git")); errors.Is(err, os.ErrNotExist) {
		initCmd := exec.Command("git", "init", "-q", "-b", "main")
		initCmd.Dir = repoDir
		if out, err := initCmd.CombinedOutput(); err != nil {
			return "", fmt.Errorf("git init: %w (%s)", err, strings.TrimSpace(string(out)))
		}

		commitCmd := exec.Command("git", "-c", "commit.gpgsign=false", "commit", "--allow-empty", "-q", "-m", "Release v2.4.0")
		commitCmd.Dir = repoDir
		commitCmd.Env = append(commitCmd.Environ(),
			"GIT_AUTHOR_NAME=Alice",
			"GIT_AUTHOR_EMAIL=alice@example.com",
			"GIT_AUTHOR_DATE=2026-11-28T12:00:00Z",
			"GIT_COMMITTER_NAME=Alice",
			"GIT_COMMITTER_EMAIL=alice@example.com",
			"GIT_COMMITTER_DATE=2026-11-28T12:00:00Z",
		)
		if out, err := commitCmd.CombinedOutput(); err != nil {
			return "", fmt.Errorf("git commit: %w (%s)", err, strings.TrimSpace(string(out)))
		}
	}
	revCmd := exec.Command("git", "rev-parse", "HEAD")
	revCmd.Dir = repoDir
	out, err := revCmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git rev-parse: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}

func newUpstreamHandler(now time.Time, commitSHA string, privKey ed25519.PrivateKey) http.Handler {
	artifactIDs := []string{"api@v2.4.0", "worker@v2.4.0", "web@v2.4.0"}
	artMap := make(map[string]map[string]any, len(artifactIDs))
	scanMap := make(map[string]map[string]any, len(artifactIDs))
	for _, id := range artifactIDs {
		digest := "sha256:" + id
		sig := base64.StdEncoding.EncodeToString(ed25519.Sign(privKey, []byte(digest)))
		artMap[id] = map[string]any{
			"id":         id,
			"digest":     digest,
			"commit_sha": commitSHA,
			"built_by":   "alice",
			"key_id":     KeyID,
			"signature":  sig,
			"created_at": now.Add(-2 * time.Hour),
		}
		scanMap[digest] = map[string]any{
			"artifact_id": id,
			"findings": map[string]int{
				"critical": 0,
				"high":     1, // allowed in prod ONLY for TrustMaintainer
				"medium":   3,
			},
		}
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/artifacts/", func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(8 * time.Millisecond) // make singleflight coalescing visible in traces
		id, _ := url.PathUnescape(strings.TrimPrefix(r.URL.EscapedPath(), "/v1/artifacts/"))
		art, ok := artMap[id]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(art)
	})
	mux.HandleFunc("GET /v1/scans/", func(w http.ResponseWriter, r *http.Request) {
		digest, _ := url.PathUnescape(strings.TrimPrefix(r.URL.EscapedPath(), "/v1/scans/"))
		scan, ok := scanMap[digest]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(scan)
	})
	mux.HandleFunc("GET /v1/authors/", func(w http.ResponseWriter, r *http.Request) {
		handle, _ := url.PathUnescape(strings.TrimPrefix(r.URL.EscapedPath(), "/v1/authors/"))
		if handle != "alice" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"handle":           "alice",
			"tenure_days":      520,
			"recent_incidents": 0,
			"security_trained": true,
		})
	})
	mux.HandleFunc("GET /v1/users", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("email") != "alice@example.com" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"handle": "alice"})
	})
	mux.HandleFunc("GET /v1/tickets/", func(w http.ResponseWriter, r *http.Request) {
		raw := r.URL.EscapedPath()
		if !strings.HasSuffix(raw, "/route") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		ticket, _ := url.PathUnescape(strings.TrimSuffix(strings.TrimPrefix(raw, "/v1/tickets/"), "/route"))
		if ticket != "REL-9001" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"env": "staging"})
	})
	return mux
}
