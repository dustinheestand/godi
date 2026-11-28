// Package gatekeeper implements the Release Gatekeeper HTTP service,
// concurrent dependency evaluation, release policies, and audit recording.
package conventional

import (
	"context"
	"fmt"
	"time"

	"github.com/dustinheestand/godi/demo/collab/auth"
	"github.com/dustinheestand/godi/demo/collab/clock"
	"github.com/dustinheestand/godi/demo/domain"
)

// Config holds collaborators and settings for constructing a Service.
type Config struct {
	Artifacts        ArtifactCatalog
	Directory        Directory
	GitRepo          CommitLookup
	Keystore         DigestVerifier
	PolicyFile       FreezeWindowReader
	Ledger           PromotionLedger
	Now              clock.NowFunc
	MaxProdAge       time.Duration
	MaxBodyBytes     int64
	GatePolicies     []GatePolicy
	ArtifactPolicies []ArtifactPolicy
}

// PromoteResult holds the gate decision for a promotion request, along with the
// committed Receipt and post-write Audit when the promotion was allowed.
type PromoteResult struct {
	Decision domain.GateDecision
	Receipt  *domain.PromotionReceipt
	Audit    *domain.PromotionAudit
}

// Service coordinates author resolution, artifact loading, policy evaluation,
// and promotion recording across the Release Gatekeeper use cases.
type Service struct {
	authors      *AuthorResolver
	artifacts    *ArtifactLoader
	evaluator    *PolicyEvaluator
	promoter     *Promoter
	ticketRouter TicketRouter
	freezeReader FreezeWindowReader
	now          clock.NowFunc
	maxBodyBytes int64
}

// NewService builds a Service with default policies when none are overridden.
func NewService(cfg Config) *Service {
	authors := NewAuthorResolver(cfg.Directory, cfg.Directory, cfg.GitRepo)
	return &Service{
		authors:      authors,
		artifacts:    NewArtifactLoader(cfg.Artifacts, cfg.Keystore, authors),
		evaluator:    NewPolicyEvaluator(cfg.GatePolicies, cfg.ArtifactPolicies, cfg.MaxProdAge),
		promoter:     NewPromoter(cfg.Ledger, cfg.Now),
		ticketRouter: cfg.Directory,
		freezeReader: cfg.PolicyFile,
		now:          cfg.Now,
		maxBodyBytes: cfg.MaxBodyBytes,
	}
}

// DryRun evaluates release policies without writing to the promotion ledger.
func (s *Service) DryRun(ctx context.Context, req DryRunRequest) (domain.GateDecision, error) {
	eval, err := s.evaluateGate(ctx, gateRequest{
		artifacts: req.Artifacts,
		resolveAuthor: func(ctx context.Context, authors *AuthorScope) (AuthorStanding, error) {
			return authors.ResolveByHandle(ctx, req.Author)
		},
		resolveEnv: func(context.Context) (domain.Environment, error) {
			return req.Env, nil
		},
	})
	if err != nil {
		return domain.GateDecision{}, err
	}
	return eval.decision, nil
}

// Promote evaluates release policies for a ticketed release, commits allowed
// promotions to the ledger, and returns the post-write audit summary.
func (s *Service) Promote(ctx context.Context, req PromoteRequest) (PromoteResult, error) {
	return s.evaluateAndCommit(ctx, gateRequest{
		artifacts: req.Artifacts,
		resolveAuthor: func(ctx context.Context, authors *AuthorScope) (AuthorStanding, error) {
			return authors.ResolveByHandle(ctx, req.Author)
		},
		resolveEnv: func(ctx context.Context) (domain.Environment, error) {
			if req.ExplicitEnv != "" {
				return req.ExplicitEnv, nil
			}
			return s.ticketRouter.LookupTicketEnv(ctx, req.TicketID)
		},
	}, func() (domain.TicketID, error) {
		return req.TicketID, nil
	})
}

// CommitPromote resolves the release author from a git commit, evaluates
// release policies, and commits allowed promotions under the webhook delivery ID.
func (s *Service) CommitPromote(ctx context.Context, req CommitPromoteRequest) (PromoteResult, error) {
	return s.evaluateAndCommit(ctx, gateRequest{
		artifacts: req.Artifacts,
		resolveAuthor: func(ctx context.Context, authors *AuthorScope) (AuthorStanding, error) {
			return authors.ResolveByCommit(ctx, req.CommitSHA)
		},
		resolveEnv: func(context.Context) (domain.Environment, error) {
			return req.Env, nil
		},
	}, func() (domain.TicketID, error) {
		return ParseWebhookDeliveryID(req.DeliveryID)
	})
}

// BatchCheck evaluates per-artifact policies across multiple deployment targets
// while sharing deduplicated author lookups and artifact loading.
func (s *Service) BatchCheck(ctx context.Context, req BatchCheckRequest) (domain.BatchCheckResult, error) {
	caller, err := auth.CallerFromContext(ctx)
	if err != nil {
		return domain.BatchCheckResult{}, err
	}
	now := s.now()

	var (
		standing  AuthorStanding
		snapshots map[domain.ArtifactID]ArtifactSnapshot
	)

	g := newErrGroup(ctx)
	authors := s.authors.NewScope(g.ctx)
	defer authors.Wait()
	artifacts := s.artifacts.withAuthors(authors)

	g.Go(func(ctx context.Context) error {
		st, err := authors.ResolveByHandle(ctx, req.Author)
		if err != nil {
			return err
		}
		standing = st
		return nil
	})
	g.Go(func(ctx context.Context) error {
		loaded, err := artifacts.LoadMany(ctx, collectDeploymentArtifacts(req.Deployments))
		if err != nil {
			return err
		}
		snapshots = loaded
		return nil
	})
	if err := g.Wait(); err != nil {
		return domain.BatchCheckResult{}, err
	}

	return s.evaluator.EvaluateBatch(BatchEvalInput{
		Author:      standing.Handle,
		Trust:       standing.Trust,
		Caller:      caller,
		Now:         now,
		Deployments: req.Deployments,
		Snapshots:   snapshots,
	}), nil
}

type gateRequest struct {
	artifacts     []domain.ArtifactID
	resolveAuthor func(context.Context, *AuthorScope) (AuthorStanding, error)
	resolveEnv    func(context.Context) (domain.Environment, error)
}

type gateEvalResult struct {
	decision  domain.GateDecision
	risk      domain.AuthorRiskScore
	freeze    domain.FreezeWindow
	artifacts []domain.ArtifactRecord
}

func (s *Service) evaluateAndCommit(
	ctx context.Context,
	req gateRequest,
	resolveTicket func() (domain.TicketID, error),
) (PromoteResult, error) {
	eval, err := s.evaluateGate(ctx, req)
	if err != nil {
		return PromoteResult{}, err
	}
	if !eval.decision.Allowed {
		return PromoteResult{Decision: eval.decision}, nil
	}
	ticketID, err := resolveTicket()
	if err != nil {
		return PromoteResult{}, err
	}
	receipt, audit, err := s.promoter.Commit(ctx, PromotionCommitInput{
		Decision:  eval.decision,
		TicketID:  ticketID,
		Risk:      eval.risk,
		Freeze:    eval.freeze,
		Artifacts: eval.artifacts,
	})
	if err != nil {
		return PromoteResult{}, err
	}
	return PromoteResult{
		Decision: eval.decision,
		Receipt:  &receipt,
		Audit:    &audit,
	}, nil
}

func (s *Service) evaluateGate(ctx context.Context, req gateRequest) (gateEvalResult, error) {
	caller, err := auth.CallerFromContext(ctx)
	if err != nil {
		return gateEvalResult{}, err
	}
	now := s.now()

	var (
		standing  AuthorStanding
		env       domain.Environment
		freeze    domain.FreezeWindow
		snapshots map[domain.ArtifactID]ArtifactSnapshot
	)

	g := newErrGroup(ctx)
	authors := s.authors.NewScope(g.ctx)
	defer authors.Wait()
	artifacts := s.artifacts.withAuthors(authors)

	g.Go(func(ctx context.Context) error {
		st, err := req.resolveAuthor(ctx, authors)
		if err != nil {
			return err
		}
		standing = st
		return nil
	})
	g.Go(func(ctx context.Context) error {
		resolved, err := req.resolveEnv(ctx)
		if err != nil {
			return err
		}
		env = resolved
		return nil
	})
	g.Go(func(ctx context.Context) error {
		w, err := s.freezeReader.ReadFreezeWindow(ctx)
		if err != nil {
			return fmt.Errorf("reading freeze window: %w", err)
		}
		freeze = w
		return nil
	})
	g.Go(func(ctx context.Context) error {
		loaded, err := artifacts.LoadMany(ctx, req.artifacts)
		if err != nil {
			return err
		}
		snapshots = loaded
		return nil
	})
	if err := g.Wait(); err != nil {
		return gateEvalResult{}, err
	}

	ordered := make([]ArtifactSnapshot, len(req.artifacts))
	records := make([]domain.ArtifactRecord, len(req.artifacts))
	for i, id := range req.artifacts {
		snap := snapshots[id]
		ordered[i] = snap
		records[i] = snap.Record
	}

	decision := s.evaluator.EvaluateGate(GateEvalInput{
		Author: standing.Handle,
		Risk:   standing.Risk,
		Trust:  standing.Trust,
		Env:    env,
		Freeze: freeze,
		Caller: caller,
		Now:    now,
	}, ordered)

	return gateEvalResult{
		decision:  decision,
		risk:      standing.Risk,
		freeze:    freeze,
		artifacts: records,
	}, nil
}

func collectDeploymentArtifacts(deployments []DeploymentTarget) []domain.ArtifactID {
	var ids []domain.ArtifactID
	for _, dep := range deployments {
		ids = append(ids, dep.Artifacts...)
	}
	return ids
}
