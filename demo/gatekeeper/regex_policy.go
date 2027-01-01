package gatekeeper

import (
	"context"
	"fmt"
	"regexp"

	"go.uber.org/fx"

	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
)

// RegexPolicyConfig configures one instance of regexPolicyPluginModule.
// Passing per-instance static config into ProvideRegexPolicy lets the same
// module struct be registered multiple times in the MultiBinder group with zero
// fx type collisions.
type RegexPolicyConfig struct {
	PolicyName string
	Field      func(domain.ArtifactRecord) string
	Disallow   *regexp.Regexp
	Reason     string
}

// ProvideRegexPolicy installs a configured instance of regexPolicyPluginModule
// into the artifact policies MultiBinder group.
func ProvideRegexPolicy(cfg RegexPolicyConfig) fx.Option {
	return ProvideArtifactPolicy(
		func(m regexPolicyPluginModule, ctx context.Context, s ArtifactScope) (domain.PolicyVerdict, error) {
			return m.produce(ctx, s, cfg)
		},
		scope.WithName("plugin."+cfg.PolicyName),
	)
}

type regexPolicyPluginModule struct {
	fx.In

	Artifact source.Source[ArtifactEntityScope, domain.ArtifactRecord]
}

func (m regexPolicyPluginModule) produce(ctx context.Context, s ArtifactScope, cfg RegexPolicyConfig) (domain.PolicyVerdict, error) {
	art, err := m.Artifact(ctx, s.Entity)
	if err != nil {
		return domain.PolicyVerdict{}, fmt.Errorf("evaluating %s policy: %w", cfg.PolicyName, err)
	}
	return evaluateRegexPolicy(art, cfg), nil
}

func evaluateRegexPolicy(art domain.ArtifactRecord, cfg RegexPolicyConfig) domain.PolicyVerdict {
	if cfg.Disallow.MatchString(cfg.Field(art)) {
		return domain.PolicyVerdict{
			Policy: cfg.PolicyName,
			Passed: false,
			Reason: cfg.Reason,
		}
	}
	return domain.PolicyVerdict{Policy: cfg.PolicyName, Passed: true, Reason: "matched no disallowed pattern"}
}
