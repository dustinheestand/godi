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

type authorTrustController struct {
	profile    domain.AuthorProfile
	profileErr error
}

func setUpAuthorTrust(t *testing.T, scopeToken AuthorScope) (
	source.Source[AuthorScope, domain.TrustLevel],
	*authorTrustController,
) {
	t.Helper()
	ctrl := &authorTrustController{}
	sut := buildWithFx[source.Source[AuthorScope, domain.TrustLevel]](t,
		provideAuthorTrust(),
		fx.Supply(fakesource.Producing(t, scopeToken, &ctrl.profile, &ctrl.profileErr)),
	)
	return sut, ctrl
}

func TestAuthorTrustSource_derivesTrustLevelFromProfile(t *testing.T) {
	scopeToken := opaqueAuthorScope{}
	cases := []struct {
		name    string
		profile domain.AuthorProfile
		want    domain.TrustLevel
	}{
		{"maintainer veteran", domain.AuthorProfile{TenureDays: 500, SecurityTrained: true}, domain.TrustMaintainer},
		{"trusted mid-tenure", domain.AuthorProfile{TenureDays: 200, SecurityTrained: true}, domain.TrustTrusted},
		{"standard new hire", domain.AuthorProfile{TenureDays: 30, SecurityTrained: true}, domain.TrustStandard},
		{"standard untrained veteran", domain.AuthorProfile{TenureDays: 500, SecurityTrained: false}, domain.TrustStandard},
		{"untrusted repeat incidents", domain.AuthorProfile{TenureDays: 30, SecurityTrained: false, RecentIncidents: 2}, domain.TrustUntrusted},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sut, ctrl := setUpAuthorTrust(t, scopeToken)
			ctrl.profile = tc.profile

			ctx := scope.Enter(t.Context(), scopeToken)
			got, err := sut(ctx, scopeToken)
			if err != nil {
				t.Fatalf("sut: %v", err)
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Fatalf("TrustLevel mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestAuthorTrustSource_propagatesUpstreamProfileError(t *testing.T) {
	scopeToken := opaqueAuthorScope{}
	sut, ctrl := setUpAuthorTrust(t, scopeToken)
	boom := errors.New("profile failed")
	ctrl.profileErr = boom

	ctx := scope.Enter(t.Context(), scopeToken)
	if _, err := sut(ctx, scopeToken); !errors.Is(err, boom) {
		t.Fatalf("got err %v, want %v", err, boom)
	}
}
