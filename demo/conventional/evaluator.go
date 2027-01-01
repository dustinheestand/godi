package conventional

import (
	"cmp"
	"fmt"
	"slices"
	"time"

	"github.com/dustinheestand/godi/demo/domain"
)

// BatchEvalInput holds all pre-loaded inputs needed to evaluate a multi-target
// batch deployment check purely in memory.
type BatchEvalInput struct {
	Author      domain.AuthorHandle
	Trust       domain.TrustLevel
	Caller      domain.Caller
	Now         time.Time
	Deployments []DeploymentTarget
	Snapshots   map[domain.ArtifactID]ArtifactSnapshot
}

// PolicyEvaluator executes gate and artifact policies purely in memory without
// performing any I/O.
type PolicyEvaluator struct {
	gatePolicies     []GatePolicy
	artifactPolicies []ArtifactPolicy
}

// NewPolicyEvaluator constructs a PolicyEvaluator, applying DefaultGatePolicies
// and DefaultArtifactPolicies when the corresponding slices are nil.
func NewPolicyEvaluator(gatePolicies []GatePolicy, artifactPolicies []ArtifactPolicy, maxProdAge time.Duration) *PolicyEvaluator {
	if gatePolicies == nil {
		gatePolicies = DefaultGatePolicies()
	}
	if artifactPolicies == nil {
		artifactPolicies = DefaultArtifactPolicies(maxProdAge)
	}
	return &PolicyEvaluator{
		gatePolicies:     slices.Clone(gatePolicies),
		artifactPolicies: slices.Clone(artifactPolicies),
	}
}

// AssessArtifact evaluates all configured artifact policies against one
// ArtifactSnapshot and returns a deterministically sorted ArtifactAssessment.
func (e *PolicyEvaluator) AssessArtifact(
	snap ArtifactSnapshot,
	env domain.Environment,
	trust domain.TrustLevel,
	now time.Time,
) domain.ArtifactAssessment {
	artIn := ArtifactEvalInput{
		Artifact:    snap.Record,
		SigCheck:    snap.SigCheck,
		Vulns:       snap.Vulns,
		BuilderRisk: snap.BuilderRisk,
		Env:         env,
		Trust:       trust,
		Now:         now,
	}
	verdicts := make([]domain.PolicyVerdict, len(e.artifactPolicies))
	for i, p := range e.artifactPolicies {
		verdicts[i] = p(artIn)
	}
	sortVerdicts(verdicts)
	allowed := !slices.ContainsFunc(verdicts, func(v domain.PolicyVerdict) bool {
		return !v.Passed
	})
	return domain.ArtifactAssessment{
		ArtifactID: snap.Record.ID,
		Digest:     snap.Record.Digest,
		Verdicts:   verdicts,
		Allowed:    allowed,
	}
}

// EvaluateGate evaluates request-level gate policies and per-artifact policies,
// aggregating verdicts and deterministic blocking reasons into a GateDecision.
func (e *PolicyEvaluator) EvaluateGate(in GateEvalInput, artifacts []ArtifactSnapshot) domain.GateDecision {
	gateVerdicts := make([]domain.PolicyVerdict, len(e.gatePolicies))
	for i, p := range e.gatePolicies {
		gateVerdicts[i] = p(in)
	}
	sortVerdicts(gateVerdicts)

	assessments := make([]domain.ArtifactAssessment, len(artifacts))
	for i, snap := range artifacts {
		assessments[i] = e.AssessArtifact(snap, in.Env, in.Trust, in.Now)
	}

	decision := domain.GateDecision{
		Allowed:        true,
		TargetEnv:      in.Env,
		Initiator:      in.Author,
		InitiatorTrust: in.Trust,
		RequestedBy:    in.Caller,
		GateVerdicts:   gateVerdicts,
		Assessments:    assessments,
	}
	for _, v := range gateVerdicts {
		if !v.Passed {
			decision.Allowed = false
			decision.BlockingReasons = append(decision.BlockingReasons,
				fmt.Sprintf("[%s]: %s", v.Policy, v.Reason))
		}
	}
	if blockers := collectArtifactBlockingReasons(assessments); len(blockers) > 0 {
		decision.Allowed = false
		decision.BlockingReasons = append(decision.BlockingReasons, blockers...)
	}
	return decision
}

// EvaluateBatch evaluates per-artifact policies across multiple deployment
// targets using shared pre-loaded snapshots.
func (e *PolicyEvaluator) EvaluateBatch(in BatchEvalInput) domain.BatchCheckResult {
	result := domain.BatchCheckResult{
		Allowed:        true,
		Initiator:      in.Author,
		InitiatorTrust: in.Trust,
		RequestedBy:    in.Caller,
		Deployments:    make([]domain.DeploymentCheck, len(in.Deployments)),
	}
	for i, dep := range in.Deployments {
		assessments := make([]domain.ArtifactAssessment, len(dep.Artifacts))
		for j, id := range dep.Artifacts {
			assessments[j] = e.AssessArtifact(in.Snapshots[id], dep.Env, in.Trust, in.Now)
		}
		blockers := collectArtifactBlockingReasons(assessments)
		allowed := len(blockers) == 0
		if !allowed {
			result.Allowed = false
		}
		result.Deployments[i] = domain.DeploymentCheck{
			TargetEnv:       dep.Env,
			Allowed:         allowed,
			Assessments:     assessments,
			BlockingReasons: blockers,
		}
	}
	return result
}

func sortVerdicts(verdicts []domain.PolicyVerdict) {
	slices.SortFunc(verdicts, func(a, b domain.PolicyVerdict) int {
		return cmp.Compare(a.Policy, b.Policy)
	})
}

func collectArtifactBlockingReasons(assessments []domain.ArtifactAssessment) []string {
	var reasons []string
	for _, a := range assessments {
		if a.Allowed {
			continue
		}
		for _, v := range a.Verdicts {
			if !v.Passed {
				reasons = append(reasons, fmt.Sprintf("%s [%s]: %s", a.ArtifactID, v.Policy, v.Reason))
			}
		}
	}
	return reasons
}
