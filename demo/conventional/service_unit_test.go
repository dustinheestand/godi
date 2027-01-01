package conventional

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/dustinheestand/godi/demo/collab/artifacts"
	"github.com/dustinheestand/godi/demo/collab/auth"
	"github.com/dustinheestand/godi/demo/collab/directory"
	"github.com/dustinheestand/godi/demo/collab/gitrepo"
	"github.com/dustinheestand/godi/demo/collab/keystore"
	"github.com/dustinheestand/godi/demo/collab/ledger"
	"github.com/dustinheestand/godi/demo/collab/policyfile"
	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/demo/wire"
)

// Compile-time assertions that every production collaborator satisfies its
// narrow gatekeeper interface.
var (
	_ ArtifactCatalog    = (*artifacts.Client)(nil)
	_ Directory          = (*directory.Client)(nil)
	_ CommitLookup       = (*gitrepo.Client)(nil)
	_ DigestVerifier     = (*keystore.Store)(nil)
	_ FreezeWindowReader = (*policyfile.Store)(nil)
	_ PromotionLedger    = (*ledger.Ledger)(nil)
)

type fakeDirectory struct {
	mu           sync.Mutex
	authors      map[domain.AuthorHandle]domain.AuthorProfile
	emails       map[string]domain.AuthorHandle
	ticketRoutes map[domain.TicketID]domain.Environment
	authorCalls  map[domain.AuthorHandle]int
	emailCalls   map[string]int
	ticketCalls  map[domain.TicketID]int
	authorErr    error
	onAuthor     func(ctx context.Context, handle domain.AuthorHandle)
}

func newFakeDirectory() *fakeDirectory {
	return &fakeDirectory{
		authors:      make(map[domain.AuthorHandle]domain.AuthorProfile),
		emails:       make(map[string]domain.AuthorHandle),
		ticketRoutes: make(map[domain.TicketID]domain.Environment),
		authorCalls:  make(map[domain.AuthorHandle]int),
		emailCalls:   make(map[string]int),
		ticketCalls:  make(map[domain.TicketID]int),
	}
}

func (f *fakeDirectory) LookupAuthor(ctx context.Context, handle domain.AuthorHandle) (domain.AuthorProfile, error) {
	f.mu.Lock()
	f.authorCalls[handle]++
	p, ok := f.authors[handle]
	err := f.authorErr
	hook := f.onAuthor
	f.mu.Unlock()
	if hook != nil {
		hook(ctx, handle)
	}
	if err != nil {
		return domain.AuthorProfile{}, err
	}
	if !ok {
		return domain.AuthorProfile{}, domain.ErrNotFound
	}
	return p, nil
}

func (f *fakeDirectory) LookupAuthorByEmail(_ context.Context, email string) (domain.AuthorHandle, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.emailCalls[email]++
	h, ok := f.emails[email]
	if !ok {
		return "", domain.ErrNotFound
	}
	return h, nil
}

func (f *fakeDirectory) LookupTicketEnv(_ context.Context, ticketID domain.TicketID) (domain.Environment, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ticketCalls[ticketID]++
	env, ok := f.ticketRoutes[ticketID]
	if !ok {
		return "", domain.ErrNotFound
	}
	return env, nil
}

type fakeFreezeReader struct {
	mu     sync.Mutex
	window domain.FreezeWindow
	err    error
	calls  int
}

func (f *fakeFreezeReader) ReadFreezeWindow(_ context.Context) (domain.FreezeWindow, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.err != nil {
		return domain.FreezeWindow{}, f.err
	}
	return f.window, nil
}

type unitFixture struct {
	now      time.Time
	catalog  *fakeArtifactCatalog
	dir      *fakeDirectory
	commits  *stubCommitLookup
	verifier *fakeDigestVerifier
	freeze   *fakeFreezeReader
	ledger   *fakePromotionLedger
	svc      *Service
}

func newUnitFixture() *unitFixture {
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	f := &unitFixture{
		now:      now,
		catalog:  newFakeArtifactCatalog(),
		dir:      newFakeDirectory(),
		commits:  &stubCommitLookup{commits: make(map[domain.CommitSHA]domain.CommitRecord)},
		verifier: newFakeDigestVerifier(),
		freeze:   &fakeFreezeReader{},
		ledger:   &fakePromotionLedger{},
	}
	f.verifier.keys["releng"] = true
	f.dir.authors["alice"] = domain.AuthorProfile{Handle: "alice", TenureDays: 500, SecurityTrained: true}
	f.svc = NewService(Config{
		Artifacts:    f.catalog,
		Directory:    f.dir,
		GitRepo:      f.commits,
		Keystore:     f.verifier,
		PolicyFile:   f.freeze,
		Ledger:       f.ledger,
		Now:          func() time.Time { return f.now },
		MaxProdAge:   24 * time.Hour,
		MaxBodyBytes: wire.DefaultMaxBodyBytes,
	})
	return f
}

func (f *unitFixture) seedSigned(ids ...domain.ArtifactID) {
	for _, id := range ids {
		d := "sha256:" + string(id)
		sig := "sig-" + string(id)
		f.catalog.artifacts[id] = domain.ArtifactRecord{
			ID:        id,
			Digest:    d,
			CommitSHA: "abc123",
			BuiltBy:   "alice",
			KeyID:     "releng",
			Signature: sig,
			CreatedAt: f.now.Add(-time.Hour),
		}
		f.catalog.vulns[d] = domain.VulnReport{ArtifactID: id}
		f.verifier.valid["releng:"+d+":"+sig] = true
	}
}

func TestService_DryRun_inMemoryIsolation(t *testing.T) {
	f := newUnitFixture()
	f.seedSigned("api@v1", "web@v1")
	ctx := auth.WithCaller(context.Background(), domain.Caller{Subject: "ci", Team: "platform", IsBot: true})

	// Repeated artifact IDs are deduplicated at fetch time while preserving output order/length.
	decision, err := f.svc.DryRun(ctx, DryRunRequest{
		Author:    "alice",
		Artifacts: []domain.ArtifactID{"api@v1", "web@v1", "api@v1"},
		Env:       domain.EnvProd,
	})
	if err != nil {
		t.Fatalf("DryRun: %v", err)
	}
	if !decision.Allowed || len(decision.Assessments) != 3 {
		t.Fatalf("unexpected decision: %+v", decision)
	}
	if f.dir.authorCalls["alice"] != 1 || f.freeze.calls != 1 {
		t.Fatalf("expected 1 author & 1 freeze lookup, got author=%d freeze=%d", f.dir.authorCalls["alice"], f.freeze.calls)
	}
	if f.catalog.artCalls["api@v1"] != 1 || f.catalog.artCalls["web@v1"] != 1 {
		t.Fatalf("expected deduplicated artifact lookups, got %v", f.catalog.artCalls)
	}
	if len(f.ledger.recorded) != 0 {
		t.Fatalf("expected 0 ledger writes on DryRun, got %d", len(f.ledger.recorded))
	}

	// Unauthenticated context returns ErrUnauthenticated before any collaborator call.
	if _, err := f.svc.DryRun(context.Background(), DryRunRequest{
		Author: "alice", Artifacts: []domain.ArtifactID{"api@v1"}, Env: domain.EnvProd,
	}); !errors.Is(err, auth.ErrUnauthenticated) {
		t.Fatalf("unauthenticated err = %v, want ErrUnauthenticated", err)
	}

	// Collaborator error propagation across author, freeze, and artifact branches.
	f.freeze.err = errors.New("freeze read failed")
	if _, err := f.svc.DryRun(ctx, DryRunRequest{
		Author: "alice", Artifacts: []domain.ArtifactID{"api@v1"}, Env: domain.EnvProd,
	}); err == nil {
		t.Fatal("expected freeze read error")
	}
	f.freeze.err = nil

	f.dir.authorErr = errors.New("directory failed")
	if _, err := f.svc.DryRun(ctx, DryRunRequest{
		Author: "alice", Artifacts: []domain.ArtifactID{"api@v1"}, Env: domain.EnvProd,
	}); err == nil {
		t.Fatal("expected author lookup error")
	}
	f.dir.authorErr = nil

	if _, err := f.svc.DryRun(ctx, DryRunRequest{
		Author: "alice", Artifacts: []domain.ArtifactID{"missing@v1"}, Env: domain.EnvProd,
	}); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("missing artifact err = %v, want ErrNotFound", err)
	}
}

func TestService_Promote_errorPropagation(t *testing.T) {
	ctx := auth.WithCaller(context.Background(), domain.Caller{Subject: "ci", Team: "platform"})

	t.Run("missing ticket route propagates ErrNotFound", func(t *testing.T) {
		f := newUnitFixture()
		f.seedSigned("api@v1")
		if _, err := f.svc.Promote(ctx, PromoteRequest{
			Author: "alice", Artifacts: []domain.ArtifactID{"api@v1"}, TicketID: "REL-MISSING",
		}); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("err = %v, want ErrNotFound", err)
		}
	})

	t.Run("ledger error propagates from Promote", func(t *testing.T) {
		f := newUnitFixture()
		f.seedSigned("api@v1")
		f.ledger.err = ledger.ErrAlreadyPromoted
		if _, err := f.svc.Promote(ctx, PromoteRequest{
			Author: "alice", Artifacts: []domain.ArtifactID{"api@v1"}, TicketID: "REL-DUP", ExplicitEnv: domain.EnvProd,
		}); !errors.Is(err, ledger.ErrAlreadyPromoted) {
			t.Fatalf("err = %v, want ErrAlreadyPromoted", err)
		}
	})
}

func TestService_Promote_explicitAndRoutedEnvAndAuditReuse(t *testing.T) {
	f := newUnitFixture()
	f.seedSigned("api@v1")
	f.dir.ticketRoutes["REL-ROUTE"] = domain.EnvProd
	ctx := auth.WithCaller(context.Background(), domain.Caller{Subject: "releng", Team: "oncall"})

	// Explicit env skips ticket routing.
	res1, err := f.svc.Promote(ctx, PromoteRequest{
		Author: "alice", Artifacts: []domain.ArtifactID{"api@v1"}, TicketID: "REL-EXP", ExplicitEnv: domain.EnvStaging,
	})
	if err != nil {
		t.Fatalf("explicit Promote: %v", err)
	}
	if !res1.Decision.Allowed || res1.Receipt == nil || res1.Audit == nil {
		t.Fatalf("expected committed promotion: %+v", res1)
	}
	if f.dir.ticketCalls["REL-EXP"] != 0 {
		t.Fatalf("expected 0 ticket lookups for explicit env, got %d", f.dir.ticketCalls["REL-EXP"])
	}

	// Omitted env routes lazily once, commits during freeze override, and builds audit without extra upstream calls.
	f.freeze.window = domain.FreezeWindow{Start: f.now.Add(-time.Hour), End: f.now.Add(time.Hour), Reason: "freeze"}
	res2, err := f.svc.Promote(ctx, PromoteRequest{
		Author: "alice", Artifacts: []domain.ArtifactID{"api@v1"}, TicketID: "REL-ROUTE",
	})
	if err != nil {
		t.Fatalf("routed Promote: %v", err)
	}
	if f.dir.ticketCalls["REL-ROUTE"] != 1 {
		t.Fatalf("expected 1 ticket lookup, got %d", f.dir.ticketCalls["REL-ROUTE"])
	}
	if !res2.Audit.EmergencyOverride || res2.Audit.EnvPromotionCount != 1 {
		t.Fatalf("unexpected audit: %+v", res2.Audit)
	}
	if f.dir.authorCalls["alice"] != 2 || f.freeze.calls != 2 || f.catalog.artCalls["api@v1"] != 2 {
		t.Fatalf("expected no extra post-write lookups: author=%d freeze=%d art=%d",
			f.dir.authorCalls["alice"], f.freeze.calls, f.catalog.artCalls["api@v1"])
	}

	// Blocked promotion skips ledger commit completely.
	nonOncall := auth.WithCaller(context.Background(), domain.Caller{Subject: "ci", Team: "platform"})
	blocked, err := f.svc.Promote(nonOncall, PromoteRequest{
		Author: "alice", Artifacts: []domain.ArtifactID{"api@v1"}, TicketID: "REL-BLK", ExplicitEnv: domain.EnvProd,
	})
	if err != nil {
		t.Fatalf("blocked Promote: %v", err)
	}
	if blocked.Decision.Allowed || blocked.Receipt != nil || blocked.Audit != nil {
		t.Fatalf("expected blocked result with nil Receipt/Audit: %+v", blocked)
	}
	if len(f.ledger.recorded) != 2 {
		t.Fatalf("expected no ledger write when blocked, got %d total writes", len(f.ledger.recorded))
	}
}

func TestService_CommitPromote_parallelBranchesAndLazyDeliveryID(t *testing.T) {
	f := newUnitFixture()
	f.commits.commits["sha-1"] = domain.CommitRecord{SHA: "sha-1", AuthorEmail: "alice@example.com"}
	f.dir.emails["alice@example.com"] = "alice"
	f.seedSigned("api@v1")

	// Rendezvous proves author resolution and artifact loading execute concurrently.
	authorEntered := make(chan struct{})
	artifactEntered := make(chan struct{})
	f.dir.onAuthor = func(ctx context.Context, _ domain.AuthorHandle) {
		close(authorEntered)
		select {
		case <-artifactEntered:
		case <-ctx.Done():
		}
	}
	f.catalog.onLookupArt = func(ctx context.Context, _ domain.ArtifactID) {
		close(artifactEntered)
		select {
		case <-authorEntered:
		case <-ctx.Done():
		}
	}

	ctx, cancel := context.WithTimeout(auth.WithCaller(context.Background(), domain.Caller{Subject: "webhook", Team: "ci"}), 2*time.Second)
	defer cancel()

	res, err := f.svc.CommitPromote(ctx, CommitPromoteRequest{
		CommitSHA:  "sha-1",
		Artifacts:  []domain.ArtifactID{"api@v1"},
		Env:        domain.EnvProd,
		DeliveryID: "CI-77",
	})
	if err != nil {
		t.Fatalf("CommitPromote: %v", err)
	}
	if !res.Decision.Allowed || res.Receipt == nil || res.Receipt.TicketID != "CI-77" {
		t.Fatalf("unexpected result: %+v", res)
	}

	// Clear hooks for subsequent deterministic checks.
	f.dir.onAuthor = nil
	f.catalog.onLookupArt = nil

	// Allowed webhook with missing DeliveryID fails with ErrInvalidRequest and skips ledger commit.
	if _, err := f.svc.CommitPromote(ctx, CommitPromoteRequest{
		CommitSHA: "sha-1",
		Artifacts: []domain.ArtifactID{"api@v1"},
		Env:       domain.EnvProd,
	}); !errors.Is(err, domain.ErrInvalidRequest) {
		t.Fatalf("missing delivery ID err = %v, want ErrInvalidRequest", err)
	}
	if len(f.ledger.recorded) != 1 {
		t.Fatalf("expected no ledger write when delivery ID missing, got %d", len(f.ledger.recorded))
	}

	// Blocked webhook succeeds with Allowed=false even when DeliveryID is empty.
	f.freeze.window = domain.FreezeWindow{Start: f.now.Add(-time.Hour), End: f.now.Add(time.Hour)}
	blocked, err := f.svc.CommitPromote(ctx, CommitPromoteRequest{
		CommitSHA: "sha-1",
		Artifacts: []domain.ArtifactID{"api@v1"},
		Env:       domain.EnvProd,
	})
	if err != nil {
		t.Fatalf("blocked CommitPromote: %v", err)
	}
	if blocked.Decision.Allowed || blocked.Receipt != nil {
		t.Fatalf("expected blocked webhook result: %+v", blocked)
	}
}

func TestService_BatchCheck_skipsFreezeAndDeduplicatesAcrossDeployments(t *testing.T) {
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	cat := newFakeArtifactCatalog()
	dir := newFakeDirectory()
	ver := newFakeDigestVerifier()
	dir.authors["alice"] = domain.AuthorProfile{Handle: "alice", TenureDays: 500, SecurityTrained: true}
	ver.keys["releng"] = true
	cat.artifacts["api@v1"] = domain.ArtifactRecord{
		ID: "api@v1", Digest: "sha256:api", CommitSHA: "abc", KeyID: "releng", Signature: "sig", CreatedAt: now.Add(-time.Hour),
	}
	cat.vulns["sha256:api"] = domain.VulnReport{ArtifactID: "api@v1"}
	ver.valid["releng:sha256:api:sig"] = true
	cat.artifacts["canary@v1"] = domain.ArtifactRecord{
		ID: "canary@v1", Digest: "sha256:canary", CommitSHA: "def", CreatedAt: now.Add(-time.Hour),
	}
	cat.vulns["sha256:canary"] = domain.VulnReport{ArtifactID: "canary@v1"}

	// Notice PolicyFile, GitRepo, and Ledger are intentionally nil to prove BatchCheck does not depend on them.
	svc := NewService(Config{
		Artifacts:  cat,
		Directory:  dir,
		Keystore:   ver,
		Now:        func() time.Time { return now },
		MaxProdAge: 24 * time.Hour,
	})

	ctx := auth.WithCaller(context.Background(), domain.Caller{Subject: "dashboard", Team: "platform"})
	got, err := svc.BatchCheck(ctx, BatchCheckRequest{
		Author: "alice",
		Deployments: []DeploymentTarget{
			{Env: domain.EnvStaging, Artifacts: []domain.ArtifactID{"api@v1", "canary@v1"}},
			{Env: domain.EnvProd, Artifacts: []domain.ArtifactID{"api@v1", "canary@v1"}},
		},
	})
	if err != nil {
		t.Fatalf("BatchCheck: %v", err)
	}
	if got.Allowed || !got.Deployments[0].Allowed || got.Deployments[1].Allowed {
		t.Fatalf("unexpected batch result: %+v", got)
	}
	if diff := cmp.Diff([]string{"canary@v1 [signature]: prod requires signed artifacts"}, got.Deployments[1].BlockingReasons); diff != "" {
		t.Fatalf("prod blockers mismatch (-want +got):\n%s", diff)
	}
	if dir.authorCalls["alice"] != 1 {
		t.Fatalf("expected 1 author lookup, got %d", dir.authorCalls["alice"])
	}
	if cat.artCalls["api@v1"] != 1 || cat.artCalls["canary@v1"] != 1 {
		t.Fatalf("expected 1 lookup per unique artifact, got %v", cat.artCalls)
	}
	if cat.vulnCalls["sha256:api"] != 1 || cat.vulnCalls["sha256:canary"] != 1 {
		t.Fatalf("expected 1 vuln lookup per unique digest, got %v", cat.vulnCalls)
	}
	if ver.calls != 1 {
		t.Fatalf("expected 1 signature verify total, got %d", ver.calls)
	}

	// Unauthenticated, author error, and artifact error propagation.
	if _, err := svc.BatchCheck(context.Background(), BatchCheckRequest{
		Author:      "alice",
		Deployments: []DeploymentTarget{{Env: domain.EnvDev, Artifacts: []domain.ArtifactID{"api@v1"}}},
	}); !errors.Is(err, auth.ErrUnauthenticated) {
		t.Fatalf("unauthenticated err = %v, want ErrUnauthenticated", err)
	}
	dir.authorErr = errors.New("dir down")
	if _, err := svc.BatchCheck(ctx, BatchCheckRequest{
		Author:      "alice",
		Deployments: []DeploymentTarget{{Env: domain.EnvDev, Artifacts: []domain.ArtifactID{"api@v1"}}},
	}); err == nil {
		t.Fatal("expected author lookup error")
	}
	dir.authorErr = nil
	if _, err := svc.BatchCheck(ctx, BatchCheckRequest{
		Author:      "alice",
		Deployments: []DeploymentTarget{{Env: domain.EnvDev, Artifacts: []domain.ArtifactID{"missing@v1"}}},
	}); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("missing artifact err = %v, want ErrNotFound", err)
	}
}

func TestService_ArtifactBuilderRisk_acrossAllUseCases(t *testing.T) {
	f := newUnitFixture()
	f.dir.authors["carol"] = domain.AuthorProfile{Handle: "carol", TenureDays: 500, SecurityTrained: true, RecentIncidents: 1} // risk 45
	f.dir.authors["dave"] = domain.AuthorProfile{Handle: "dave", TenureDays: 30, SecurityTrained: false, RecentIncidents: 0}   // risk 50
	f.dir.authors["bob"] = domain.AuthorProfile{Handle: "bob", TenureDays: 400, SecurityTrained: false, RecentIncidents: 1}    // risk 75
	f.commits.commits["sha-alice"] = domain.CommitRecord{SHA: "sha-alice", AuthorEmail: "alice@example.com"}
	f.dir.emails["alice@example.com"] = "alice"
	f.dir.ticketRoutes["REL-PROD"] = domain.EnvProd

	seedWithBuilder := func(id domain.ArtifactID, builder domain.AuthorHandle) {
		f.seedSigned(id)
		art := f.catalog.artifacts[id]
		art.BuiltBy = builder
		f.catalog.artifacts[id] = art
	}
	seedWithBuilder("safe@v1", "carol")
	seedWithBuilder("borderline@v1", "dave")
	seedWithBuilder("risky1@v1", "bob")
	seedWithBuilder("risky2@v1", "bob")
	seedWithBuilder("ghost@v1", "missing-builder")

	ctx := auth.WithCaller(context.Background(), domain.Caller{Subject: "sre", Team: "oncall"})

	// 1. DryRun: builder risk 45 passes prod; risk 50 and 75 block prod; duplicate builder looked up once.
	if dec, err := f.svc.DryRun(ctx, DryRunRequest{
		Author: "alice", Artifacts: []domain.ArtifactID{"safe@v1"}, Env: domain.EnvProd,
	}); err != nil || !dec.Allowed {
		t.Fatalf("DryRun safe builder = (%+v, %v), want allowed", dec, err)
	}
	dec, err := f.svc.DryRun(ctx, DryRunRequest{
		Author: "alice", Artifacts: []domain.ArtifactID{"safe@v1", "borderline@v1", "risky1@v1", "risky2@v1"}, Env: domain.EnvProd,
	})
	if err != nil {
		t.Fatalf("DryRun risky builders: %v", err)
	}
	if dec.Allowed || !dec.Assessments[0].Allowed || dec.Assessments[1].Allowed || dec.Assessments[2].Allowed || dec.Assessments[3].Allowed {
		t.Fatalf("unexpected DryRun assessments: %+v", dec)
	}
	wantReasons := []string{
		`borderline@v1 [artifact-builder-risk]: artifact builder "dave" risk score 50 meets or exceeds prod limit 50`,
		`risky1@v1 [artifact-builder-risk]: artifact builder "bob" risk score 75 meets or exceeds prod limit 50`,
		`risky2@v1 [artifact-builder-risk]: artifact builder "bob" risk score 75 meets or exceeds prod limit 50`,
	}
	if diff := cmp.Diff(wantReasons, dec.BlockingReasons); diff != "" {
		t.Fatalf("DryRun blockers mismatch (-want +got):\n%s", diff)
	}
	if f.dir.authorCalls["bob"] != 1 {
		t.Fatalf("expected 1 deduplicated bob lookup across 2 risky artifacts, got %d", f.dir.authorCalls["bob"])
	}

	// Staging allows high-risk builder.
	if stagingDec, err := f.svc.DryRun(ctx, DryRunRequest{
		Author: "alice", Artifacts: []domain.ArtifactID{"risky1@v1"}, Env: domain.EnvStaging,
	}); err != nil || !stagingDec.Allowed {
		t.Fatalf("DryRun staging risky builder = (%+v, %v), want allowed", stagingDec, err)
	}

	// 2. Promote: blocks prod (via ticket route) with 0 ledger writes; allows staging.
	promBlk, err := f.svc.Promote(ctx, PromoteRequest{
		Author: "alice", Artifacts: []domain.ArtifactID{"risky1@v1"}, TicketID: "REL-PROD",
	})
	if err != nil {
		t.Fatalf("Promote risky builder: %v", err)
	}
	if promBlk.Decision.Allowed || promBlk.Receipt != nil || promBlk.Audit != nil || len(f.ledger.recorded) != 0 {
		t.Fatalf("expected blocked Promote with no ledger write: %+v (writes=%d)", promBlk, len(f.ledger.recorded))
	}

	// 3. CommitPromote (git-tag): blocks prod with 0 ledger writes even without DeliveryID.
	whBlk, err := f.svc.CommitPromote(ctx, CommitPromoteRequest{
		CommitSHA: "sha-alice", Artifacts: []domain.ArtifactID{"borderline@v1"}, Env: domain.EnvProd,
	})
	if err != nil {
		t.Fatalf("CommitPromote risky builder: %v", err)
	}
	if whBlk.Decision.Allowed || whBlk.Receipt != nil || len(f.ledger.recorded) != 0 {
		t.Fatalf("expected blocked CommitPromote: %+v (writes=%d)", whBlk, len(f.ledger.recorded))
	}

	// 4. BatchCheck: allows dev/staging, blocks prod, deduplicates builder lookup across deployments.
	bobBefore := f.dir.authorCalls["bob"]
	aliceBefore := f.dir.authorCalls["alice"]
	batch, err := f.svc.BatchCheck(ctx, BatchCheckRequest{
		Author: "alice",
		Deployments: []DeploymentTarget{
			{Env: domain.EnvDev, Artifacts: []domain.ArtifactID{"safe@v1", "risky1@v1"}},
			{Env: domain.EnvStaging, Artifacts: []domain.ArtifactID{"safe@v1", "risky1@v1"}},
			{Env: domain.EnvProd, Artifacts: []domain.ArtifactID{"safe@v1", "risky1@v1"}},
		},
	})
	if err != nil {
		t.Fatalf("BatchCheck: %v", err)
	}
	if batch.Allowed || !batch.Deployments[0].Allowed || !batch.Deployments[1].Allowed || batch.Deployments[2].Allowed {
		t.Fatalf("unexpected BatchCheck allowed flags: %+v", batch)
	}
	wantProdBlockers := []string{
		`risky1@v1 [artifact-builder-risk]: artifact builder "bob" risk score 75 meets or exceeds prod limit 50`,
	}
	if diff := cmp.Diff(wantProdBlockers, batch.Deployments[2].BlockingReasons); diff != "" {
		t.Fatalf("BatchCheck prod blockers mismatch (-want +got):\n%s", diff)
	}
	if f.dir.authorCalls["bob"]-bobBefore != 1 || f.dir.authorCalls["alice"]-aliceBefore != 1 {
		t.Fatalf("expected 1 lookup each for bob & alice in batch-check, got bob=%d alice=%d",
			f.dir.authorCalls["bob"]-bobBefore, f.dir.authorCalls["alice"]-aliceBefore)
	}

	// 5. Missing builder in Directory propagates ErrNotFound across all 4 use cases.
	if _, err := f.svc.DryRun(ctx, DryRunRequest{
		Author: "alice", Artifacts: []domain.ArtifactID{"ghost@v1"}, Env: domain.EnvProd,
	}); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("DryRun missing builder err = %v, want ErrNotFound", err)
	}
	if _, err := f.svc.Promote(ctx, PromoteRequest{
		Author: "alice", Artifacts: []domain.ArtifactID{"ghost@v1"}, TicketID: "REL-1", ExplicitEnv: domain.EnvProd,
	}); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("Promote missing builder err = %v, want ErrNotFound", err)
	}
	if _, err := f.svc.CommitPromote(ctx, CommitPromoteRequest{
		CommitSHA: "sha-alice", Artifacts: []domain.ArtifactID{"ghost@v1"}, Env: domain.EnvProd, DeliveryID: "CI-1",
	}); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("CommitPromote missing builder err = %v, want ErrNotFound", err)
	}
	if _, err := f.svc.BatchCheck(ctx, BatchCheckRequest{
		Author: "alice", Deployments: []DeploymentTarget{{Env: domain.EnvProd, Artifacts: []domain.ArtifactID{"ghost@v1"}}},
	}); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("BatchCheck missing builder err = %v, want ErrNotFound", err)
	}
}
