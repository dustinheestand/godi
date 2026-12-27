package conventional

import (
	"fmt"
	"regexp"
	"time"

	"github.com/dustinheestand/godi/demo/domain"
)

const maxProdAuthorRiskScore domain.AuthorRiskScore = 50

// GateEvalInput carries every request-level input needed by any gate policy.
// Adding a policy that needs a new upstream dependency requires expanding this
// struct and updating Service.evaluateGate to fetch it.
type GateEvalInput struct {
	Author domain.AuthorHandle
	Risk   domain.AuthorRiskScore
	Trust  domain.TrustLevel
	Env    domain.Environment
	Freeze domain.FreezeWindow
	Caller domain.Caller
	Now    time.Time
}

// GatePolicy evaluates a request-level release policy once per request.
type GatePolicy func(GateEvalInput) domain.PolicyVerdict

// ArtifactEvalInput carries every per-artifact input needed by any artifact policy.
type ArtifactEvalInput struct {
	Artifact domain.ArtifactRecord
	SigCheck domain.SignatureCheck
	Vulns    domain.VulnReport
	Env      domain.Environment
	Trust    domain.TrustLevel
	Now      time.Time
}

// ArtifactPolicy evaluates a policy for one artifact in a release bundle.
type ArtifactPolicy func(ArtifactEvalInput) domain.PolicyVerdict

// DefaultGatePolicies returns the standard request-level policies.
func DefaultGatePolicies() []GatePolicy {
	return []GatePolicy{
		FreezeWindowPolicy,
		AuthorRiskPolicy,
		AuthorTrustPolicy,
	}
}

// DefaultArtifactPolicies returns the standard per-artifact policies.
func DefaultArtifactPolicies(maxProdAge time.Duration) []ArtifactPolicy {
	return []ArtifactPolicy{
		SignaturePolicy,
		VulnPolicy,
		FreshnessPolicy(maxProdAge),
		RegexPolicy("no-wip-commits", func(a domain.ArtifactRecord) string { return string(a.CommitSHA) },
			regexp.MustCompile(`^wip-`), "artifacts built from WIP commits cannot be promoted"),
		RegexPolicy("no-dev-artifacts", func(a domain.ArtifactRecord) string { return string(a.ID) },
			regexp.MustCompile(`-dev$`), "dev-tagged artifacts cannot be promoted"),
	}
}

func FreezeWindowPolicy(in GateEvalInput) domain.PolicyVerdict {
	w := in.Freeze
	if in.Env != domain.EnvProd || w.Start.IsZero() || in.Now.Before(w.Start) || !in.Now.Before(w.End) {
		return domain.PolicyVerdict{Policy: "freeze-window", Passed: true, Reason: "no active prod freeze"}
	}
	if in.Trust == domain.TrustMaintainer && in.Caller.Team == "oncall" {
		return domain.PolicyVerdict{
			Policy: "freeze-window",
			Passed: true,
			Reason: "emergency freeze override granted for oncall maintainer",
		}
	}
	reason := w.Reason
	if reason == "" {
		reason = "production freeze active"
	}
	return domain.PolicyVerdict{
		Policy: "freeze-window",
		Passed: false,
		Reason: fmt.Sprintf("%s (requires maintainer trust and oncall caller, got %s/%s)", reason, in.Trust, in.Caller.Team),
	}
}

func AuthorRiskPolicy(in GateEvalInput) domain.PolicyVerdict {
	if in.Env != domain.EnvProd {
		return domain.PolicyVerdict{Policy: "author-risk", Passed: true, Reason: "author risk threshold enforced in prod only"}
	}
	if in.Risk >= maxProdAuthorRiskScore {
		return domain.PolicyVerdict{
			Policy: "author-risk",
			Passed: false,
			Reason: fmt.Sprintf("author risk score %d meets or exceeds prod limit %d", in.Risk, maxProdAuthorRiskScore),
		}
	}
	return domain.PolicyVerdict{Policy: "author-risk", Passed: true, Reason: "author risk score within prod limit"}
}

func AuthorTrustPolicy(in GateEvalInput) domain.PolicyVerdict {
	if in.Trust == domain.TrustUntrusted && in.Env == domain.EnvProd {
		return domain.PolicyVerdict{
			Policy: "author-trust",
			Passed: false,
			Reason: fmt.Sprintf("author %q has untrusted standing for prod", in.Author),
		}
	}
	return domain.PolicyVerdict{Policy: "author-trust", Passed: true, Reason: "author trust standing sufficient"}
}

func SignaturePolicy(in ArtifactEvalInput) domain.PolicyVerdict {
	switch in.SigCheck.State {
	case domain.SignatureValid:
		return domain.PolicyVerdict{
			Policy: "signature",
			Passed: true,
			Reason: fmt.Sprintf("verified ed25519 signature by key %q", in.SigCheck.KeyID),
		}
	case domain.SignatureUntrustedKey:
		return domain.PolicyVerdict{
			Policy: "signature",
			Passed: false,
			Reason: fmt.Sprintf("untrusted signing key %q", in.SigCheck.KeyID),
		}
	case domain.SignatureInvalid:
		return domain.PolicyVerdict{
			Policy: "signature",
			Passed: false,
			Reason: fmt.Sprintf("invalid ed25519 signature for key %q", in.SigCheck.KeyID),
		}
	default:
		if in.Env == domain.EnvProd {
			return domain.PolicyVerdict{Policy: "signature", Passed: false, Reason: "prod requires signed artifacts"}
		}
		if in.Env == domain.EnvStaging && in.Trust < domain.TrustMaintainer {
			return domain.PolicyVerdict{
				Policy: "signature",
				Passed: false,
				Reason: fmt.Sprintf("unsigned staging release requires maintainer trust (have %s)", in.Trust),
			}
		}
		return domain.PolicyVerdict{Policy: "signature", Passed: true, Reason: "unsigned allowed in " + string(in.Env)}
	}
}

func VulnPolicy(in ArtifactEvalInput) domain.PolicyVerdict {
	if in.Vulns.Critical > 0 {
		return domain.PolicyVerdict{
			Policy: "vulnerabilities",
			Passed: false,
			Reason: fmt.Sprintf("%d critical vulnerabilities found", in.Vulns.Critical),
		}
	}
	if in.Env == domain.EnvProd {
		maxHigh := 0
		if in.Trust == domain.TrustMaintainer {
			maxHigh = 1
		}
		if in.Vulns.High > maxHigh {
			return domain.PolicyVerdict{
				Policy: "vulnerabilities",
				Passed: false,
				Reason: fmt.Sprintf("%d high vulnerabilities exceed prod limit %d for %s", in.Vulns.High, maxHigh, in.Trust),
			}
		}
	}
	return domain.PolicyVerdict{Policy: "vulnerabilities", Passed: true, Reason: "within vulnerability threshold"}
}

func FreshnessPolicy(maxProdAge time.Duration) ArtifactPolicy {
	return func(in ArtifactEvalInput) domain.PolicyVerdict {
		if in.Env != domain.EnvProd {
			return domain.PolicyVerdict{Policy: "freshness", Passed: true, Reason: "freshness enforced in prod only"}
		}
		age := in.Now.Sub(in.Artifact.CreatedAt)
		if age > maxProdAge {
			return domain.PolicyVerdict{
				Policy: "freshness",
				Passed: false,
				Reason: fmt.Sprintf("artifact age %s exceeds max %s", age.Round(time.Minute), maxProdAge),
			}
		}
		return domain.PolicyVerdict{Policy: "freshness", Passed: true, Reason: "artifact is fresh"}
	}
}

func RegexPolicy(name string, field func(domain.ArtifactRecord) string, disallow *regexp.Regexp, reason string) ArtifactPolicy {
	return func(in ArtifactEvalInput) domain.PolicyVerdict {
		if disallow.MatchString(field(in.Artifact)) {
			return domain.PolicyVerdict{Policy: name, Passed: false, Reason: reason}
		}
		return domain.PolicyVerdict{Policy: name, Passed: true, Reason: "matched no disallowed pattern"}
	}
}
