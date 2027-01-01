// Package domain defines pure value types for the Release Gatekeeper service.
// It contains only validated internal domain data—no wire/transport schemas,
// no DI framework imports, and no behavioral services.
package domain

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// ErrInvalidRequest marks an inbound request parsing or validation failure
// (mapped to HTTP 400 Bad Request at the transport boundary).
var ErrInvalidRequest = errors.New("invalid request")

// ErrNotFound marks a missing upstream resource across outbound collaborators
// (mapped to HTTP 404 Not Found at the transport boundary).
var ErrNotFound = errors.New("not found")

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

// ParseEnvironment validates a raw wire environment string into a domain Environment.
func ParseEnvironment(raw string) (Environment, error) {
	switch Environment(strings.TrimSpace(raw)) {
	case EnvDev:
		return EnvDev, nil
	case EnvStaging:
		return EnvStaging, nil
	case EnvProd:
		return EnvProd, nil
	default:
		return "", fmt.Errorf("%w: invalid environment %q (want dev, staging, or prod)", ErrInvalidRequest, raw)
	}
}

// FreezeWindow represents a deployment freeze window loaded from operational
// policy configuration. A zero Start or End means no freeze is active.
type FreezeWindow struct {
	Start  time.Time `json:"start"`
	End    time.Time `json:"end"`
	Reason string    `json:"reason"`
}

// Caller represents ambient authenticated identity attached to an incoming request.
type Caller struct {
	Subject string `json:"subject"`
	Team    string `json:"team"`
	IsBot   bool   `json:"is_bot,omitempty"`
}

// AuthorProfile is raw historical metadata about an engineer or release initiator.
type AuthorProfile struct {
	Handle          AuthorHandle `json:"handle"`
	TenureDays      int          `json:"tenure_days"`
	RecentIncidents int          `json:"recent_incidents"`
	SecurityTrained bool         `json:"security_trained"`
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

func (t TrustLevel) MarshalText() ([]byte, error) {
	return []byte(t.String()), nil
}

func (t *TrustLevel) UnmarshalText(text []byte) error {
	switch string(text) {
	case "untrusted":
		*t = TrustUntrusted
	case "standard":
		*t = TrustStandard
	case "trusted":
		*t = TrustTrusted
	case "maintainer":
		*t = TrustMaintainer
	default:
		return fmt.Errorf("invalid trust level %q", string(text))
	}
	return nil
}

// ArtifactRecord holds immutable build provenance for a release artifact.
// KeyID and Signature hold the signing key identifier and base64-encoded
// Ed25519 signature over Digest (empty when unsigned).
type ArtifactRecord struct {
	ID        ArtifactID   `json:"id"`
	Digest    string       `json:"digest"`
	CommitSHA CommitSHA    `json:"commit_sha"`
	BuiltBy   AuthorHandle `json:"built_by"`
	KeyID     string       `json:"key_id"`
	Signature string       `json:"signature"`
	CreatedAt time.Time    `json:"created_at"`
}

// SignatureState classifies the outcome of verifying an artifact's signature.
type SignatureState int

const (
	SignatureUnsigned SignatureState = iota
	SignatureValid
	SignatureInvalid
	SignatureUntrustedKey
)

// SignatureCheck holds the verified cryptographic signature status of an artifact.
type SignatureCheck struct {
	KeyID string
	State SignatureState
}

// CommitRecord holds metadata resolved from a git commit SHA.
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
	Policy string `json:"policy"`
	Passed bool   `json:"passed"`
	Reason string `json:"reason"`
}

// ArtifactAssessment aggregates all policy verdicts for one artifact in a bundle.
type ArtifactAssessment struct {
	ArtifactID ArtifactID      `json:"artifact_id"`
	Digest     string          `json:"digest"`
	Verdicts   []PolicyVerdict `json:"verdicts"`
	Allowed    bool            `json:"allowed"`
}

// GateDecision is the aggregated evaluation produced by the pure data graph.
type GateDecision struct {
	Allowed         bool                 `json:"allowed"`
	TargetEnv       Environment          `json:"target_env"`
	Initiator       AuthorHandle         `json:"initiator"`
	InitiatorTrust  TrustLevel           `json:"initiator_trust"`
	RequestedBy     Caller               `json:"requested_by"`
	GateVerdicts    []PolicyVerdict      `json:"gate_verdicts,omitempty"`
	Assessments     []ArtifactAssessment `json:"assessments"`
	BlockingReasons []string             `json:"blocking_reasons,omitempty"`
}

// DeploymentCheck aggregates per-artifact assessments for one target
// environment inside a batch deployment check.
type DeploymentCheck struct {
	TargetEnv       Environment          `json:"target_env"`
	Allowed         bool                 `json:"allowed"`
	Assessments     []ArtifactAssessment `json:"assessments"`
	BlockingReasons []string             `json:"blocking_reasons,omitempty"`
}

// BatchCheckResult aggregates deployment checks across multiple target
// environments initiated by a single author.
type BatchCheckResult struct {
	Allowed        bool              `json:"allowed"`
	Initiator      AuthorHandle      `json:"initiator"`
	InitiatorTrust TrustLevel        `json:"initiator_trust"`
	RequestedBy    Caller            `json:"requested_by"`
	Deployments    []DeploymentCheck `json:"deployments"`
}

// PromotionReceipt is returned by the write handler when a promotion is committed.
// Post-write state flows explicitly through the receipt rather than re-querying
// memoized read sources.
type PromotionReceipt struct {
	PromotionID   string       `json:"promotion_id"`
	Env           Environment  `json:"env"`
	ArtifactIDs   []ArtifactID `json:"artifact_ids"`
	PromotedBy    AuthorHandle `json:"promoted_by"`
	ApprovedBy    Caller       `json:"approved_by"`
	TicketID      TicketID     `json:"ticket_id"`
	RecordedAt    time.Time    `json:"recorded_at"`
	LedgerVersion int64        `json:"ledger_version"`
}

// PromotedArtifactAudit records immutable build provenance for one artifact
// committed in a promotion, derived post-write from the PromotionReceipt and
// cached pre-write ArtifactRecord data.
type PromotedArtifactAudit struct {
	ArtifactID ArtifactID   `json:"artifact_id"`
	Digest     string       `json:"digest"`
	CommitSHA  CommitSHA    `json:"commit_sha"`
	BuiltBy    AuthorHandle `json:"built_by"`
}

// PromotionAudit is derived inside a post-write PromotedScope after
// RecordPromotion succeeds. It combines committed receipt metadata, post-write
// ledger state, and cached pre-write provenance/risk data.
type PromotionAudit struct {
	PromotionID       string                  `json:"promotion_id"`
	LedgerVersion     int64                   `json:"ledger_version"`
	TicketID          TicketID                `json:"ticket_id"`
	TargetEnv         Environment             `json:"target_env"`
	Initiator         AuthorHandle            `json:"initiator"`
	InitiatorRisk     AuthorRiskScore         `json:"initiator_risk"`
	EmergencyOverride bool                    `json:"emergency_override"`
	EnvPromotionCount int                     `json:"env_promotion_count"`
	Artifacts         []PromotedArtifactAudit `json:"artifacts"`
}
