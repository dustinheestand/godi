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
	"time"

	"go.uber.org/fx"

	"github.com/dustinheestand/godi/demo/collab/auth"
	"github.com/dustinheestand/godi/demo/collab/clock"
	"github.com/dustinheestand/godi/demo/collab/ledger"
	"github.com/dustinheestand/godi/demo/collab/registry"
	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/demo/gatekeeper"
	"github.com/dustinheestand/godi/scope"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:8080", "TCP address to listen on")
	trace := flag.Bool("trace", true, "log per-request godi DAG memoization and singleflight traces")
	flag.Parse()

	clk := clock.NewSystem()
	reg, led := seedCollaborators(clk.Now().UTC())

	app := fx.New(
		fx.NopLogger,
		fx.Supply(
			reg, led, clk,
			gatekeeper.FreshnessConfig{MaxProdAge: 24 * time.Hour},
			gatekeeper.FreezeWindowConfig{
				Start:  clk.Now().UTC().Add(-1 * time.Hour),
				End:    clk.Now().UTC().Add(3 * time.Hour),
				Reason: "holiday prod freeze",
			},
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
					log.Printf("Endpoints:")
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
					return srv.Shutdown(ctx)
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

// slowStore wraps MemoryStore with a tiny delay so concurrent singleflight
// coalescing is easy to observe in the live DAG trace.
type slowStore struct {
	*registry.MemoryStore
	delay time.Duration
}

func (s *slowStore) GetArtifact(ctx context.Context, id domain.ArtifactID) (domain.ArtifactRecord, error) {
	time.Sleep(s.delay)
	return s.MemoryStore.GetArtifact(ctx, id)
}

func seedCollaborators(now time.Time) (*registry.Registry, *ledger.Ledger) {
	mem := registry.NewMemoryStore()
	mem.PutCommit(domain.CommitRecord{SHA: "deadbeef", AuthorEmail: "alice@example.com"})
	mem.PutEmail("alice@example.com", "alice")
	mem.PutTicketRoute("REL-9001", domain.EnvStaging)
	mem.PutAuthor(domain.AuthorProfile{
		Handle:          "alice",
		TenureDays:      520,
		SecurityTrained: true,
		RecentIncidents: 0,
	})
	for _, id := range []domain.ArtifactID{"api@v2.4.0", "worker@v2.4.0", "web@v2.4.0"} {
		digest := "sha256:" + string(id)
		mem.PutArtifact(domain.ArtifactRecord{
			ID:        id,
			Digest:    digest,
			CommitSHA: "deadbeef",
			BuiltBy:   "alice",
			Signed:    true,
			CreatedAt: now.Add(-2 * time.Hour),
		})
		mem.PutVulnReport(digest, domain.VulnReport{
			ArtifactID: id,
			Critical:   0,
			High:       1, // allowed in prod ONLY for TrustMaintainer
			Medium:     3,
		})
	}
	return &registry.Registry{Store: &slowStore{MemoryStore: mem, delay: 8 * time.Millisecond}},
		&ledger.Ledger{Store: ledger.NewMemoryStore()}
}
