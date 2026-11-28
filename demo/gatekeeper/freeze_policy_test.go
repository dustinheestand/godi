package gatekeeper

import (
	"errors"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"go.uber.org/fx"

	"github.com/dustinheestand/godi/demo/domain"
	"github.com/dustinheestand/godi/fakesource"
	"github.com/dustinheestand/godi/scope"
	"github.com/dustinheestand/godi/source"
)

type freezePolicyController struct {
	env       domain.Environment
	envErr    error
	trust     domain.TrustLevel
	trustErr  error
	freeze    domain.FreezeWindow
	freezeErr error
	caller    domain.Caller
	callerErr error
	now       time.Time
	nowErr    error
}

func setUpFreezePolicy(t *testing.T, scopeToken GateScope) (
	source.Source[GateScope, domain.PolicyVerdict],
	*freezePolicyController,
) {
	t.Helper()
	ctrl := &freezePolicyController{}
	sut := buildGatePolicyWithFx(t,
		provideFreezeWindowPolicy(),
		fx.Supply(
			fakesource.Producing[EnvScope](t, scopeToken, &ctrl.env, &ctrl.envErr),
			fakesource.Producing[AuthorScope](t, scopeToken, &ctrl.trust, &ctrl.trustErr),
			fakesource.Producing(t, scopeToken, &ctrl.freeze, &ctrl.freezeErr),
			fakesource.Ambient(t, &ctrl.caller, &ctrl.callerErr),
			fakesource.Ambient(t, &ctrl.now, &ctrl.nowErr),
		),
	)
	return sut, ctrl
}

func TestFreezeWindowPolicy_windowDefaults(t *testing.T) {
	scopeToken := opaqueGateScope{}
	start := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	end := start.Add(6 * time.Hour)

	cases := []struct {
		name   string
		window domain.FreezeWindow
		want   domain.PolicyVerdict
	}{
		{
			name:   "zero-valued window disables freeze",
			window: domain.FreezeWindow{},
			want:   domain.PolicyVerdict{Policy: "freeze-window", Passed: true, Reason: "no active prod freeze"},
		},
		{
			name:   "empty reason falls back to default message",
			window: domain.FreezeWindow{Start: start, End: end},
			want: domain.PolicyVerdict{
				Policy: "freeze-window",
				Passed: false,
				Reason: "production freeze active (requires maintainer trust and oncall caller, got standard/eng)",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sut, ctrl := setUpFreezePolicy(t, scopeToken)
			ctrl.env = domain.EnvProd
			ctrl.freeze = tc.window
			ctrl.now = start.Add(time.Hour)
			ctrl.trust = domain.TrustStandard
			ctrl.caller = domain.Caller{Subject: "bot", Team: "eng"}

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

func TestFreezeWindowPolicy_timeWindowAndEnvironment(t *testing.T) {
	scopeToken := opaqueGateScope{}
	start := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	end := start.Add(6 * time.Hour)
	window := domain.FreezeWindow{Start: start, End: end, Reason: "holiday freeze"}

	cases := []struct {
		name string
		env  domain.Environment
		now  time.Time
		want domain.PolicyVerdict
	}{
		{
			name: "passes before freeze start",
			env:  domain.EnvProd,
			now:  start.Add(-time.Second),
			want: domain.PolicyVerdict{Policy: "freeze-window", Passed: true, Reason: "no active prod freeze"},
		},
		{
			name: "blocks at exact freeze start",
			env:  domain.EnvProd,
			now:  start,
			want: domain.PolicyVerdict{
				Policy: "freeze-window",
				Passed: false,
				Reason: "holiday freeze (requires maintainer trust and oncall caller, got standard/platform)",
			},
		},
		{
			name: "blocks inside freeze window",
			env:  domain.EnvProd,
			now:  start.Add(time.Hour),
			want: domain.PolicyVerdict{
				Policy: "freeze-window",
				Passed: false,
				Reason: "holiday freeze (requires maintainer trust and oncall caller, got standard/platform)",
			},
		},
		{
			name: "passes at exact freeze end",
			env:  domain.EnvProd,
			now:  end,
			want: domain.PolicyVerdict{Policy: "freeze-window", Passed: true, Reason: "no active prod freeze"},
		},
		{
			name: "allows staging during prod freeze",
			env:  domain.EnvStaging,
			now:  start.Add(time.Hour),
			want: domain.PolicyVerdict{Policy: "freeze-window", Passed: true, Reason: "no active prod freeze"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sut, ctrl := setUpFreezePolicy(t, scopeToken)
			ctrl.env = tc.env
			ctrl.freeze = window
			ctrl.now = tc.now
			ctrl.trust = domain.TrustStandard
			ctrl.caller = domain.Caller{Subject: "bot", Team: "platform"}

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

func TestFreezeWindowPolicy_overrideRequiresMaintainerAndOncall(t *testing.T) {
	scopeToken := opaqueGateScope{}
	start := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	end := start.Add(6 * time.Hour)
	window := domain.FreezeWindow{Start: start, End: end, Reason: "holiday freeze"}

	cases := []struct {
		name  string
		trust domain.TrustLevel
		team  string
		want  domain.PolicyVerdict
	}{
		{
			name:  "blocks oncall trusted (non-maintainer)",
			trust: domain.TrustTrusted,
			team:  "oncall",
			want: domain.PolicyVerdict{
				Policy: "freeze-window",
				Passed: false,
				Reason: "holiday freeze (requires maintainer trust and oncall caller, got trusted/oncall)",
			},
		},
		{
			name:  "blocks non-oncall maintainer",
			trust: domain.TrustMaintainer,
			team:  "platform",
			want: domain.PolicyVerdict{
				Policy: "freeze-window",
				Passed: false,
				Reason: "holiday freeze (requires maintainer trust and oncall caller, got maintainer/platform)",
			},
		},
		{
			name:  "allows oncall maintainer",
			trust: domain.TrustMaintainer,
			team:  "oncall",
			want: domain.PolicyVerdict{
				Policy: "freeze-window",
				Passed: true,
				Reason: "emergency freeze override granted for oncall maintainer",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sut, ctrl := setUpFreezePolicy(t, scopeToken)
			ctrl.env = domain.EnvProd
			ctrl.freeze = window
			ctrl.now = start.Add(time.Hour)
			ctrl.trust = tc.trust
			ctrl.caller = domain.Caller{Subject: "bot", Team: tc.team}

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

func TestFreezeWindowPolicy_propagatesUpstreamErrors(t *testing.T) {
	scopeToken := opaqueGateScope{}
	boom := errors.New("boom")

	cases := []struct {
		name      string
		envErr    error
		trustErr  error
		freezeErr error
		callerErr error
		nowErr    error
		wantErr   error
	}{
		{name: "env", envErr: boom, wantErr: boom},
		{name: "trust", trustErr: boom, wantErr: boom},
		{name: "freeze", freezeErr: boom, wantErr: boom},
		{name: "caller", callerErr: boom, wantErr: boom},
		{name: "now", nowErr: boom, wantErr: boom},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sut, ctrl := setUpFreezePolicy(t, scopeToken)
			ctrl.envErr = tc.envErr
			ctrl.trustErr = tc.trustErr
			ctrl.freezeErr = tc.freezeErr
			ctrl.callerErr = tc.callerErr
			ctrl.nowErr = tc.nowErr

			ctx := scope.Enter(t.Context(), scopeToken)
			if _, err := sut(ctx, scopeToken); !errors.Is(err, tc.wantErr) {
				t.Fatalf("got err %v, want %v", err, tc.wantErr)
			}
		})
	}
}
