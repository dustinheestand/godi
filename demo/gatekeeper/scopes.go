// Package gatekeeper implements the Release Gatekeeper service as a scoped,
// one-way data graph using polymorphic scope interfaces (AuthorScope, GateScope)
// and a nested concrete ArtifactScope.
//
// Each configure-time *Module lives in its own file alongside exhaustive unit
// tests using fakesource.Producing / fakesource.ProducingEntries and a local
// testController.
package gatekeeper

import (
	"context"

	"go.uber.org/fx"

	"github.com/dustinheestand/godi/fxscope"
	"github.com/dustinheestand/godi/source"
	"github.com/dustinheestand/godi-demo/domain"
)

// AuthorScope is any scope that can produce an AuthorHandle—either
// synchronously by implementing SyncAuthorScope, or lazily via an async module
// registered with fxscope.ProvideCase[AuthorScope].
//
// IsAuthorScope is an exported marker method (mirroring source.Scope's
// ThisIsAScope) so external packages can define new AuthorScope/GateScope types
// without ArtifactScope accidentally satisfying AuthorScope.
type AuthorScope interface {
	source.Scope
	IsAuthorScope()
}

// SyncAuthorScope is implemented by request scopes that already carry an
// AuthorHandle directly in memory (zero adapter wiring required).
type SyncAuthorScope interface {
	AuthorScope
	AuthorHandle() domain.AuthorHandle
}

// GateScope composes AuthorScope with the additional inputs required by
// release-gate evaluation. Environment may be supplied either synchronously
// (by implementing SyncEnvironmentScope) or lazily via an async module
// registered with fxscope.ProvideCase[GateScope].
type GateScope interface {
	AuthorScope
	ArtifactIDs() []domain.ArtifactID
}

// SyncEnvironmentScope is implemented by gate scopes that already carry their
// target Environment synchronously in memory (zero adapter wiring required).
type SyncEnvironmentScope interface {
	GateScope
	Environment() domain.Environment
}

// RequestedEnv distinguishes the raw optional Destination.Env field on
// PromoteRequest from the resolved domain.Environment consumed by downstream
// policy modules.
type RequestedEnv domain.Environment

// DryRunScope adapts DryRunRequest to SyncAuthorScope and SyncEnvironmentScope.
type DryRunScope struct {
	Req domain.DryRunRequest
}

func (DryRunScope) ThisIsAScope()                       {}
func (DryRunScope) IsAuthorScope()                      {}
func (s DryRunScope) AuthorHandle() domain.AuthorHandle { return s.Req.Change.Author }
func (s DryRunScope) ArtifactIDs() []domain.ArtifactID  { return s.Req.Change.Artifacts }
func (s DryRunScope) Environment() domain.Environment   { return s.Req.TargetTrack }

// PromoteScope adapts PromoteRequest to SyncAuthorScope and GateScope.
// Unlike DryRunScope and CommitPromoteScope, it does NOT implement
// SyncEnvironmentScope—its target Environment is derived lazily by
// promoteEnvModule (returning RequestedEnv when set, or looking up the
// ticket's route in Registry when empty).
type PromoteScope struct {
	Req domain.PromoteRequest
}

func (PromoteScope) ThisIsAScope()                       {}
func (PromoteScope) IsAuthorScope()                      {}
func (s PromoteScope) AuthorHandle() domain.AuthorHandle { return s.Req.Release.Metadata.Initiator }
func (s PromoteScope) ArtifactIDs() []domain.ArtifactID  { return s.Req.Release.Bundle.Refs }

// CommitPromoteScope wraps CommitPromoteRequest. Notice that unlike DryRunScope
// and PromoteScope, it does NOT implement SyncAuthorScope—its AuthorHandle is
// derived lazily through commitRecordModule -> authorByEmailModule.
type CommitPromoteScope struct {
	Req domain.CommitPromoteRequest
}

func (CommitPromoteScope) ThisIsAScope()                      {}
func (CommitPromoteScope) IsAuthorScope()                     {}
func (s CommitPromoteScope) ArtifactIDs() []domain.ArtifactID { return s.Req.Artifacts }
func (s CommitPromoteScope) Environment() domain.Environment  { return s.Req.Env }

// Compile-time interface assertions verify that each concrete scope satisfies
// its intended sync boundary interfaces.
var (
	_ SyncAuthorScope      = DryRunScope{}
	_ SyncEnvironmentScope = DryRunScope{}

	_ SyncAuthorScope = PromoteScope{}
	_ GateScope       = PromoteScope{}

	_ SyncEnvironmentScope = CommitPromoteScope{}
)

// ArtifactScope is a concrete per-artifact sub-scope holding Parent directly
// so child modules can invoke GateScope and AuthorScope sources with s.Parent.
type ArtifactScope struct {
	Parent     GateScope
	ArtifactID domain.ArtifactID
}

func (ArtifactScope) ThisIsAScope() {}

func boundaryInputsModule() fx.Option {
	return fx.Options(
		fxscope.Dispatch[AuthorScope](SyncAuthorScope.AuthorHandle),
		fxscope.Dispatch[GateScope](SyncEnvironmentScope.Environment),
		fx.Provide(
			func() source.Source[GateScope, []domain.ArtifactID] {
				return func(_ context.Context, s GateScope) ([]domain.ArtifactID, error) {
					return s.ArtifactIDs(), nil
				}
			},
			func() source.Source[ArtifactScope, domain.ArtifactID] {
				return func(_ context.Context, s ArtifactScope) (domain.ArtifactID, error) {
					return s.ArtifactID, nil
				}
			},
			func() source.Source[CommitPromoteScope, domain.CommitSHA] {
				return func(_ context.Context, s CommitPromoteScope) (domain.CommitSHA, error) {
					return s.Req.CommitSHA, nil
				}
			},
			func() source.Source[PromoteScope, RequestedEnv] {
				return func(_ context.Context, s PromoteScope) (RequestedEnv, error) {
					return RequestedEnv(s.Req.Destination.Env), nil
				}
			},
			func() source.Source[PromoteScope, domain.TicketID] {
				return func(_ context.Context, s PromoteScope) (domain.TicketID, error) {
					return s.Req.Release.Metadata.TicketID, nil
				}
			},
		),
	)
}
