package gatekeeper

import (
	"errors"
	"regexp"
	"testing"

	"github.com/google/go-cmp/cmp"
	"go.uber.org/fx"

	"github.com/dustinheestand/godi/fakesource"
	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
	"github.com/dustinheestand/godi/demo/domain"
)

type regexPolicyController struct {
	artifact    domain.ArtifactRecord
	artifactErr error
}

func setUpRegexPolicy(t *testing.T, scopeToken ArtifactScope, cfg RegexPolicyConfig) (
	source.Source[ArtifactScope, domain.PolicyVerdict],
	*regexPolicyController,
) {
	t.Helper()
	ctrl := &regexPolicyController{}
	sut := buildPolicyWithFx(t,
		ProvideRegexPolicy(cfg),
		fx.Supply(fakesource.Producing(t, scopeToken.Entity, &ctrl.artifact, &ctrl.artifactErr)),
	)
	return sut, ctrl
}

var wipCommitRegexCfg = RegexPolicyConfig{
	PolicyName: "no-wip-commits",
	Field:      func(a domain.ArtifactRecord) string { return string(a.CommitSHA) },
	Disallow:   regexp.MustCompile(`^wip-`),
	Reason:     "WIP commits disallowed",
}

func TestRegexPolicy_evaluatesVerdict(t *testing.T) {
	scopeToken := ArtifactScope{}
	cases := []struct {
		name      string
		commitSHA domain.CommitSHA
		want      domain.PolicyVerdict
	}{
		{
			name:      "passes when field does not match disallowed pattern",
			commitSHA: "abc1234",
			want: domain.PolicyVerdict{
				Policy: "no-wip-commits",
				Passed: true,
				Reason: "matched no disallowed pattern",
			},
		},
		{
			name:      "blocks when field matches disallowed pattern",
			commitSHA: "wip-1234",
			want: domain.PolicyVerdict{
				Policy: "no-wip-commits",
				Passed: false,
				Reason: "WIP commits disallowed",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sut, ctrl := setUpRegexPolicy(t, scopeToken, wipCommitRegexCfg)
			ctrl.artifact = domain.ArtifactRecord{CommitSHA: tc.commitSHA}

			ctx := scope.Enter(t.Context(), scopeToken)
			got, err := sut(ctx, scopeToken)
			if err != nil {
				t.Fatalf("sut: %v", err)
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Fatalf("PolicyVerdict mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestRegexPolicy_propagatesUpstreamArtifactError(t *testing.T) {
	scopeToken := ArtifactScope{}
	sut, ctrl := setUpRegexPolicy(t, scopeToken, wipCommitRegexCfg)
	boom := errors.New("artifact err")
	ctrl.artifactErr = boom

	ctx := scope.Enter(t.Context(), scopeToken)
	if _, err := sut(ctx, scopeToken); !errors.Is(err, boom) {
		t.Fatalf("got err %v, want %v", err, boom)
	}
}
