package main

import (
	"context"
	"fmt"
	"log"
	"time"

	"go.uber.org/fx"

	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi-demo/collab/auth"
	"github.com/dustinheestand/godi-demo/collab/clock"
	"github.com/dustinheestand/godi-demo/collab/ledger"
	"github.com/dustinheestand/godi-demo/collab/registry"
	"github.com/dustinheestand/godi-demo/domain"
	"github.com/dustinheestand/godi-demo/gatekeeper"
)

func main() {
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	reg, led, clk := seedCollaborators(now)

	var (
		dryRun        *gatekeeper.DryRunHandler
		promote       *gatekeeper.PromoteHandler
		commitPromote *gatekeeper.CommitPromoteHandler
	)
	app := fx.New(
		fx.NopLogger,
		fx.Supply(
			reg, led, clk,
			gatekeeper.FreshnessConfig{MaxProdAge: 24 * time.Hour},
			gatekeeper.FreezeWindowConfig{
				Start:  now.Add(-1 * time.Hour),
				End:    now.Add(3 * time.Hour),
				Reason: "holiday prod freeze",
			},
		),
		auth.Module(),
		clock.Module(),
		gatekeeper.ServiceModule(),
		fx.Populate(&dryRun, &promote, &commitPromote),
	)
	ctx := context.Background()
	if err := app.Start(ctx); err != nil {
		log.Fatalf("start app: %v", err)
	}
	defer func() { _ = app.Stop(ctx) }()

	releaseCtx := auth.WithCaller(ctx, domain.Caller{Subject: "releng-bot", Team: "release", IsBot: true})
	oncallCtx := auth.WithCaller(ctx, domain.Caller{Subject: "sre-alice", Team: "oncall"})
	artifacts := []domain.ArtifactID{"api@v2.4.0", "worker@v2.4.0", "web@v2.4.0"}

	// RPC 1: DryRunEvaluate (sync AuthorScope + sync Environment; blocked in prod by active freeze window)
	dryResp, err := dryRun.Handle(releaseCtx, domain.DryRunRequest{
		Change:      domain.ChangeSpec{Author: "alice", Artifacts: artifacts},
		TargetTrack: domain.EnvProd,
	})
	if err != nil {
		log.Fatalf("dryRun: %v", err)
	}
	fmt.Printf("DryRunEvaluate  -> allowed=%v env=%s trust=%s blockers=%d ledgerRecords=%d\n",
		dryResp.Decision.Allowed, dryResp.Decision.TargetEnv, dryResp.Decision.InitiatorTrust,
		len(dryResp.Decision.BlockingReasons), len(led.ListPromotions()))

	// RPC 2: PromoteRelease (sync AuthorScope + lazy async Environment routed via ticket REL-9001 -> staging)
	promResp, err := promote.Handle(releaseCtx, domain.PromoteRequest{
		Release: domain.ReleaseEnvelope{
			Metadata: domain.ReleaseMeta{Initiator: "alice", TicketID: "REL-9001"},
			Bundle:   domain.ArtifactBundle{Refs: artifacts},
		},
		Destination: domain.TargetDestination{}, // empty Env -> resolved lazily from ticket routing table
	})
	if err != nil {
		log.Fatalf("promote: %v", err)
	}
	fmt.Printf("PromoteRelease  -> allowed=%v env=%s (ticket-routed) receipt=%s version=%d\n",
		promResp.Decision.Allowed, promResp.Receipt.Env, promResp.Receipt.PromotionID, promResp.Receipt.LedgerVersion)

	// RPC 3: CommitPromote (lazy async AuthorScope + oncall maintainer freeze-window override in prod)
	rec := scope.NewRecorder()
	ciResp, err := commitPromote.Handle(scope.WithTracer(oncallCtx, rec), domain.CommitPromoteRequest{
		CommitSHA: "deadbeef",
		Artifacts: artifacts,
		Env:       domain.EnvProd,
		TicketID:  "CI-9002",
	})
	if err != nil {
		log.Fatalf("commitPromote: %v", err)
	}
	fmt.Printf("CommitPromote   -> allowed=%v env=%s (oncall override) resolvedAuthor=%s receipt=%s version=%d\n\n",
		ciResp.Decision.Allowed, ciResp.Receipt.Env, ciResp.Decision.Initiator, ciResp.Receipt.PromotionID, ciResp.Receipt.LedgerVersion)

	fmt.Println("CommitPromote DAG trace (3 artifacts x 7 policy plugins + lazy async author resolution):")
	fmt.Print(rec.FormatSummary())
}

// slowStore wraps MemoryStore with a tiny delay so concurrent singleflight
// coalescing is easy to observe in the CLI trace.
type slowStore struct {
	*registry.MemoryStore
	delay time.Duration
}

func (s *slowStore) GetArtifact(ctx context.Context, id domain.ArtifactID) (domain.ArtifactRecord, error) {
	time.Sleep(s.delay)
	return s.MemoryStore.GetArtifact(ctx, id)
}

type fixedTime time.Time

func (f fixedTime) Now() time.Time { return time.Time(f) }

func seedCollaborators(now time.Time) (*registry.Registry, *ledger.Ledger, *clock.Clock) {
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
		&ledger.Ledger{Store: ledger.NewMemoryStore()},
		&clock.Clock{Source: fixedTime(now)}
}
