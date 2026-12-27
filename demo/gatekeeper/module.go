package gatekeeper

import (
	"context"
	"regexp"

	"go.uber.org/fx"

	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/scope"
)

// artifactPoliciesGroupTag keeps the fx MultiBinder group tag confined to one
// constant for ProvideArtifactPolicy and test helpers.
const artifactPoliciesGroupTag = `group:"artifact_policies"`

// ProvideArtifactPolicy registers a policy plugin module's produce method into
// the artifact policies MultiBinder group.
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

// DefaultPolicyPlugins registers the built-in policy plugins—including two
// distinct instances of ProvideRegexPolicy—into the MultiBinder group.
func DefaultPolicyPlugins() fx.Option {
	return fx.Options(
		provideSignaturePolicy(),
		provideVulnPolicy(),
		provideFreshnessPolicy(),
		provideFreezeWindowPolicy(),
		provideAuthorRiskPolicy(),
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

// ServiceModule wires the entire data graph ONCE, plus all three HTTP+JSON
// RPC boundaries, handlers, and the net/http router.
func ServiceModule() fx.Option {
	return fx.Options(
		boundaryInputsModule(),
		dryRunBoundaryModule(),
		promoteBoundaryModule(),
		commitPromoteBoundaryModule(),
		provideAuthorProfile(),
		provideAuthorRiskScore(),
		provideAuthorTrust(),
		provideArtifactRecord(),
		provideVulnReport(),
		provideArtifactAssessment(),
		provideGateDecision(),
		provideCommitRecord(),
		provideAuthorByEmail(),
		providePromoteEnv(),
		provideFreezeWindow(),
		providePromotionWriter(),
		provideDryRunHandler(),
		providePromoteHandler(),
		provideCommitPromoteHandler(),
		provideHTTPHandler(),
		DefaultPolicyPlugins(),
	)
}
