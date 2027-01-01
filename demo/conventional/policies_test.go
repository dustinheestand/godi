package conventional

import (
	"regexp"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/dustinheestand/godi/demo/domain"
)

func TestFreezeWindowPolicy_cases(t *testing.T) {
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	activeWindow := domain.FreezeWindow{
		Start:  now.Add(-time.Hour),
		End:    now.Add(time.Hour),
		Reason: "holiday freeze",
	}

	cases := []struct {
		name string
		in   GateEvalInput
		want domain.PolicyVerdict
	}{
		{
			name: "non-prod ignores active freeze",
			in:   GateEvalInput{Env: domain.EnvStaging, Freeze: activeWindow, Now: now},
			want: domain.PolicyVerdict{Policy: "freeze-window", Passed: true, Reason: "no active prod freeze"},
		},
		{
			name: "zero freeze window passes",
			in:   GateEvalInput{Env: domain.EnvProd, Now: now},
			want: domain.PolicyVerdict{Policy: "freeze-window", Passed: true, Reason: "no active prod freeze"},
		},
		{
			name: "before start passes",
			in:   GateEvalInput{Env: domain.EnvProd, Freeze: activeWindow, Now: activeWindow.Start.Add(-time.Second)},
			want: domain.PolicyVerdict{Policy: "freeze-window", Passed: true, Reason: "no active prod freeze"},
		},
		{
			name: "exactly at end passes",
			in:   GateEvalInput{Env: domain.EnvProd, Freeze: activeWindow, Now: activeWindow.End},
			want: domain.PolicyVerdict{Policy: "freeze-window", Passed: true, Reason: "no active prod freeze"},
		},
		{
			name: "exactly at start blocks",
			in: GateEvalInput{
				Env: domain.EnvProd, Freeze: activeWindow, Now: activeWindow.Start,
				Trust: domain.TrustMaintainer, Caller: domain.Caller{Team: "platform"},
			},
			want: domain.PolicyVerdict{
				Policy: "freeze-window",
				Passed: false,
				Reason: "holiday freeze (requires maintainer trust and oncall caller, got maintainer/platform)",
			},
		},
		{
			name: "oncall non-maintainer is blocked",
			in: GateEvalInput{
				Env: domain.EnvProd, Freeze: activeWindow, Now: now,
				Trust: domain.TrustTrusted, Caller: domain.Caller{Team: "oncall"},
			},
			want: domain.PolicyVerdict{
				Policy: "freeze-window",
				Passed: false,
				Reason: "holiday freeze (requires maintainer trust and oncall caller, got trusted/oncall)",
			},
		},
		{
			name: "oncall maintainer overrides active freeze",
			in: GateEvalInput{
				Env: domain.EnvProd, Freeze: activeWindow, Now: now,
				Trust: domain.TrustMaintainer, Caller: domain.Caller{Team: "oncall"},
			},
			want: domain.PolicyVerdict{
				Policy: "freeze-window",
				Passed: true,
				Reason: "emergency freeze override granted for oncall maintainer",
			},
		},
		{
			name: "empty reason uses default message",
			in: GateEvalInput{
				Env:    domain.EnvProd,
				Freeze: domain.FreezeWindow{Start: now.Add(-time.Hour), End: now.Add(time.Hour)},
				Now:    now,
				Trust:  domain.TrustStandard,
				Caller: domain.Caller{Team: "eng"},
			},
			want: domain.PolicyVerdict{
				Policy: "freeze-window",
				Passed: false,
				Reason: "production freeze active (requires maintainer trust and oncall caller, got standard/eng)",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if diff := cmp.Diff(tc.want, FreezeWindowPolicy(tc.in)); diff != "" {
				t.Fatalf("verdict mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestAuthorPolicies_cases(t *testing.T) {
	t.Run("AuthorRiskPolicy", func(t *testing.T) {
		if v := AuthorRiskPolicy(GateEvalInput{Env: domain.EnvDev, Risk: 100}); !v.Passed {
			t.Fatalf("dev should pass: %+v", v)
		}
		if v := AuthorRiskPolicy(GateEvalInput{Env: domain.EnvProd, Risk: 49}); !v.Passed {
			t.Fatalf("prod risk 49 should pass: %+v", v)
		}
		if v := AuthorRiskPolicy(GateEvalInput{Env: domain.EnvProd, Risk: 50}); v.Passed {
			t.Fatalf("prod risk 50 should fail: %+v", v)
		}
	})

	t.Run("AuthorTrustPolicy", func(t *testing.T) {
		if v := AuthorTrustPolicy(GateEvalInput{Env: domain.EnvStaging, Author: "eve", Trust: domain.TrustUntrusted}); !v.Passed {
			t.Fatalf("staging untrusted should pass: %+v", v)
		}
		if v := AuthorTrustPolicy(GateEvalInput{Env: domain.EnvProd, Author: "bob", Trust: domain.TrustStandard}); !v.Passed {
			t.Fatalf("prod standard should pass: %+v", v)
		}
		got := AuthorTrustPolicy(GateEvalInput{Env: domain.EnvProd, Author: "eve", Trust: domain.TrustUntrusted})
		want := domain.PolicyVerdict{
			Policy: "author-trust",
			Passed: false,
			Reason: `author "eve" has untrusted standing for prod`,
		}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Fatalf("mismatch (-want +got):\n%s", diff)
		}
	})
}

func TestArtifactPolicies_cases(t *testing.T) {
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)

	t.Run("SignaturePolicy", func(t *testing.T) {
		cases := []struct {
			name   string
			in     ArtifactEvalInput
			passed bool
		}{
			{"valid", ArtifactEvalInput{Env: domain.EnvProd, SigCheck: domain.SignatureCheck{KeyID: "k", State: domain.SignatureValid}}, true},
			{"untrusted in dev", ArtifactEvalInput{Env: domain.EnvDev, SigCheck: domain.SignatureCheck{KeyID: "k", State: domain.SignatureUntrustedKey}}, false},
			{"invalid in dev", ArtifactEvalInput{Env: domain.EnvDev, SigCheck: domain.SignatureCheck{KeyID: "k", State: domain.SignatureInvalid}}, false},
			{"unsigned prod", ArtifactEvalInput{Env: domain.EnvProd, Trust: domain.TrustMaintainer}, false},
			{"unsigned staging trusted", ArtifactEvalInput{Env: domain.EnvStaging, Trust: domain.TrustTrusted}, false},
			{"unsigned staging maintainer", ArtifactEvalInput{Env: domain.EnvStaging, Trust: domain.TrustMaintainer}, true},
			{"unsigned dev untrusted", ArtifactEvalInput{Env: domain.EnvDev, Trust: domain.TrustUntrusted}, true},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				if got := SignaturePolicy(tc.in); got.Passed != tc.passed {
					t.Fatalf("Passed = %v, want %v (%+v)", got.Passed, tc.passed, got)
				}
			})
		}
	})

	t.Run("VulnPolicy", func(t *testing.T) {
		cases := []struct {
			name   string
			in     ArtifactEvalInput
			passed bool
		}{
			{"critical in dev blocked", ArtifactEvalInput{Env: domain.EnvDev, Vulns: domain.VulnReport{Critical: 1}}, false},
			{"high in staging allowed", ArtifactEvalInput{Env: domain.EnvStaging, Vulns: domain.VulnReport{High: 5}}, true},
			{"prod maintainer allows 1 high", ArtifactEvalInput{Env: domain.EnvProd, Trust: domain.TrustMaintainer, Vulns: domain.VulnReport{High: 1}}, true},
			{"prod maintainer blocks 2 high", ArtifactEvalInput{Env: domain.EnvProd, Trust: domain.TrustMaintainer, Vulns: domain.VulnReport{High: 2}}, false},
			{"prod trusted allows 0 high", ArtifactEvalInput{Env: domain.EnvProd, Trust: domain.TrustTrusted, Vulns: domain.VulnReport{High: 0}}, true},
			{"prod trusted blocks 1 high", ArtifactEvalInput{Env: domain.EnvProd, Trust: domain.TrustTrusted, Vulns: domain.VulnReport{High: 1}}, false},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				if got := VulnPolicy(tc.in); got.Passed != tc.passed {
					t.Fatalf("Passed = %v, want %v (%+v)", got.Passed, tc.passed, got)
				}
			})
		}
	})

	t.Run("FreshnessPolicy", func(t *testing.T) {
		p := FreshnessPolicy(24 * time.Hour)
		if v := p(ArtifactEvalInput{Env: domain.EnvStaging, Now: now, Artifact: domain.ArtifactRecord{CreatedAt: now.Add(-72 * time.Hour)}}); !v.Passed {
			t.Fatalf("staging should ignore age: %+v", v)
		}
		if v := p(ArtifactEvalInput{Env: domain.EnvProd, Now: now, Artifact: domain.ArtifactRecord{CreatedAt: now.Add(-24 * time.Hour)}}); !v.Passed {
			t.Fatalf("exact boundary age should pass: %+v", v)
		}
		got := p(ArtifactEvalInput{Env: domain.EnvProd, Now: now, Artifact: domain.ArtifactRecord{CreatedAt: now.Add(-25 * time.Hour)}})
		want := domain.PolicyVerdict{
			Policy: "freshness",
			Passed: false,
			Reason: "artifact age 25h0m0s exceeds max 24h0m0s",
		}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Fatalf("mismatch (-want +got):\n%s", diff)
		}
	})

	t.Run("ArtifactBuilderRiskPolicy", func(t *testing.T) {
		if v := ArtifactBuilderRiskPolicy(ArtifactEvalInput{
			Env:         domain.EnvDev,
			Artifact:    domain.ArtifactRecord{BuiltBy: "eve"},
			BuilderRisk: 100,
		}); !v.Passed {
			t.Fatalf("dev should pass: %+v", v)
		}
		if v := ArtifactBuilderRiskPolicy(ArtifactEvalInput{
			Env:         domain.EnvStaging,
			Artifact:    domain.ArtifactRecord{BuiltBy: "bob"},
			BuilderRisk: 75,
		}); !v.Passed {
			t.Fatalf("staging should pass: %+v", v)
		}
		if v := ArtifactBuilderRiskPolicy(ArtifactEvalInput{
			Env: domain.EnvProd,
		}); !v.Passed || v.Reason != "no artifact builder recorded" {
			t.Fatalf("prod empty builder should pass: %+v", v)
		}
		if v := ArtifactBuilderRiskPolicy(ArtifactEvalInput{
			Env:         domain.EnvProd,
			Artifact:    domain.ArtifactRecord{BuiltBy: "carol"},
			BuilderRisk: 49,
		}); !v.Passed {
			t.Fatalf("prod builder risk 49 should pass: %+v", v)
		}
		got := ArtifactBuilderRiskPolicy(ArtifactEvalInput{
			Env:         domain.EnvProd,
			Artifact:    domain.ArtifactRecord{BuiltBy: "bob"},
			BuilderRisk: 50,
		})
		want := domain.PolicyVerdict{
			Policy: "artifact-builder-risk",
			Passed: false,
			Reason: `artifact builder "bob" risk score 50 meets or exceeds prod limit 50`,
		}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Fatalf("mismatch (-want +got):\n%s", diff)
		}
	})

	t.Run("RegexPolicy", func(t *testing.T) {
		p := RegexPolicy("no-wip", func(a domain.ArtifactRecord) string { return string(a.CommitSHA) }, regexp.MustCompile(`^wip-`), "wip disallowed")
		if v := p(ArtifactEvalInput{Artifact: domain.ArtifactRecord{CommitSHA: "abc123"}}); !v.Passed {
			t.Fatalf("expected clean commit to pass: %+v", v)
		}
		got := p(ArtifactEvalInput{Artifact: domain.ArtifactRecord{CommitSHA: "wip-123"}})
		want := domain.PolicyVerdict{Policy: "no-wip", Passed: false, Reason: "wip disallowed"}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Fatalf("mismatch (-want +got):\n%s", diff)
		}
	})
}
