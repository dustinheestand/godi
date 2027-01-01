package gatekeeper

import (
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"
	"go.uber.org/fx"

	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/fakesource"
	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
)

type authorRiskController struct {
	profile    domain.AuthorProfile
	profileErr error
	author     domain.AuthorHandle
	authorErr  error
}

func setUpAuthorRisk(t *testing.T, entityScope AuthorEntityScope, authorToken AuthorScope) (
	source.Source[AuthorEntityScope, domain.AuthorRiskScore],
	source.Source[AuthorScope, domain.AuthorRiskScore],
	*authorRiskController,
) {
	t.Helper()
	ctrl := &authorRiskController{}
	type out struct {
		fx.In
		Entity    source.Source[AuthorEntityScope, domain.AuthorRiskScore]
		Initiator source.Source[AuthorScope, domain.AuthorRiskScore]
	}
	built := buildWithFx[out](t,
		provideAuthorRiskScore(),
		fx.Supply(
			fakesource.Producing(t, entityScope, &ctrl.profile, &ctrl.profileErr),
			fakesource.Producing(t, authorToken, &ctrl.author, &ctrl.authorErr),
		),
	)
	return built.Entity, built.Initiator, ctrl
}

func TestAuthorRiskScoreSource_computesRiskScore(t *testing.T) {
	entityScope := AuthorEntityScope{Handle: "alice"}
	authorToken := opaqueAuthorScope{}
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
			entitySut, _, ctrl := setUpAuthorRisk(t, entityScope, authorToken)
			ctrl.profile = tc.profile

			ctx := scope.EnterKeyed[AuthorEntityScope](t.Context())
			got, err := entitySut(ctx, entityScope)
			if err != nil {
				t.Fatalf("entitySut: %v", err)
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Fatalf("AuthorRiskScore mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestAuthorRiskScoreSource_propagatesUpstreamProfileError(t *testing.T) {
	entityScope := AuthorEntityScope{Handle: "alice"}
	authorToken := opaqueAuthorScope{}
	entitySut, _, ctrl := setUpAuthorRisk(t, entityScope, authorToken)
	boom := errors.New("profile failed")
	ctrl.profileErr = boom

	ctx := scope.EnterKeyed[AuthorEntityScope](t.Context())
	if _, err := entitySut(ctx, entityScope); !errors.Is(err, boom) {
		t.Fatalf("got err %v, want %v", err, boom)
	}
}

func TestInitiatorRiskScoreSource_bridgesAuthorScopeToAuthorEntityScope(t *testing.T) {
	entityScope := AuthorEntityScope{Handle: "alice"}
	authorToken := opaqueAuthorScope{}
	_, initSut, ctrl := setUpAuthorRisk(t, entityScope, authorToken)
	ctrl.author = "alice"
	ctrl.profile = domain.AuthorProfile{Handle: "alice", TenureDays: 400, SecurityTrained: false, RecentIncidents: 1}

	ctx := scope.EnterKeyed[AuthorEntityScope](t.Context())
	ctx = scope.Enter(ctx, authorToken)
	got, err := initSut(ctx, authorToken)
	if err != nil {
		t.Fatalf("initSut: %v", err)
	}
	if got != 75 {
		t.Fatalf("got %d, want 75", got)
	}
}

func TestInitiatorRiskScoreSource_propagatesAuthorHandleError(t *testing.T) {
	entityScope := AuthorEntityScope{Handle: "alice"}
	authorToken := opaqueAuthorScope{}
	_, initSut, ctrl := setUpAuthorRisk(t, entityScope, authorToken)
	boom := errors.New("author handle failed")
	ctrl.authorErr = boom

	ctx := scope.EnterKeyed[AuthorEntityScope](t.Context())
	ctx = scope.Enter(ctx, authorToken)
	if _, err := initSut(ctx, authorToken); !errors.Is(err, boom) {
		t.Fatalf("got err %v, want %v", err, boom)
	}
}
