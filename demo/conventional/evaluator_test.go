package conventional

import (
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/dustinheestand/godi/demo/domain"
)

func TestPolicyEvaluator_defaultsAndExplicitEmptySlices(t *testing.T) {
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)

	t.Run("nil slices apply default policies", func(t *testing.T) {
		eval := NewPolicyEvaluator(nil, nil, 24*time.Hour)
		decision := eval.EvaluateGate(GateEvalInput{
			Author: "alice",
			Trust:  domain.TrustMaintainer,
			Env:    domain.EnvDev,
			Caller: domain.Caller{Subject: "ci"},
			Now:    now,
		}, []ArtifactSnapshot{
			{Record: domain.ArtifactRecord{ID: "api@v1", Digest: "sha256:api", CommitSHA: "abc", CreatedAt: now}},
		})
		if len(decision.GateVerdicts) != 3 {
			t.Fatalf("got %d gate verdicts, want 3", len(decision.GateVerdicts))
		}
		if len(decision.Assessments[0].Verdicts) != 6 {
			t.Fatalf("got %d artifact verdicts, want 6", len(decision.Assessments[0].Verdicts))
		}
	})

	t.Run("explicit empty slices evaluate zero policies and clone inputs", func(t *testing.T) {
		gatePolicies := []GatePolicy{}
		artPolicies := []ArtifactPolicy{}
		eval := NewPolicyEvaluator(gatePolicies, artPolicies, 24*time.Hour)

		decision := eval.EvaluateGate(GateEvalInput{
			Author: "eve",
			Risk:   100,
			Trust:  domain.TrustUntrusted,
			Env:    domain.EnvProd,
			Now:    now,
		}, []ArtifactSnapshot{
			{Record: domain.ArtifactRecord{ID: "bad@v1-dev", Digest: "sha256:bad"}},
		})
		if !decision.Allowed {
			t.Fatalf("expected decision Allowed=true with empty policy slices: %+v", decision)
		}
		if len(decision.GateVerdicts) != 0 || len(decision.Assessments[0].Verdicts) != 0 {
			t.Fatalf("expected 0 verdicts, got gate=%d art=%d", len(decision.GateVerdicts), len(decision.Assessments[0].Verdicts))
		}
	})
}

func TestPolicyEvaluator_EvaluateGate_sortsVerdictsAndOrdersBlockers(t *testing.T) {
	eval := NewPolicyEvaluator(
		[]GatePolicy{
			func(GateEvalInput) domain.PolicyVerdict {
				return domain.PolicyVerdict{Policy: "z-gate", Passed: false, Reason: "z fail"}
			},
			func(GateEvalInput) domain.PolicyVerdict {
				return domain.PolicyVerdict{Policy: "a-gate", Passed: false, Reason: "a fail"}
			},
			func(GateEvalInput) domain.PolicyVerdict {
				return domain.PolicyVerdict{Policy: "m-gate", Passed: true, Reason: "ok"}
			},
		},
		[]ArtifactPolicy{
			func(in ArtifactEvalInput) domain.PolicyVerdict {
				return domain.PolicyVerdict{Policy: "z-art", Passed: in.Artifact.ID == "good@v1", Reason: "z art fail"}
			},
			func(in ArtifactEvalInput) domain.PolicyVerdict {
				return domain.PolicyVerdict{Policy: "a-art", Passed: in.Artifact.ID == "good@v1", Reason: "a art fail"}
			},
		},
		0,
	)

	decision := eval.EvaluateGate(GateEvalInput{
		Author: "alice",
		Trust:  domain.TrustMaintainer,
		Env:    domain.EnvProd,
		Caller: domain.Caller{Subject: "ci"},
	}, []ArtifactSnapshot{
		{Record: domain.ArtifactRecord{ID: "good@v1", Digest: "sha256:good"}},
		{Record: domain.ArtifactRecord{ID: "bad@v1", Digest: "sha256:bad"}},
	})

	if decision.Allowed {
		t.Fatal("expected decision to be blocked")
	}
	if !decision.Assessments[0].Allowed || decision.Assessments[1].Allowed {
		t.Fatalf("unexpected assessment allowed flags: good=%v bad=%v",
			decision.Assessments[0].Allowed, decision.Assessments[1].Allowed)
	}
	wantReasons := []string{
		"[a-gate]: a fail",
		"[z-gate]: z fail",
		"bad@v1 [a-art]: a art fail",
		"bad@v1 [z-art]: z art fail",
	}
	if diff := cmp.Diff(wantReasons, decision.BlockingReasons); diff != "" {
		t.Fatalf("BlockingReasons mismatch (-want +got):\n%s", diff)
	}
}

func TestPolicyEvaluator_EvaluateBatch_reusesSnapshotsPerTargetEnv(t *testing.T) {
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	eval := NewPolicyEvaluator(nil, nil, 24*time.Hour)

	snapshots := map[domain.ArtifactID]ArtifactSnapshot{
		"signed@v1": {
			Record:   domain.ArtifactRecord{ID: "signed@v1", Digest: "sha256:signed", CommitSHA: "abc", CreatedAt: now.Add(-time.Hour)},
			SigCheck: domain.SignatureCheck{KeyID: "releng", State: domain.SignatureValid},
		},
		"unsigned@v1": {
			Record:   domain.ArtifactRecord{ID: "unsigned@v1", Digest: "sha256:unsigned", CommitSHA: "def", CreatedAt: now.Add(-time.Hour)},
			SigCheck: domain.SignatureCheck{State: domain.SignatureUnsigned},
		},
	}

	got := eval.EvaluateBatch(BatchEvalInput{
		Author: "alice",
		Trust:  domain.TrustMaintainer,
		Caller: domain.Caller{Subject: "dashboard", Team: "platform"},
		Now:    now,
		Deployments: []DeploymentTarget{
			{Env: domain.EnvStaging, Artifacts: []domain.ArtifactID{"signed@v1", "unsigned@v1"}},
			{Env: domain.EnvProd, Artifacts: []domain.ArtifactID{"signed@v1", "unsigned@v1"}},
		},
		Snapshots: snapshots,
	})

	if got.Allowed {
		t.Fatal("expected overall batch to be blocked because prod requires signed artifacts")
	}
	if !got.Deployments[0].Allowed || got.Deployments[0].BlockingReasons != nil {
		t.Fatalf("expected staging deployment allowed without blockers, got %+v", got.Deployments[0])
	}
	if got.Deployments[1].Allowed {
		t.Fatalf("expected prod deployment blocked, got %+v", got.Deployments[1])
	}
	wantBlockers := []string{"unsigned@v1 [signature]: prod requires signed artifacts"}
	if diff := cmp.Diff(wantBlockers, got.Deployments[1].BlockingReasons); diff != "" {
		t.Fatalf("prod blockers mismatch (-want +got):\n%s", diff)
	}
}

func TestPolicyEvaluator_artifactBuilderRiskBlocksProdOnly(t *testing.T) {
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	eval := NewPolicyEvaluator(nil, nil, 24*time.Hour)

	safeSnap := ArtifactSnapshot{
		Record:      domain.ArtifactRecord{ID: "safe@v1", Digest: "sha256:safe", CommitSHA: "abc", BuiltBy: "alice", CreatedAt: now.Add(-time.Hour)},
		SigCheck:    domain.SignatureCheck{KeyID: "releng", State: domain.SignatureValid},
		BuilderRisk: 45,
	}
	riskySnap := ArtifactSnapshot{
		Record:      domain.ArtifactRecord{ID: "risky@v1", Digest: "sha256:risky", CommitSHA: "def", BuiltBy: "bob", CreatedAt: now.Add(-time.Hour)},
		SigCheck:    domain.SignatureCheck{KeyID: "releng", State: domain.SignatureValid},
		BuilderRisk: 75,
	}

	// Gate evaluation blocks prod when any artifact builder has risk >= 50, while passing safe artifacts.
	prodGate := eval.EvaluateGate(GateEvalInput{
		Author: "alice", Risk: 0, Trust: domain.TrustMaintainer, Env: domain.EnvProd,
		Caller: domain.Caller{Subject: "ci"}, Now: now,
	}, []ArtifactSnapshot{safeSnap, riskySnap})
	if prodGate.Allowed || !prodGate.Assessments[0].Allowed || prodGate.Assessments[1].Allowed {
		t.Fatalf("unexpected prod gate decision: %+v", prodGate)
	}
	wantReasons := []string{`risky@v1 [artifact-builder-risk]: artifact builder "bob" risk score 75 meets or exceeds prod limit 50`}
	if diff := cmp.Diff(wantReasons, prodGate.BlockingReasons); diff != "" {
		t.Fatalf("prod gate blockers mismatch (-want +got):\n%s", diff)
	}

	// Batch evaluation allows staging and blocks only prod for riskySnap.
	batch := eval.EvaluateBatch(BatchEvalInput{
		Author: "alice", Trust: domain.TrustMaintainer, Caller: domain.Caller{Subject: "dash"}, Now: now,
		Deployments: []DeploymentTarget{
			{Env: domain.EnvStaging, Artifacts: []domain.ArtifactID{"safe@v1", "risky@v1"}},
			{Env: domain.EnvProd, Artifacts: []domain.ArtifactID{"safe@v1", "risky@v1"}},
		},
		Snapshots: map[domain.ArtifactID]ArtifactSnapshot{
			"safe@v1":  safeSnap,
			"risky@v1": riskySnap,
		},
	})
	if batch.Allowed || !batch.Deployments[0].Allowed || batch.Deployments[1].Allowed {
		t.Fatalf("unexpected batch result: %+v", batch)
	}
	if diff := cmp.Diff(wantReasons, batch.Deployments[1].BlockingReasons); diff != "" {
		t.Fatalf("prod batch blockers mismatch (-want +got):\n%s", diff)
	}
}
