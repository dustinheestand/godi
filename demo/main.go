// Command demo runs the Release Gatekeeper HTTP+JSON server wired with Uber fx
// and godi. Start it with `go run .` and send requests with curl or
// `go run ./cmd/client`.
//
// Outbound I/O is genuinely exercised across four distinct modalities:
//   - HTTP+JSON RPCs (artifacts & directory clients against a live TCP upstream)
//   - Filesystem reads (os.DirFS for live freeze.json + Ed25519 .pub PEM keys)
//   - Subprocess execution (os/exec running real `git show` on a local repo)
//   - Durable append-only JSONL disk writes (promotions.jsonl)
package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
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

	"go.uber.org/fx"

	"github.com/dustinheestand/godi/demo/collab/artifacts"
	"github.com/dustinheestand/godi/demo/collab/auth"
	"github.com/dustinheestand/godi/demo/collab/clock"
	"github.com/dustinheestand/godi/demo/collab/directory"
	"github.com/dustinheestand/godi/demo/collab/gitrepo"
	"github.com/dustinheestand/godi/demo/collab/keystore"
	"github.com/dustinheestand/godi/demo/collab/ledger"
	"github.com/dustinheestand/godi/demo/collab/policyfile"
	"github.com/dustinheestand/godi/demo/gatekeeper"
	"github.com/dustinheestand/godi/scope"
)

const demoKeyID = "releng-2026"

func main() {
	addr := flag.String("addr", "127.0.0.1:8080", "TCP address to listen on")
	trace := flag.Bool("trace", true, "log per-request godi DAG memoization and singleflight traces")
	stateDir := flag.String("state-dir", "", "directory for freeze.json, keys/, repo/, and promotions.jsonl (default: temp dir)")
	artifactsURL := flag.String("artifacts-url", "", "base URL of external Artifact/Scanner HTTP+JSON service (default: local demo upstream)")
	directoryURL := flag.String("directory-url", "", "base URL of external Directory/Tickets HTTP+JSON service (default: local demo upstream)")
	flag.Parse()

	clk := clock.NewSystem()
	now := clk.Now().UTC()

	dir := *stateDir
	if dir == "" {
		var err error
		dir, err = os.MkdirTemp("", "gatekeeper-*")
		if err != nil {
			log.Fatalf("create state dir: %v", err)
		}
	}

	env, err := bootstrapLocalState(dir, now)
	if err != nil {
		log.Fatalf("bootstrap local state: %v", err)
	}

	var upstreamSrv *http.Server
	artBase := *artifactsURL
	dirBase := *directoryURL
	if artBase == "" || dirBase == "" {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			log.Fatalf("listen local upstream: %v", err)
		}
		upstreamURL := "http://" + ln.Addr().String()
		if artBase == "" {
			artBase = upstreamURL
		}
		if dirBase == "" {
			dirBase = upstreamURL
		}
		upstreamSrv = &http.Server{
			Handler:           newLocalUpstreamHandler(now, env.commitSHA, env.privKey),
			ReadHeaderTimeout: 5 * time.Second,
		}
		go func() {
			if err := upstreamSrv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
				log.Printf("local upstream error: %v", err)
			}
		}()
	}

	httpClient := &http.Client{Timeout: 5 * time.Second}
	artClient := &artifacts.Client{BaseURL: artBase, HTTPClient: httpClient}
	dirClient := &directory.Client{BaseURL: dirBase, HTTPClient: httpClient}
	repoClient := &gitrepo.Client{RepoDir: env.repoDir}
	ks := &keystore.Store{FS: os.DirFS(env.keysDir)}
	pf := &policyfile.Store{FS: os.DirFS(env.configDir)}

	fileStore, err := ledger.OpenFileStore(env.ledgerPath)
	if err != nil {
		log.Fatalf("open ledger %s: %v", env.ledgerPath, err)
	}
	led := &ledger.Ledger{Store: fileStore}

	app := fx.New(
		fx.NopLogger,
		fx.Supply(
			artClient, dirClient, repoClient, ks, pf, led, clk,
			gatekeeper.FreshnessConfig{MaxProdAge: 24 * time.Hour},
		),
		auth.Module(),
		clock.Module(),
		gatekeeper.ServiceModule(),
		fx.Invoke(func(lc fx.Lifecycle, handler http.Handler) {
			if *trace {
				handler = withTraceLogging(handler)
			}
			srv := &http.Server{
				Addr:              *addr,
				Handler:           handler,
				ReadHeaderTimeout: 5 * time.Second,
			}
			lc.Append(fx.Hook{
				OnStart: func(_ context.Context) error {
					ln, err := net.Listen("tcp", srv.Addr)
					if err != nil {
						return err
					}
					log.Printf("Release Gatekeeper listening on http://%s", ln.Addr())
					log.Printf("Outbound I/O:")
					log.Printf("  Artifacts HTTP API : %s", artBase)
					log.Printf("  Directory HTTP API : %s", dirBase)
					log.Printf("  Freeze policy file : %s (edit live!)", filepath.Join(env.configDir, policyfile.DefaultFreezePath))
					log.Printf("  Trusted Ed25519 key: %s", filepath.Join(env.keysDir, demoKeyID+".pub"))
					log.Printf("  Git repository     : %s (commit %s)", env.repoDir, env.commitSHA)
					log.Printf("  JSONL ledger file  : %s", env.ledgerPath)
					log.Printf("Inbound HTTP endpoints:")
					log.Printf("  POST /v1/dry-run")
					log.Printf("  POST /v1/releases/{ticket_id}/promote")
					log.Printf("  POST /webhooks/git-tag")
					go func() {
						if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
							log.Printf("http server error: %v", err)
						}
					}()
					return nil
				},
				OnStop: func(ctx context.Context) error {
					log.Printf("shutting down Release Gatekeeper")
					err := srv.Shutdown(ctx)
					if upstreamSrv != nil {
						err = errors.Join(err, upstreamSrv.Shutdown(ctx))
					}
					return err
				},
			})
		}),
	)

	app.Run()
}

type localState struct {
	configDir  string
	keysDir    string
	repoDir    string
	ledgerPath string
	commitSHA  string
	privKey    ed25519.PrivateKey
}

func bootstrapLocalState(root string, now time.Time) (localState, error) {
	configDir := filepath.Join(root, "config")
	keysDir := filepath.Join(root, "keys")
	repoDir := filepath.Join(root, "repo")
	for _, d := range []string{configDir, keysDir, repoDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return localState{}, err
		}
	}

	// 1. Live freeze.json file on disk (only write if not already present so
	//    custom edits survive restarts when -state-dir is reused).
	freezePath := filepath.Join(configDir, policyfile.DefaultFreezePath)
	if _, err := os.Stat(freezePath); errors.Is(err, os.ErrNotExist) {
		freezeJSON, err := json.MarshalIndent(map[string]any{
			"start":  now.Add(-1 * time.Hour),
			"end":    now.Add(3 * time.Hour),
			"reason": "holiday prod freeze",
		}, "", "  ")
		if err != nil {
			return localState{}, err
		}
		if err := os.WriteFile(freezePath, append(freezeJSON, '\n'), 0o644); err != nil {
			return localState{}, err
		}
	}

	// 2. Real Ed25519 keypair + PKIX PEM public key on disk.
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return localState{}, err
	}
	pemBytes, err := keystore.EncodePublicKeyPEM(pub)
	if err != nil {
		return localState{}, err
	}
	if err := os.WriteFile(filepath.Join(keysDir, demoKeyID+".pub"), pemBytes, 0o644); err != nil {
		return localState{}, err
	}

	// 3. Real local git repo with a deterministic commit SHA.
	sha, err := ensureSeededGitRepo(repoDir)
	if err != nil {
		return localState{}, err
	}

	return localState{
		configDir:  configDir,
		keysDir:    keysDir,
		repoDir:    repoDir,
		ledgerPath: filepath.Join(root, "promotions.jsonl"),
		commitSHA:  sha,
		privKey:    priv,
	}, nil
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

// newLocalUpstreamHandler serves realistic upstream HTTP+JSON endpoints for
// both the Artifact/Scanner service and the Directory/Tickets service so the
// demo server executes genuine outbound HTTP+JSON RPCs out of the box.
func newLocalUpstreamHandler(now time.Time, commitSHA string, privKey ed25519.PrivateKey) http.Handler {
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
			"key_id":     demoKeyID,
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

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

func withTraceLogging(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := scope.NewRecorder()
		sr := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(sr, r.WithContext(scope.WithTracer(r.Context(), rec)))

		log.Printf("%s %s -> %d", r.Method, r.URL.Path, sr.status)
		if summary := rec.FormatSummary(); summary != "" {
			fmt.Print(summary)
			fmt.Println()
		}
	})
}
