package gatekeeper

import (
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"
	"go.uber.org/fx"

	"github.com/dustinheestand/godi/fakesource"
	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
	"github.com/dustinheestand/godi-demo/domain"
)

type authorRiskController struct {
	profile    domain.AuthorProfile
	profileErr error
}

func setUpAuthorRisk(t *testing.T, scopeToken AuthorScope) (
	source.Source[AuthorScope, domain.AuthorRiskScore],
	*authorRiskController,
) {
	t.Helper()
	ctrl := &authorRiskController{}
	sut := buildWithFx[source.Source[AuthorScope, domain.AuthorRiskScore]](t,
		provideAuthorRiskScore(),
		fx.Supply(fakesource.Producing(t, scopeToken, &ctrl.profile, &ctrl.profileErr)),
	)
	return sut, ctrl
}

func TestAuthorRiskScoreSource_computesRiskScore(t *testing.T) {
	scopeToken := opaqueAuthorScope{}
	cases := []struct {
		name    string
		profile domain.AuthorProfile
		want    domain.AuthorRiskScore
	}{
		{"0 at exact 365d trained incident-free", domain.AuthorProfile{TenureDays: 365, SecurityTrained: true}, 0},
		{"10 at 364d trained incident-free", domain.AuthorProfile{TenureDays: 364, SecurityTrained: true}, 10},
		{"10 at exact 90d trained incident-free", domain.AuthorProfile{TenureDays: 90, SecurityTrained: true}, 10},
		{"20 at 89d trained incident-free", domain.AuthorProfile{TenureDays: 89, SecurityTrained: true}, 20},
		{"30 when tenured but untrained", domain.AuthorProfile{TenureDays: 500, SecurityTrained: false}, 30},
		{"45 when tenured trained with 1 incident", domain.AuthorProfile{TenureDays: 500, SecurityTrained: true, RecentIncidents: 1}, 45},
		{"75 when tenured untrained with 1 incident", domain.AuthorProfile{TenureDays: 400, SecurityTrained: false, RecentIncidents: 1}, 75},
		{"90 when tenured trained with 2 incidents", domain.AuthorProfile{TenureDays: 800, SecurityTrained: true, RecentIncidents: 2}, 90},
		{"clamps at 100 for severe risk", domain.AuthorProfile{TenureDays: 10, SecurityTrained: false, RecentIncidents: 3}, 100},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sut, ctrl := setUpAuthorRisk(t, scopeToken)
			ctrl.profile = tc.profile

			ctx := scope.Enter(t.Context(), scopeToken)
			got, err := sut(ctx, scopeToken)
			if err != nil {
				t.Fatalf("sut: %v", err)
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Fatalf("AuthorRiskScore mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestAuthorRiskScoreSource_propagatesUpstreamProfileError(t *testing.T) {
	scopeToken := opaqueAuthorScope{}
	sut, ctrl := setUpAuthorRisk(t, scopeToken)
	boom := errors.New("profile failed")
	ctrl.profileErr = boom

	ctx := scope.Enter(t.Context(), scopeToken)
	if _, err := sut(ctx, scopeToken); !errors.Is(err, boom) {
		t.Fatalf("got err %v, want %v", err, boom)
	}
}
