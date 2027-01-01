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
// can produce a validated domain.AuthorHandle via fxscope.ProvideCase[AuthorScope].
//
// Because AuthorScope exposes no data getter methods, the Go compiler prevents
// downstream modules from bypassing injected source.Source[AuthorScope, ...]
// dependencies.
type AuthorScope interface {
	source.Scope
	IsAuthorScope(AuthorScopeMarker)
}

// GateScopeMarker is the named empty struct parameter for
// GateScope.IsGateScope, preventing accidental cross-package satisfaction.
type GateScopeMarker struct{}

// GateScope composes AuthorScope as a polymorphic marker interface for any
// concrete RPC scope that can produce validated domain.Environment and
// []domain.ArtifactID values via fxscope.ProvideCase[GateScope].
type GateScope interface {
	AuthorScope
	IsGateScope(GateScopeMarker)
}

// RequestedEnv distinguishes the optional validated destination.env field on
// PromoteScope from the final domain.Environment resolved by promoteEnvModule.
type RequestedEnv domain.Environment

// DryRunScope wraps the raw inbound HTTP request for POST /v1/dry-run.
type DryRunScope struct {
	Req wire.InboundRequest
}

func (DryRunScope) ThisIsAScope(source.ScopeMarker) {}
func (DryRunScope) IsAuthorScope(AuthorScopeMarker) {}
func (DryRunScope) IsGateScope(GateScopeMarker)     {}

// PromoteScope wraps the raw inbound HTTP request for
// POST /v1/releases/{ticket_id}/promote.
type PromoteScope struct {
	Req wire.InboundRequest
}

func (PromoteScope) ThisIsAScope(source.ScopeMarker) {}
func (PromoteScope) IsAuthorScope(AuthorScopeMarker) {}
func (PromoteScope) IsGateScope(GateScopeMarker)     {}

// CommitPromoteScope wraps the raw inbound HTTP request for
// POST /webhooks/git-tag.
type CommitPromoteScope struct {
	Req wire.InboundRequest
}

func (CommitPromoteScope) ThisIsAScope(source.ScopeMarker) {}
func (CommitPromoteScope) IsAuthorScope(AuthorScopeMarker) {}
func (CommitPromoteScope) IsGateScope(GateScopeMarker)     {}

// ArtifactScope is a concrete per-artifact sub-scope holding Parent directly
// so child modules can invoke GateScope and AuthorScope sources with s.Parent.
type ArtifactScope struct {
	Parent     GateScope
	ArtifactID domain.ArtifactID
}

func (ArtifactScope) ThisIsAScope(source.ScopeMarker) {}

func boundaryInputsModule() fx.Option {
	return fx.Options(
		fxscope.DispatchOnly[AuthorScope, domain.AuthorHandle](),
		fxscope.DispatchOnly[GateScope, domain.Environment](),
		fxscope.DispatchOnly[GateScope, []domain.ArtifactID](),
		fx.Provide(
			func() source.Source[ArtifactScope, domain.ArtifactID] {
				return func(_ context.Context, s ArtifactScope) (domain.ArtifactID, error) {
					return s.ArtifactID, nil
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
