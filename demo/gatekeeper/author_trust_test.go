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

type authorTrustController struct {
	risk    domain.AuthorRiskScore
	riskErr error
}

func setUpAuthorTrust(t *testing.T, scopeToken AuthorScope) (
	source.Source[AuthorScope, domain.TrustLevel],
	*authorTrustController,
) {
	t.Helper()
	ctrl := &authorTrustController{}
	sut := buildWithFx[source.Source[AuthorScope, domain.TrustLevel]](t,
		provideAuthorTrust(),
		fx.Supply(fakesource.Producing(t, scopeToken, &ctrl.risk, &ctrl.riskErr)),
	)
	return sut, ctrl
}

func TestAuthorTrustSource_derivesTrustLevel(t *testing.T) {
	scopeToken := opaqueAuthorScope{}
	cases := []struct {
		name string
		risk domain.AuthorRiskScore
		want domain.TrustLevel
	}{
		{"maintainer at 0", 0, domain.TrustMaintainer},
		{"trusted at 1", 1, domain.TrustTrusted},
		{"trusted at exact 15 boundary", 15, domain.TrustTrusted},
		{"standard at 16", 16, domain.TrustStandard},
		{"standard at 79", 79, domain.TrustStandard},
		{"untrusted at exact 80 boundary", 80, domain.TrustUntrusted},
		{"untrusted at 100", 100, domain.TrustUntrusted},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sut, ctrl := setUpAuthorTrust(t, scopeToken)
			ctrl.risk = tc.risk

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

func TestAuthorTrustSource_propagatesUpstreamRiskScoreError(t *testing.T) {
	scopeToken := opaqueAuthorScope{}
	sut, ctrl := setUpAuthorTrust(t, scopeToken)
	boom := errors.New("risk score failed")
	ctrl.riskErr = boom

	ctx := scope.Enter(t.Context(), scopeToken)
	if _, err := sut(ctx, scopeToken); !errors.Is(err, boom) {
		t.Fatalf("got err %v, want %v", err, boom)
	}
}
