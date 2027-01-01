// Command demo runs the Release Gatekeeper HTTP+JSON server wired with Uber fx
// and godi. Start it with `go run .` and send requests with curl or
// `go run ./cmd/client`.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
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
	"github.com/dustinheestand/godi/demo/internal/devfixture"
	"github.com/dustinheestand/godi/demo/wire"
	"github.com/dustinheestand/godi/scope"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:8080", "TCP address to listen on")
	trace := flag.Bool("trace", true, "log per-request godi DAG memoization and singleflight traces")
	stateDir := flag.String("state-dir", "", "directory for freeze.json, keys/, repo/, and promotions.jsonl (default: temp dir)")
	artifactsURL := flag.String("artifacts-url", "", "base URL of external Artifact/Scanner HTTP+JSON service (default: local dev upstream)")
	directoryURL := flag.String("directory-url", "", "base URL of external Directory/Tickets HTTP+JSON service (default: local dev upstream)")
	flag.Parse()

	env, err := devfixture.Bootstrap(*stateDir, *artifactsURL, *directoryURL, time.Now().UTC())
	if err != nil {
		log.Fatalf("bootstrap dev fixture: %v", err)
	}

	keysRoot, err := os.OpenRoot(env.KeysDir)
	if err != nil {
		log.Fatalf("open keys root: %v", err)
	}
	defer keysRoot.Close()

	cfgRoot, err := os.OpenRoot(env.ConfigDir)
	if err != nil {
		log.Fatalf("open config root: %v", err)
	}
	defer cfgRoot.Close()

	app := fx.New(
		fx.NopLogger,
		fx.Supply(
			&http.Client{Timeout: 5 * time.Second},
			artifacts.Config{BaseURL: env.ArtifactsURL},
			directory.Config{BaseURL: env.DirectoryURL},
			gitrepo.Config{RepoDir: env.RepoDir},
			keystore.Config{FS: keysRoot.FS()},
			policyfile.Config{FS: cfgRoot.FS(), FreezePath: policyfile.DefaultFreezePath},
			ledger.Config{Path: env.LedgerPath},
			clock.NowFunc(time.Now),
			gatekeeper.FreshnessConfig{MaxProdAge: 24 * time.Hour},
			gatekeeper.HTTPConfig{MaxBodyBytes: wire.DefaultMaxBodyBytes},
		),
		artifacts.Module(),
		directory.Module(),
		gitrepo.Module(),
		keystore.Module(),
		policyfile.Module(),
		ledger.Module(),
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
					log.Printf("  Artifacts HTTP API : %s", env.ArtifactsURL)
					log.Printf("  Directory HTTP API : %s", env.DirectoryURL)
					log.Printf("  Freeze policy file : %s (edit live!)", filepath.Join(env.ConfigDir, policyfile.DefaultFreezePath))
					log.Printf("  Trusted Ed25519 key: %s", filepath.Join(env.KeysDir, devfixture.KeyID+".pub"))
					log.Printf("  Git repository     : %s (commit %s)", env.RepoDir, env.CommitSHA)
					log.Printf("  JSONL ledger file  : %s", env.LedgerPath)
					log.Printf("Inbound HTTP endpoints: POST /v1/dry-run | POST /v1/releases/{ticket_id}/promote | POST /webhooks/git-tag | POST /v1/deployments/batch-check")
					go func() {
						if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
							log.Printf("http server error: %v", err)
						}
					}()
					return nil
				},
				OnStop: func(ctx context.Context) error {
					log.Printf("shutting down Release Gatekeeper")
					return errors.Join(srv.Shutdown(ctx), env.Shutdown(ctx))
				},
			})
		}),
	)

	app.Run()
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
