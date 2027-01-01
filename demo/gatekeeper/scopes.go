// Package gatekeeper implements the Release Gatekeeper service as a scoped,
// one-way data graph using polymorphic scope interfaces (AuthorScope, GateScope)
// and a nested concrete ArtifactScope.
//
// Inbound HTTP/JSON requests are treated as untrusted I/O just like outbound
// collaborator calls: concrete RPC scopes wrap raw wire.InboundRequest
// snapshots directly, and memoized boundary Source modules decode, validate,
// or asynchronously resolve typed domain values on demand.
package gatekeeper

import (
	"context"
	"fmt"
	"strings"

	"go.uber.org/fx"

	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/demo/wire"
	"github.com/dustinheestand/godi/fxscope"
	"github.com/dustinheestand/godi/source"
)

// AuthorScopeMarker is the named empty struct parameter for
// AuthorScope.IsAuthorScope, preventing accidental cross-package satisfaction.
type AuthorScopeMarker struct{}

// AuthorScope is a polymorphic marker interface for any concrete RPC scope that
// can produce a validated domain.AuthorHandle via fxscope.Case[AuthorScope].
//
// Because AuthorScope exposes no data getter methods, the Go compiler prevents
// downstream modules from bypassing injected source.Source[AuthorScope, ...]
// dependencies.
type AuthorScope interface {
	source.Scope
	IsAuthorScope(AuthorScopeMarker)
}

// EnvScopeMarker is the named empty struct parameter for EnvScope.IsEnvScope,
// preventing accidental cross-package satisfaction.
type EnvScopeMarker struct{}

// EnvScope is a polymorphic marker interface for any concrete scope that can
// produce a validated domain.Environment via fxscope.Case[EnvScope].
type EnvScope interface {
	source.Scope
	IsEnvScope(EnvScopeMarker)
}

// GateScopeMarker is the named empty struct parameter for
// GateScope.IsGateScope, preventing accidental cross-package satisfaction.
type GateScopeMarker struct{}

// GateScope composes AuthorScope and EnvScope as a polymorphic marker interface
// for any concrete RPC scope that also produces validated []domain.ArtifactID
// values via fxscope.Case[GateScope].
type GateScope interface {
	AuthorScope
	EnvScope
	IsGateScope(GateScopeMarker)
}

// RequestedEnv distinguishes the optional validated destination.env field on
// PromoteScope from the final domain.Environment resolved by promoteEnvModule.
type RequestedEnv domain.Environment

// DeploymentTarget is a validated (Env, Artifacts) entry inside a batch check.
type DeploymentTarget struct {
	Env       domain.Environment
	Artifacts []domain.ArtifactID
}

// DryRunScope wraps the raw inbound HTTP request for POST /v1/dry-run.
type DryRunScope struct {
	Req wire.InboundRequest
}

func (DryRunScope) ThisIsAScope(source.ScopeMarker) {}
func (DryRunScope) IsAuthorScope(AuthorScopeMarker) {}
func (DryRunScope) IsEnvScope(EnvScopeMarker)       {}
func (DryRunScope) IsGateScope(GateScopeMarker)     {}

// PromoteScope wraps the raw inbound HTTP request for
// POST /v1/releases/{ticket_id}/promote.
type PromoteScope struct {
	Req wire.InboundRequest
}

func (PromoteScope) ThisIsAScope(source.ScopeMarker) {}
func (PromoteScope) IsAuthorScope(AuthorScopeMarker) {}
func (PromoteScope) IsEnvScope(EnvScopeMarker)       {}
func (PromoteScope) IsGateScope(GateScopeMarker)     {}

// CommitPromoteScope wraps the raw inbound HTTP request for
// POST /webhooks/git-tag.
type CommitPromoteScope struct {
	Req wire.InboundRequest
}

func (CommitPromoteScope) ThisIsAScope(source.ScopeMarker) {}
func (CommitPromoteScope) IsAuthorScope(AuthorScopeMarker) {}
func (CommitPromoteScope) IsEnvScope(EnvScopeMarker)       {}
func (CommitPromoteScope) IsGateScope(GateScopeMarker)     {}

// BatchCheckScope wraps the raw inbound HTTP request for
// POST /v1/deployments/batch-check. It implements AuthorScope at the request
// lifetime so AuthorProfile/AuthorRiskScore/AuthorTrust compute once across all
// deployments and artifacts in the batch.
type BatchCheckScope struct {
	Req wire.InboundRequest
}

func (BatchCheckScope) ThisIsAScope(source.ScopeMarker) {}
func (BatchCheckScope) IsAuthorScope(AuthorScopeMarker) {}

// DeploymentScope is a per-deployment sub-scope nested under BatchCheckScope.
// Keeping Author on Parent (request lifetime) and Env on DeploymentScope
// (per-deployment lifetime) preserves singleflight caching at each lifetime.
type DeploymentScope struct {
	Parent    AuthorScope
	Env       domain.Environment
	Artifacts []domain.ArtifactID
}

func (DeploymentScope) ThisIsAScope(source.ScopeMarker) {}
func (DeploymentScope) IsEnvScope(EnvScopeMarker)       {}

// ArtifactEntityScope is a pure comparable entity scope keyed by ArtifactID.
// Entering it once per HTTP request via scope.EnterKeyed[ArtifactEntityScope](ctx)
// lets artifactRecord, signatureCheck, and vulnReport deduplicate by ID across
// multiple deployments while per-deployment policy verdicts remain isolated on
// ArtifactScope.
type ArtifactEntityScope struct {
	ID domain.ArtifactID
}

func (ArtifactEntityScope) ThisIsAScope(source.ScopeMarker) {}

// AuthorEntityScope is a pure comparable entity scope keyed by AuthorHandle.
// Entering it once per HTTP request via scope.EnterKeyed[AuthorEntityScope](ctx)
// lets authorProfile and authorRiskScore deduplicate by handle across roles
// (both the request initiator and ArtifactRecord.BuiltBy across all artifacts
// and deployments).
type AuthorEntityScope struct {
	Handle domain.AuthorHandle
}

func (AuthorEntityScope) ThisIsAScope(source.ScopeMarker) {}

// ArtifactScope is a concrete per-artifact evaluation sub-scope holding
// separate Author, Env, and Entity handles. For release-gate RPCs Author and
// Env both reference GateScope (request lifetime); for batch checks Author
// references BatchCheckScope (request lifetime) while Env references
// DeploymentScope (per-deployment lifetime), and Entity references the
// request-keyed ArtifactEntityScope pool.
type ArtifactScope struct {
	Author AuthorScope
	Env    EnvScope
	Entity ArtifactEntityScope
}

func (ArtifactScope) ThisIsAScope(source.ScopeMarker) {}

// PromotedScope is a post-write scope that can only be constructed after
// RecordPromotionFunc succeeds and returns a domain.PromotionReceipt.
//
// Holding Pre (GateScope) lets post-write Sources reuse immutable pre-write
// caches (AuthorRiskScore, FreezeWindow, and ArtifactRecord via the
// request-keyed ArtifactEntityScope pool) with zero redundant I/O, while
// Receipt supplies committed write metadata and PromotedScope's own fresh
// cache isolates post-write reads (such as post-commit Ledger counts).
type PromotedScope struct {
	Pre     GateScope
	Receipt domain.PromotionReceipt
}

func (PromotedScope) ThisIsAScope(source.ScopeMarker) {}

func boundaryInputsModule() fx.Option {
	return fx.Options(
		fxscope.Dispatch[AuthorScope, domain.AuthorHandle](),
		fxscope.Dispatch[EnvScope, domain.Environment](),
		fxscope.Dispatch[GateScope, []domain.ArtifactID](),
		fx.Provide(
			func() source.Source[ArtifactEntityScope, domain.ArtifactID] {
				return func(_ context.Context, s ArtifactEntityScope) (domain.ArtifactID, error) {
					return s.ID, nil
				}
			},
		),
	)
}

func requireField(field, raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("%w: missing required field %s", domain.ErrInvalidRequest, field)
	}
	return trimmed, nil
}

func parseArtifacts(field string, raw []string) ([]domain.ArtifactID, error) {
	if len(raw) == 0 {
		return nil, fmt.Errorf("%w: %s must contain at least one artifact", domain.ErrInvalidRequest, field)
	}
	out := make([]domain.ArtifactID, len(raw))
	for i, item := range raw {
		trimmed := strings.TrimSpace(item)
		if trimmed == "" {
			return nil, fmt.Errorf("%w: %s[%d] must be non-empty", domain.ErrInvalidRequest, field, i)
		}
		out[i] = domain.ArtifactID(trimmed)
	}
	return out, nil
}
