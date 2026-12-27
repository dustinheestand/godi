// Package domain defines pure value types for the Release Gatekeeper service.
// It contains only data—no DI framework imports and no behavioral services.
package domain

import "time"

type ArtifactID string
type AuthorHandle string
type Environment string
type TicketID string
type CommitSHA string

const (
	EnvDev     Environment = "dev"
	EnvStaging Environment = "staging"
	EnvProd    Environment = "prod"
)

// Caller represents ambient authenticated identity attached to an incoming request.
type Caller struct {
	Subject string
	Team    string
	IsBot   bool
}

// AuthorProfile is raw historical metadata about an engineer or release initiator.
type AuthorProfile struct {
	Handle          AuthorHandle
	TenureDays      int
	RecentIncidents int
	SecurityTrained bool
}

// AuthorRiskScore is a 0–100 risk score derived from AuthorProfile
// (0 = lowest risk, 100 = highest risk).
type AuthorRiskScore int

// TrustLevel is derived from AuthorRiskScore and determines policy strictness.
type TrustLevel int

const (
	TrustUntrusted TrustLevel = iota
	TrustStandard
	TrustTrusted
	TrustMaintainer
)

func (t TrustLevel) String() string {
	switch t {
	case TrustUntrusted:
		return "untrusted"
	case TrustStandard:
		return "standard"
	case TrustTrusted:
		return "trusted"
	case TrustMaintainer:
		return "maintainer"
	default:
		return "unknown"
	}
}

// ArtifactRecord holds immutable build provenance for a release artifact.
type ArtifactRecord struct {
	ID        ArtifactID
	Digest    string
	CommitSHA CommitSHA
	BuiltBy   AuthorHandle
	Signed    bool
	CreatedAt time.Time
}

// CommitRecord holds metadata resolved asynchronously from a commit SHA.
type CommitRecord struct {
	SHA         CommitSHA
	AuthorEmail string
}

// VulnReport summarizes security scanner findings for an artifact digest.
type VulnReport struct {
	ArtifactID ArtifactID
	Critical   int
	High       int
	Medium     int
}

// PolicyVerdict is the output of one MultiBinder policy plugin for a single artifact.
type PolicyVerdict struct {
	Policy string
	Passed bool
	Reason string
}

// ArtifactAssessment aggregates all policy verdicts for one artifact in a bundle.
type ArtifactAssessment struct {
	ArtifactID ArtifactID
	Digest     string
	Verdicts   []PolicyVerdict
	Allowed    bool
}

// GateDecision is the aggregated evaluation produced by the pure data graph.
type GateDecision struct {
	Allowed         bool
	TargetEnv       Environment
	Initiator       AuthorHandle
	InitiatorTrust  TrustLevel
	RequestedBy     Caller
	Assessments     []ArtifactAssessment
	BlockingReasons []string
}

// PromotionReceipt is returned by the write handler when a promotion is committed.
// Post-write state flows explicitly through the receipt rather than re-querying
// memoized read sources.
type PromotionReceipt struct {
	PromotionID   string
	Env           Environment
	ArtifactIDs   []ArtifactID
	PromotedBy    AuthorHandle
	ApprovedBy    Caller
	TicketID      TicketID
	RecordedAt    time.Time
	LedgerVersion int64
}

// ---------------------------------------------------------------------------
// RPC 1: DryRunEvaluate (pre-flight check from CI / PR tooling)
// ---------------------------------------------------------------------------

type DryRunRequest struct {
	Change      ChangeSpec
	TargetTrack Environment
}

type ChangeSpec struct {
	Author    AuthorHandle
	Artifacts []ArtifactID
}

type DryRunResponse struct {
	Decision GateDecision
}

// ---------------------------------------------------------------------------
// RPC 2: PromoteRelease (production promotion workflow)
// ---------------------------------------------------------------------------

type PromoteRequest struct {
	Release     ReleaseEnvelope
	Destination TargetDestination
}

type ReleaseEnvelope struct {
	Metadata ReleaseMeta
	Bundle   ArtifactBundle
}

type ReleaseMeta struct {
	Initiator AuthorHandle
	TicketID  TicketID
}

type ArtifactBundle struct {
	Refs []ArtifactID
}

type TargetDestination struct {
	Env Environment
}

type PromoteResponse struct {
	Decision GateDecision
	Receipt  *PromotionReceipt
}

// ---------------------------------------------------------------------------
// RPC 3: CommitPromote (CI webhook / git-tag promotion — no Author field!)
// ---------------------------------------------------------------------------

type CommitPromoteRequest struct {
	CommitSHA CommitSHA
	Artifacts []ArtifactID
	Env       Environment
	TicketID  TicketID
}
