package conventional

import (
	"context"
	"fmt"

	"github.com/dustinheestand/godi/demo/domain"
)

// AuthorStanding holds a resolved author handle alongside their computed risk
// score and derived trust level.
type AuthorStanding struct {
	Handle domain.AuthorHandle
	Risk   domain.AuthorRiskScore
	Trust  domain.TrustLevel
}

// ComputeAuthorRiskScore derives a 0–100 risk score from an AuthorProfile.
func ComputeAuthorRiskScore(p domain.AuthorProfile) domain.AuthorRiskScore {
	score := p.RecentIncidents * 45
	if !p.SecurityTrained {
		score += 30
	}
	switch {
	case p.TenureDays < 90:
		score += 20
	case p.TenureDays < 365:
		score += 10
	}
	return domain.AuthorRiskScore(min(score, 100))
}

// DeriveTrustLevel maps an AuthorRiskScore to its TrustLevel tier.
func DeriveTrustLevel(risk domain.AuthorRiskScore) domain.TrustLevel {
	switch {
	case risk >= 80:
		return domain.TrustUntrusted
	case risk == 0:
		return domain.TrustMaintainer
	case risk <= 15:
		return domain.TrustTrusted
	default:
		return domain.TrustStandard
	}
}

// AssessAuthor computes an AuthorStanding directly from an AuthorProfile.
func AssessAuthor(p domain.AuthorProfile) AuthorStanding {
	risk := ComputeAuthorRiskScore(p)
	return AuthorStanding{
		Handle: p.Handle,
		Risk:   risk,
		Trust:  DeriveTrustLevel(risk),
	}
}

func computeAuthorRiskScore(p domain.AuthorProfile) domain.AuthorRiskScore {
	return ComputeAuthorRiskScore(p)
}

func deriveTrustLevel(risk domain.AuthorRiskScore) domain.TrustLevel {
	return DeriveTrustLevel(risk)
}

// AuthorResolver resolves authors from handles or git commits and computes
// their risk score and trust level.
type AuthorResolver struct {
	authors AuthorLookup
	emails  EmailAuthorLookup
	commits CommitLookup
}

// NewAuthorResolver constructs an AuthorResolver from narrow lookup interfaces.
func NewAuthorResolver(authors AuthorLookup, emails EmailAuthorLookup, commits CommitLookup) *AuthorResolver {
	return &AuthorResolver{
		authors: authors,
		emails:  emails,
		commits: commits,
	}
}

// ResolveByHandle fetches the author's profile and computes their standing.
func (r *AuthorResolver) ResolveByHandle(ctx context.Context, handle domain.AuthorHandle) (AuthorStanding, error) {
	profile, err := r.authors.LookupAuthor(ctx, handle)
	if err != nil {
		return AuthorStanding{}, fmt.Errorf("looking up author %q: %w", handle, err)
	}
	standing := AssessAuthor(profile)
	standing.Handle = handle
	return standing, nil
}

// ResolveByCommit resolves a git commit SHA to its author email, maps that
// email to an author handle, and computes the author's standing.
func (r *AuthorResolver) ResolveByCommit(ctx context.Context, sha domain.CommitSHA) (AuthorStanding, error) {
	rec, err := r.commits.LookupCommit(ctx, sha)
	if err != nil {
		return AuthorStanding{}, err
	}
	handle, err := r.emails.LookupAuthorByEmail(ctx, rec.AuthorEmail)
	if err != nil {
		return AuthorStanding{}, err
	}
	return r.ResolveByHandle(ctx, handle)
}
