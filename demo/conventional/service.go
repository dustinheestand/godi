// Package conventional implements the exact same Release Gatekeeper service in
// idiomatic, steel-manned conventional Go (explicit Service struct, staged
// concurrent orchestration, and plain policy functions) without godi or fx.
//
// It shares demo/domain, demo/wire, demo/collab/*, and demo/contracttest with
// demo/gatekeeper so both implementations can be compared apples-to-apples
// under identical deduplication, concurrency, and testability invariants.
package conventional

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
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
)

// Config holds collaborators and settings for constructing a Service.
type Config struct {
	Artifacts        *artifacts.Client
	Directory        *directory.Client
	GitRepo          *gitrepo.Client
	Keystore         *keystore.Store
	PolicyFile       *policyfile.Store
	Ledger           *ledger.Ledger
	Now              clock.NowFunc
	MaxProdAge       time.Duration
	MaxBodyBytes     int64
	GatePolicies     []GatePolicy
	ArtifactPolicies []ArtifactPolicy
}

// Service implements the Release Gatekeeper using conventional Go wiring and
// explicit concurrent orchestration.
type Service struct {
	artifacts        *artifacts.Client
	directory        *directory.Client
	gitRepo          *gitrepo.Client
	keystore         *keystore.Store
	policyFile       *policyfile.Store
	ledger           *ledger.Ledger
	now              clock.NowFunc
	maxBodyBytes     int64
	gatePolicies     []GatePolicy
	artifactPolicies []ArtifactPolicy
}

// NewService builds a Service with default policies when none are overridden.
func NewService(cfg Config) *Service {
	gatePolicies := cfg.GatePolicies
	if gatePolicies == nil {
		gatePolicies = DefaultGatePolicies()
	}
	artifactPolicies := cfg.ArtifactPolicies
	if artifactPolicies == nil {
		artifactPolicies = DefaultArtifactPolicies(cfg.MaxProdAge)
	}
	return &Service{
		artifacts:        cfg.Artifacts,
		directory:        cfg.Directory,
		gitRepo:          cfg.GitRepo,
		keystore:         cfg.Keystore,
		policyFile:       cfg.PolicyFile,
		ledger:           cfg.Ledger,
		now:              cfg.Now,
		maxBodyBytes:     cfg.MaxBodyBytes,
		gatePolicies:     gatePolicies,
		artifactPolicies: artifactPolicies,
	}
}

// evaluateInput carries endpoint-specific inputs and lazy resolvers into the
// shared release-gate evaluator.
type evaluateInput struct {
	artifacts     []domain.ArtifactID
	resolveAuthor func(context.Context) (domain.AuthorHandle, error)
	resolveEnv    func(context.Context) (domain.Environment, error)
}

type fetchedArtifact struct {
	record   domain.ArtifactRecord
	sigCheck domain.SignatureCheck
	vulns    domain.VulnReport
}

type gateEvalResult struct {
	decision  domain.GateDecision
	risk      domain.AuthorRiskScore
	freeze    domain.FreezeWindow
	artifacts []domain.ArtifactRecord
}

func (s *Service) evaluateGate(ctx context.Context, in evaluateInput) (gateEvalResult, error) {
	caller, err := extractCaller(ctx)
	if err != nil {
		return gateEvalResult{}, err
	}
	now := s.now()

	var (
		author  domain.AuthorHandle
		risk    domain.AuthorRiskScore
		trust   domain.TrustLevel
		env     domain.Environment
		freeze  domain.FreezeWindow
		fetched = make([]fetchedArtifact, len(in.artifacts))
	)

	// Coordinate all independent I/O branches manually so author/git/directory,
	// ticket-routing, freeze.json, and the per-artifact fan-out run in parallel
	// and execute each lookup at most once.
	g := newErrGroup(ctx)

	g.Go(func(ctx context.Context) error {
		h, err := in.resolveAuthor(ctx)
		if err != nil {
			return err
		}
		profile, err := s.directory.LookupAuthor(ctx, h)
		if err != nil {
			return fmt.Errorf("looking up author %q: %w", h, err)
		}
		author = h
		risk = computeAuthorRiskScore(profile)
		trust = deriveTrustLevel(risk)
		return nil
	})

	g.Go(func(ctx context.Context) error {
		resolved, err := in.resolveEnv(ctx)
		if err != nil {
			return err
		}
		env = resolved
		return nil
	})

	g.Go(func(ctx context.Context) error {
		w, err := s.policyFile.ReadFreezeWindow(ctx)
		if err != nil {
			return fmt.Errorf("reading freeze window: %w", err)
		}
		freeze = w
		return nil
	})

	for i, id := range in.artifacts {
		g.Go(func(ctx context.Context) error {
			fa, err := s.fetchArtifactData(ctx, id)
			if err != nil {
				return err
			}
			fetched[i] = fa
			return nil
		})
	}

	if err := g.Wait(); err != nil {
		return gateEvalResult{}, err
	}

	gateIn := GateEvalInput{
		Author: author,
		Risk:   risk,
		Trust:  trust,
		Env:    env,
		Freeze: freeze,
		Caller: caller,
		Now:    now,
	}
	gateVerdicts := make([]domain.PolicyVerdict, len(s.gatePolicies))
	for i, p := range s.gatePolicies {
		gateVerdicts[i] = p(gateIn)
	}
	slices.SortFunc(gateVerdicts, func(a, b domain.PolicyVerdict) int {
		return cmp.Compare(a.Policy, b.Policy)
	})

	assessments := make([]domain.ArtifactAssessment, len(fetched))
	for i, fa := range fetched {
		assessments[i] = s.assessFetchedArtifact(fa, env, trust, now)
	}

	decision := domain.GateDecision{
		Allowed:        true,
		TargetEnv:      env,
		Initiator:      author,
		InitiatorTrust: trust,
		RequestedBy:    caller,
		GateVerdicts:   gateVerdicts,
		Assessments:    assessments,
	}
	for _, v := range gateVerdicts {
		if !v.Passed {
			decision.Allowed = false
			decision.BlockingReasons = append(decision.BlockingReasons,
				fmt.Sprintf("[%s]: %s", v.Policy, v.Reason))
		}
	}
	for _, a := range assessments {
		if !a.Allowed {
			decision.Allowed = false
			for _, v := range a.Verdicts {
				if !v.Passed {
					decision.BlockingReasons = append(decision.BlockingReasons,
						fmt.Sprintf("%s [%s]: %s", a.ArtifactID, v.Policy, v.Reason))
				}
			}
		}
	}
	records := make([]domain.ArtifactRecord, len(fetched))
	for i, fa := range fetched {
		records[i] = fa.record
	}
	return gateEvalResult{
		decision:  decision,
		risk:      risk,
		freeze:    freeze,
		artifacts: records,
	}, nil
}

func (s *Service) buildPromotionAudit(
	eval gateEvalResult,
	receipt domain.PromotionReceipt,
) domain.PromotionAudit {
	envCount := 0
	for _, p := range s.ledger.ListPromotions() {
		if p.Env == receipt.Env {
			envCount++
		}
	}
	emergencyOverride := receipt.Env == domain.EnvProd &&
		!eval.freeze.Start.IsZero() &&
		!receipt.RecordedAt.Before(eval.freeze.Start) &&
		receipt.RecordedAt.Before(eval.freeze.End)

	artifacts := make([]domain.PromotedArtifactAudit, len(eval.artifacts))
	for i, r := range eval.artifacts {
		artifacts[i] = domain.PromotedArtifactAudit{
			ArtifactID: r.ID,
			Digest:     r.Digest,
			CommitSHA:  r.CommitSHA,
			BuiltBy:    r.BuiltBy,
		}
	}
	return domain.PromotionAudit{
		PromotionID:       receipt.PromotionID,
		LedgerVersion:     receipt.LedgerVersion,
		TicketID:          receipt.TicketID,
		TargetEnv:         receipt.Env,
		Initiator:         receipt.PromotedBy,
		InitiatorRisk:     eval.risk,
		EmergencyOverride: emergencyOverride,
		EnvPromotionCount: envCount,
		Artifacts:         artifacts,
	}
}

type batchDeploymentInput struct {
	env       domain.Environment
	artifacts []domain.ArtifactID
}

// evaluateBatchCheck is a second imperative orchestrator coordinating 3
// lifetimes and cross-deployment artifact deduplication by hand: 1
// request-level LookupAuthor outside the loops, a manually deduplicated
// uniqueIDs map for shared artifacts across deployments, and per-deployment
// policy evaluation.
func (s *Service) evaluateBatchCheck(
	ctx context.Context,
	author domain.AuthorHandle,
	deployments []batchDeploymentInput,
) (domain.BatchCheckResult, error) {
	caller, err := extractCaller(ctx)
	if err != nil {
		return domain.BatchCheckResult{}, err
	}
	now := s.now()

	var uniqueIDs []domain.ArtifactID
	indexByID := make(map[domain.ArtifactID]int)
	for _, dep := range deployments {
		for _, id := range dep.artifacts {
			if _, seen := indexByID[id]; !seen {
				indexByID[id] = len(uniqueIDs)
				uniqueIDs = append(uniqueIDs, id)
			}
		}
	}

	var (
		trust   domain.TrustLevel
		fetched = make([]fetchedArtifact, len(uniqueIDs))
	)

	g := newErrGroup(ctx)
	g.Go(func(ctx context.Context) error {
		profile, err := s.directory.LookupAuthor(ctx, author)
		if err != nil {
			return fmt.Errorf("looking up author %q: %w", author, err)
		}
		trust = deriveTrustLevel(computeAuthorRiskScore(profile))
		return nil
	})

	for i, id := range uniqueIDs {
		g.Go(func(ctx context.Context) error {
			fa, err := s.fetchArtifactData(ctx, id)
			if err != nil {
				return err
			}
			fetched[i] = fa
			return nil
		})
	}

	if err := g.Wait(); err != nil {
		return domain.BatchCheckResult{}, err
	}

	result := domain.BatchCheckResult{
		Allowed:        true,
		Initiator:      author,
		InitiatorTrust: trust,
		RequestedBy:    caller,
		Deployments:    make([]domain.DeploymentCheck, len(deployments)),
	}
	for i, dep := range deployments {
		check := domain.DeploymentCheck{
			TargetEnv:   dep.env,
			Allowed:     true,
			Assessments: make([]domain.ArtifactAssessment, len(dep.artifacts)),
		}
		for j, id := range dep.artifacts {
			fa := fetched[indexByID[id]]
			a := s.assessFetchedArtifact(fa, dep.env, trust, now)
			check.Assessments[j] = a
			if !a.Allowed {
				check.Allowed = false
				result.Allowed = false
				for _, v := range a.Verdicts {
					if !v.Passed {
						check.BlockingReasons = append(check.BlockingReasons,
							fmt.Sprintf("%s [%s]: %s", a.ArtifactID, v.Policy, v.Reason))
					}
				}
			}
		}
		result.Deployments[i] = check
	}
	return result, nil
}

func (s *Service) assessFetchedArtifact(
	fa fetchedArtifact,
	env domain.Environment,
	trust domain.TrustLevel,
	now time.Time,
) domain.ArtifactAssessment {
	artIn := ArtifactEvalInput{
		Artifact: fa.record,
		SigCheck: fa.sigCheck,
		Vulns:    fa.vulns,
		Env:      env,
		Trust:    trust,
		Now:      now,
	}
	verdicts := make([]domain.PolicyVerdict, len(s.artifactPolicies))
	for j, p := range s.artifactPolicies {
		verdicts[j] = p(artIn)
	}
	slices.SortFunc(verdicts, func(a, b domain.PolicyVerdict) int {
		return cmp.Compare(a.Policy, b.Policy)
	})
	allowed := !slices.ContainsFunc(verdicts, func(v domain.PolicyVerdict) bool {
		return !v.Passed
	})
	return domain.ArtifactAssessment{
		ArtifactID: fa.record.ID,
		Digest:     fa.record.Digest,
		Verdicts:   verdicts,
		Allowed:    allowed,
	}
}

func (s *Service) fetchArtifactData(ctx context.Context, id domain.ArtifactID) (fetchedArtifact, error) {
	art, err := s.artifacts.LookupArtifact(ctx, id)
	if err != nil {
		return fetchedArtifact{}, fmt.Errorf("looking up artifact %q: %w", id, err)
	}

	var (
		sig   domain.SignatureCheck
		vulns domain.VulnReport
	)
	g := newErrGroup(ctx)
	g.Go(func(ctx context.Context) error {
		sc, err := s.verifySignature(ctx, art)
		if err != nil {
			return err
		}
		sig = sc
		return nil
	})
	g.Go(func(ctx context.Context) error {
		rep, err := s.artifacts.LookupVulnReport(ctx, art.Digest)
		if err != nil {
			return fmt.Errorf("looking up vuln report for %q: %w", art.Digest, err)
		}
		vulns = rep
		return nil
	})
	if err := g.Wait(); err != nil {
		return fetchedArtifact{}, err
	}
	return fetchedArtifact{record: art, sigCheck: sig, vulns: vulns}, nil
}

func (s *Service) verifySignature(ctx context.Context, art domain.ArtifactRecord) (domain.SignatureCheck, error) {
	if art.KeyID == "" || art.Signature == "" {
		return domain.SignatureCheck{State: domain.SignatureUnsigned}, nil
	}
	valid, err := s.keystore.VerifyDigest(ctx, art.KeyID, art.Digest, art.Signature)
	if err != nil {
		if errors.Is(err, keystore.ErrUnknownKey) {
			return domain.SignatureCheck{KeyID: art.KeyID, State: domain.SignatureUntrustedKey}, nil
		}
		return domain.SignatureCheck{}, fmt.Errorf("verifying signature for %q: %w", art.ID, err)
	}
	if !valid {
		return domain.SignatureCheck{KeyID: art.KeyID, State: domain.SignatureInvalid}, nil
	}
	return domain.SignatureCheck{KeyID: art.KeyID, State: domain.SignatureValid}, nil
}

func computeAuthorRiskScore(p domain.AuthorProfile) domain.AuthorRiskScore {
	score := p.RecentIncidents * 45
	if !p.SecurityTrained {
		score += 30
	}
	switch {
	case p.TenureDays < 90:
		score += 20
	case p.TenureDays < 365:
		score += 10
	}
	if score > 100 {
		score = 100
	}
	return domain.AuthorRiskScore(score)
}

func deriveTrustLevel(risk domain.AuthorRiskScore) domain.TrustLevel {
	switch {
	case risk >= 80:
		return domain.TrustUntrusted
	case risk == 0:
		return domain.TrustMaintainer
	case risk <= 15:
		return domain.TrustTrusted
	default:
		return domain.TrustStandard
	}
}

func extractCaller(ctx context.Context) (domain.Caller, error) {
	return auth.CallerFromContext(ctx)
}

// errGroup is a minimal cancel-on-first-error goroutine group (mirroring
// golang.org/x/sync/errgroup using only the Go standard library).
type errGroup struct {
	ctx     context.Context
	cancel  context.CancelFunc
	wg      sync.WaitGroup
	errOnce sync.Once
	err     error
}

func newErrGroup(ctx context.Context) *errGroup {
	gctx, cancel := context.WithCancel(ctx)
	return &errGroup{ctx: gctx, cancel: cancel}
}

func (g *errGroup) Go(fn func(context.Context) error) {
	g.wg.Go(func() {
		if err := fn(g.ctx); err != nil {
			g.errOnce.Do(func() {
				g.err = err
				g.cancel()
			})
		}
	})
}

func (g *errGroup) Wait() error {
	g.wg.Wait()
	g.cancel()
	return g.err
}
