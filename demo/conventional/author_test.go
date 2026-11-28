package conventional

import (
	"context"
	"errors"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/dustinheestand/godi/demo/domain"
)

type stubAuthorLookup struct {
	profiles map[domain.AuthorHandle]domain.AuthorProfile
	err      error
	calls    int
}

func (s *stubAuthorLookup) LookupAuthor(_ context.Context, handle domain.AuthorHandle) (domain.AuthorProfile, error) {
	s.calls++
	if s.err != nil {
		return domain.AuthorProfile{}, s.err
	}
	p, ok := s.profiles[handle]
	if !ok {
		return domain.AuthorProfile{}, domain.ErrNotFound
	}
	return p, nil
}

type stubEmailLookup struct {
	emails map[string]domain.AuthorHandle
	err    error
	calls  int
}

func (s *stubEmailLookup) LookupAuthorByEmail(_ context.Context, email string) (domain.AuthorHandle, error) {
	s.calls++
	if s.err != nil {
		return "", s.err
	}
	h, ok := s.emails[email]
	if !ok {
		return "", domain.ErrNotFound
	}
	return h, nil
}

type stubCommitLookup struct {
	commits map[domain.CommitSHA]domain.CommitRecord
	err     error
	calls   int
}

func (s *stubCommitLookup) LookupCommit(_ context.Context, sha domain.CommitSHA) (domain.CommitRecord, error) {
	s.calls++
	if s.err != nil {
		return domain.CommitRecord{}, s.err
	}
	rec, ok := s.commits[sha]
	if !ok {
		return domain.CommitRecord{}, domain.ErrNotFound
	}
	return rec, nil
}

func TestComputeAuthorRiskScore_boundaries(t *testing.T) {
	cases := []struct {
		name    string
		profile domain.AuthorProfile
		want    domain.AuthorRiskScore
	}{
		{
			name:    "veteran trained no incidents",
			profile: domain.AuthorProfile{TenureDays: 365, SecurityTrained: true},
			want:    0,
		},
		{
			name:    "mid tenure just under 1 year",
			profile: domain.AuthorProfile{TenureDays: 364, SecurityTrained: true},
			want:    10,
		},
		{
			name:    "mid tenure lower bound 90 days",
			profile: domain.AuthorProfile{TenureDays: 90, SecurityTrained: true},
			want:    10,
		},
		{
			name:    "new hire under 90 days",
			profile: domain.AuthorProfile{TenureDays: 89, SecurityTrained: true},
			want:    20,
		},
		{
			name:    "untrained veteran",
			profile: domain.AuthorProfile{TenureDays: 400, SecurityTrained: false},
			want:    30,
		},
		{
			name:    "untrained veteran with one incident",
			profile: domain.AuthorProfile{TenureDays: 400, SecurityTrained: false, RecentIncidents: 1},
			want:    75,
		},
		{
			name:    "capped at 100",
			profile: domain.AuthorProfile{TenureDays: 10, SecurityTrained: false, RecentIncidents: 3},
			want:    100,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ComputeAuthorRiskScore(tc.profile); got != tc.want {
				t.Fatalf("ComputeAuthorRiskScore(%+v) = %d, want %d", tc.profile, got, tc.want)
			}
		})
	}
}

func TestDeriveTrustLevel_boundaries(t *testing.T) {
	cases := []struct {
		risk domain.AuthorRiskScore
		want domain.TrustLevel
	}{
		{0, domain.TrustMaintainer},
		{1, domain.TrustTrusted},
		{15, domain.TrustTrusted},
		{16, domain.TrustStandard},
		{50, domain.TrustStandard},
		{79, domain.TrustStandard},
		{80, domain.TrustUntrusted},
		{100, domain.TrustUntrusted},
	}

	for _, tc := range cases {
		if got := DeriveTrustLevel(tc.risk); got != tc.want {
			t.Fatalf("DeriveTrustLevel(%d) = %s, want %s", tc.risk, got, tc.want)
		}
	}
}

func TestAuthorResolver_ResolveByHandle(t *testing.T) {
	authors := &stubAuthorLookup{
		profiles: map[domain.AuthorHandle]domain.AuthorProfile{
			"alice": {Handle: "alice", TenureDays: 500, SecurityTrained: true},
			"bob":   {TenureDays: 200, SecurityTrained: true}, // empty Handle in profile should still resolve to requested handle
		},
	}
	resolver := NewAuthorResolver(authors, nil, nil)

	got, err := resolver.ResolveByHandle(context.Background(), "bob")
	if err != nil {
		t.Fatalf("ResolveByHandle: %v", err)
	}
	want := AuthorStanding{Handle: "bob", Risk: 10, Trust: domain.TrustTrusted}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("standing mismatch (-want +got):\n%s", diff)
	}

	if _, err := resolver.ResolveByHandle(context.Background(), "missing"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("missing handle err = %v, want ErrNotFound", err)
	}
}

func TestAuthorResolver_ResolveByCommit(t *testing.T) {
	t.Run("resolves commit to email to author standing", func(t *testing.T) {
		authors := &stubAuthorLookup{
			profiles: map[domain.AuthorHandle]domain.AuthorProfile{
				"alice": {Handle: "alice", TenureDays: 500, SecurityTrained: true},
			},
		}
		emails := &stubEmailLookup{emails: map[string]domain.AuthorHandle{"alice@example.com": "alice"}}
		commits := &stubCommitLookup{
			commits: map[domain.CommitSHA]domain.CommitRecord{
				"abc123": {SHA: "abc123", AuthorEmail: "alice@example.com"},
			},
		}
		resolver := NewAuthorResolver(authors, emails, commits)

		got, err := resolver.ResolveByCommit(context.Background(), "abc123")
		if err != nil {
			t.Fatalf("ResolveByCommit: %v", err)
		}
		want := AuthorStanding{Handle: "alice", Risk: 0, Trust: domain.TrustMaintainer}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Fatalf("standing mismatch (-want +got):\n%s", diff)
		}
	})

	t.Run("missing commit short-circuits before email and author lookup", func(t *testing.T) {
		authors := &stubAuthorLookup{}
		emails := &stubEmailLookup{}
		commits := &stubCommitLookup{}
		resolver := NewAuthorResolver(authors, emails, commits)

		if _, err := resolver.ResolveByCommit(context.Background(), "000000"); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("err = %v, want ErrNotFound", err)
		}
		if emails.calls != 0 || authors.calls != 0 {
			t.Fatalf("expected 0 downstream lookups, got emails=%d authors=%d", emails.calls, authors.calls)
		}
	})

	t.Run("missing email short-circuits before author lookup", func(t *testing.T) {
		authors := &stubAuthorLookup{}
		emails := &stubEmailLookup{}
		commits := &stubCommitLookup{
			commits: map[domain.CommitSHA]domain.CommitRecord{
				"abc123": {SHA: "abc123", AuthorEmail: "ghost@example.com"},
			},
		}
		resolver := NewAuthorResolver(authors, emails, commits)

		if _, err := resolver.ResolveByCommit(context.Background(), "abc123"); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("err = %v, want ErrNotFound", err)
		}
		if authors.calls != 0 {
			t.Fatalf("expected 0 author lookups, got %d", authors.calls)
		}
	})

	t.Run("propagates author lookup failure after commit and email resolve", func(t *testing.T) {
		boom := errors.New("directory unavailable")
		authors := &stubAuthorLookup{err: boom}
		emails := &stubEmailLookup{emails: map[string]domain.AuthorHandle{"alice@example.com": "alice"}}
		commits := &stubCommitLookup{
			commits: map[domain.CommitSHA]domain.CommitRecord{
				"abc123": {SHA: "abc123", AuthorEmail: "alice@example.com"},
			},
		}
		resolver := NewAuthorResolver(authors, emails, commits)

		if _, err := resolver.ResolveByCommit(context.Background(), "abc123"); !errors.Is(err, boom) {
			t.Fatalf("err = %v, want %v", err, boom)
		}
	})
}
