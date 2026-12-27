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
	Start  time.Time
	End    time.Time
	Reason string
}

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
// KeyID and Signature hold the signing key identifier and base64-encoded
// Ed25519 signature over Digest (empty when unsigned).
type ArtifactRecord struct {
	ID        ArtifactID
	Digest    string
	CommitSHA CommitSHA
	BuiltBy   AuthorHandle
	KeyID     string
	Signature string
	CreatedAt time.Time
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
	GateVerdicts    []PolicyVerdict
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
