package gatekeeper

import (
	"testing"

	"github.com/google/go-cmp/cmp/cmpopts"
	"go.uber.org/fx"
	"go.uber.org/fx/fxtest"

	"github.com/dustinheestand/godi/source"
	"github.com/dustinheestand/godi-demo/domain"
)

// ignoreVerdicts decouples full-graph integration assertions from the exact list
// of passing MultiBinder plugins while still comparing every field of
// GateDecision, BlockingReasons, PromotionReceipt, and ArtifactAssessment.
var ignoreVerdicts = cmpopts.IgnoreFields(domain.ArtifactAssessment{}, "Verdicts")

// Test scope doubles whose accessor methods PANIC if called directly.
// Passing these to unit tests proves downstream modules read only through
// injected source.Sources and treat scopes strictly as opaque tokens.

type opaqueAuthorScope struct{}

func (opaqueAuthorScope) ThisIsAScope()  {}
func (opaqueAuthorScope) IsAuthorScope() {}
func (opaqueAuthorScope) AuthorHandle() domain.AuthorHandle {
	panic("downstream module bypassed source.Source and called AuthorHandle() directly")
}

type opaqueGateScope struct{}

func (opaqueGateScope) ThisIsAScope()  {}
func (opaqueGateScope) IsAuthorScope() {}
func (opaqueGateScope) AuthorHandle() domain.AuthorHandle {
	panic("downstream module bypassed source.Source and called AuthorHandle() directly")
}
func (opaqueGateScope) ArtifactIDs() []domain.ArtifactID {
	panic("downstream module bypassed source.Source and called ArtifactIDs() directly")
}
func (opaqueGateScope) Environment() domain.Environment {
	panic("downstream module bypassed source.Source and called Environment() directly")
}

// buildWithFx exercises the real fx dependency-injection machinery to construct
// a module's provided Source or handler under test.
func buildWithFx[T any](t *testing.T, opts ...fx.Option) T {
	t.Helper()
	var target T
	app := fxtest.New(t,
		fx.NopLogger,
		fx.Options(opts...),
		fx.Populate(&target),
	)
	app.RequireStart()
	t.Cleanup(app.RequireStop)
	return target
}

// buildPolicyWithFx exercises fx's MultiBinder group wiring to extract the
// single policy Source registered by a policy plugin's fx.Option.
func buildPolicyWithFx(t *testing.T, opts ...fx.Option) source.Source[ArtifactScope, domain.PolicyVerdict] {
	t.Helper()
	type policyGroupIn struct {
		fx.In
		Policies source.Sources[ArtifactScope, domain.PolicyVerdict] `group:"artifact_policies"`
	}
	var policies source.Sources[ArtifactScope, domain.PolicyVerdict]
	app := fxtest.New(t,
		fx.NopLogger,
		fx.Options(opts...),
		fx.Invoke(func(in policyGroupIn) { policies = in.Policies }),
	)
	app.RequireStart()
	t.Cleanup(app.RequireStop)
	if len(policies) != 1 {
		t.Fatalf("expected 1 policy in group, got %d", len(policies))
	}
	return policies[0]
}

// supplyArtifactPolicy supplies a fake policy Source into the artifact policies
// MultiBinder group for testing group consumers via fx.
func supplyArtifactPolicy(p source.Source[ArtifactScope, domain.PolicyVerdict]) fx.Option {
	return fx.Supply(fx.Annotate(p, fx.ResultTags(artifactPoliciesGroupTag)))
}
