package conventional

import (
	"context"
	"fmt"
	"sync"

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

// AuthorStandingResolver resolves an author handle to its computed standing.
// Both *AuthorResolver and *AuthorScope satisfy this interface.
type AuthorStandingResolver interface {
	ResolveByHandle(ctx context.Context, handle domain.AuthorHandle) (AuthorStanding, error)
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

func (r *AuthorResolver) resolveCommitHandle(ctx context.Context, sha domain.CommitSHA) (domain.AuthorHandle, error) {
	rec, err := r.commits.LookupCommit(ctx, sha)
	if err != nil {
		return "", err
	}
	return r.emails.LookupAuthorByEmail(ctx, rec.AuthorEmail)
}

// ResolveByCommit resolves a git commit SHA to its author email, maps that
// email to an author handle, and computes the author's standing.
func (r *AuthorResolver) ResolveByCommit(ctx context.Context, sha domain.CommitSHA) (AuthorStanding, error) {
	handle, err := r.resolveCommitHandle(ctx, sha)
	if err != nil {
		return AuthorStanding{}, err
	}
	return r.ResolveByHandle(ctx, handle)
}

type authorCall struct {
	done     chan struct{}
	standing AuthorStanding
	err      error
}

// AuthorScope is a request-scoped, concurrency-safe deduplicating view over an
// AuthorResolver. Concurrent or repeated lookups for the same handle within a
// scope share a single underlying Directory lookup.
type AuthorScope struct {
	resolver *AuthorResolver
	baseCtx  context.Context

	mu    sync.Mutex
	calls map[domain.AuthorHandle]*authorCall
	wg    sync.WaitGroup
}

// NewScope creates a request-scoped deduplicating view bound to baseCtx.
// Underlying Directory lookups run against baseCtx so canceling one waiter does
// not abort sibling waiters sharing the same handle. Callers must call Wait
// after finishing work (and after baseCtx is canceled if aborting early).
func (r *AuthorResolver) NewScope(baseCtx context.Context) *AuthorScope {
	return &AuthorScope{
		resolver: r,
		baseCtx:  baseCtx,
		calls:    make(map[domain.AuthorHandle]*authorCall),
	}
}

// ResolveByHandle resolves handle once per scope, coalescing concurrent and
// repeated lookups for the same handle.
func (s *AuthorScope) ResolveByHandle(ctx context.Context, handle domain.AuthorHandle) (AuthorStanding, error) {
	s.mu.Lock()
	call, ok := s.calls[handle]
	if !ok {
		call = &authorCall{done: make(chan struct{})}
		s.calls[handle] = call
		s.wg.Go(func() {
			call.standing, call.err = s.resolver.ResolveByHandle(s.baseCtx, handle)
			close(call.done)
		})
	}
	s.mu.Unlock()

	select {
	case <-call.done:
		return call.standing, call.err
	case <-ctx.Done():
		return AuthorStanding{}, ctx.Err()
	}
}

// ResolveByCommit resolves a git commit SHA to an author handle and resolves
// that handle through the deduplicating scope.
func (s *AuthorScope) ResolveByCommit(ctx context.Context, sha domain.CommitSHA) (AuthorStanding, error) {
	handle, err := s.resolver.resolveCommitHandle(ctx, sha)
	if err != nil {
		return AuthorStanding{}, err
	}
	return s.ResolveByHandle(ctx, handle)
}

// Wait blocks until all underlying author lookup goroutines spawned in this
// scope have exited.
func (s *AuthorScope) Wait() {
	s.wg.Wait()
}
