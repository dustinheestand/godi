package gatekeeper

import (
	"context"
	"regexp"

	"go.uber.org/fx"

	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/scope"
)

const (
	gatePoliciesGroupTag     = `group:"gate_policies"`
	artifactPoliciesGroupTag = `group:"artifact_policies"`
)

// ProvideGatePolicy registers a request-level policy plugin module's produce
// method into the gate policies MultiBinder group (evaluated once per request
// at GateScope).
func ProvideGatePolicy[M any](
	fn func(M, context.Context, GateScope) (domain.PolicyVerdict, error),
	opts ...scope.Option,
) fx.Option {
	return fx.Provide(
		fx.Annotate(
			scope.Scoped(fn, opts...),
			fx.ResultTags(gatePoliciesGroupTag),
		),
	)
}

// ProvideArtifactPolicy registers a per-artifact policy plugin module's produce
// method into the artifact policies MultiBinder group (fanned out per artifact
// at ArtifactScope).
func ProvideArtifactPolicy[M any](
	fn func(M, context.Context, ArtifactScope) (domain.PolicyVerdict, error),
	opts ...scope.Option,
) fx.Option {
	return fx.Provide(
		fx.Annotate(
			scope.Scoped(fn, opts...),
			fx.ResultTags(artifactPoliciesGroupTag),
		),
	)
}

// DefaultGatePolicies registers the built-in request-level gate policies.
func DefaultGatePolicies() fx.Option {
	return fx.Options(
		provideFreezeWindowPolicy(),
		provideAuthorRiskPolicy(),
		provideAuthorTrustPolicy(),
	)
}

// DefaultArtifactPolicies registers the built-in per-artifact policies—including
// two distinct instances of ProvideRegexPolicy.
func DefaultArtifactPolicies() fx.Option {
	return fx.Options(
		provideSignaturePolicy(),
		provideVulnPolicy(),
		provideFreshnessPolicy(),
		provideBuilderRiskPolicy(),
		ProvideRegexPolicy(RegexPolicyConfig{
			PolicyName: "no-wip-commits",
			Field:      func(a domain.ArtifactRecord) string { return string(a.CommitSHA) },
			Disallow:   regexp.MustCompile(`^wip-`),
			Reason:     "artifacts built from WIP commits cannot be promoted",
		}),
		ProvideRegexPolicy(RegexPolicyConfig{
			PolicyName: "no-dev-artifacts",
			Field:      func(a domain.ArtifactRecord) string { return string(a.ID) },
			Disallow:   regexp.MustCompile(`-dev$`),
			Reason:     "dev-tagged artifacts cannot be promoted",
		}),
	)
}

// DefaultPolicyPlugins registers both request-level gate policies and
// per-artifact policies.
func DefaultPolicyPlugins() fx.Option {
	return fx.Options(
		DefaultGatePolicies(),
		DefaultArtifactPolicies(),
	)
}

// ServiceModule wires the entire data graph ONCE, plus all three HTTP+JSON
// RPC boundaries, handlers, and the net/http router.
func ServiceModule() fx.Option {
	return fx.Options(
		boundaryInputsModule(),
		dryRunWireModule(),
		promoteWireModule(),
		commitPromoteWireModule(),
		batchCheckWireModule(),
		provideAuthorProfile(),
		provideAuthorRiskScore(),
		provideAuthorTrust(),
		provideArtifactRecord(),
		provideSignatureCheck(),
		provideVulnReport(),
		provideArtifactAssessment(),
		provideArtifactAssessments(),
		provideGateDecision(),
		provideDeploymentCheck(),
		provideBatchCheck(),
		provideCommitAuthor(),
		providePromoteEnv(),
		provideFreezeWindow(),
		providePromotionWriter(),
		providePromotionAudit(),
		provideDryRunHandler(),
		providePromoteHandler(),
		provideCommitPromoteHandler(),
		provideBatchCheckHandler(),
		provideHTTPHandler(),
		DefaultPolicyPlugins(),
	)
}
