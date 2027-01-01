package conventional

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/dustinheestand/godi/demo/domain"
)

type stubAuthorLookup struct {
	mu       sync.Mutex
	profiles map[domain.AuthorHandle]domain.AuthorProfile
	err      error
	calls    int
	byHandle map[domain.AuthorHandle]int
	onLookup func(ctx context.Context, handle domain.AuthorHandle)
}

func (s *stubAuthorLookup) LookupAuthor(ctx context.Context, handle domain.AuthorHandle) (domain.AuthorProfile, error) {
	s.mu.Lock()
	s.calls++
	if s.byHandle == nil {
		s.byHandle = make(map[domain.AuthorHandle]int)
	}
	s.byHandle[handle]++
	p, ok := s.profiles[handle]
	err := s.err
	hook := s.onLookup
	s.mu.Unlock()

	if hook != nil {
		hook(ctx, handle)
	}
	if err != nil {
		return domain.AuthorProfile{}, err
	}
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

func TestAuthorScope_deduplicatesConcurrentlyAndIsolatesWaiterCancellation(t *testing.T) {
	t.Run("coalesces concurrent and repeated lookups including ResolveByCommit", func(t *testing.T) {
		entered := make(chan struct{})
		release := make(chan struct{})
		authors := &stubAuthorLookup{
			profiles: map[domain.AuthorHandle]domain.AuthorProfile{
				"alice": {Handle: "alice", TenureDays: 500, SecurityTrained: true},
			},
			onLookup: func(ctx context.Context, _ domain.AuthorHandle) {
				close(entered)
				select {
				case <-release:
				case <-ctx.Done():
				}
			},
		}
		emails := &stubEmailLookup{emails: map[string]domain.AuthorHandle{"alice@example.com": "alice"}}
		commits := &stubCommitLookup{
			commits: map[domain.CommitSHA]domain.CommitRecord{
				"sha-1": {SHA: "sha-1", AuthorEmail: "alice@example.com"},
			},
		}
		resolver := NewAuthorResolver(authors, emails, commits)
		scope := resolver.NewScope(context.Background())
		defer scope.Wait()

		var wg sync.WaitGroup
		results := make([]AuthorStanding, 3)
		errs := make([]error, 3)

		wg.Go(func() {
			results[0], errs[0] = scope.ResolveByHandle(context.Background(), "alice")
		})
		<-entered
		wg.Go(func() {
			results[1], errs[1] = scope.ResolveByHandle(context.Background(), "alice")
		})
		wg.Go(func() {
			results[2], errs[2] = scope.ResolveByCommit(context.Background(), "sha-1")
		})
		close(release)
		wg.Wait()

		want := AuthorStanding{Handle: "alice", Risk: 0, Trust: domain.TrustMaintainer}
		for i := range results {
			if errs[i] != nil {
				t.Fatalf("caller %d err = %v", i, errs[i])
			}
			if diff := cmp.Diff(want, results[i]); diff != "" {
				t.Fatalf("caller %d mismatch (-want +got):\n%s", i, diff)
			}
		}
		// Repeated post-completion lookup also hits cache.
		cached, err := scope.ResolveByHandle(context.Background(), "alice")
		if err != nil || cached != want {
			t.Fatalf("cached = (%+v, %v), want (%+v, nil)", cached, err, want)
		}
		if authors.byHandle["alice"] != 1 {
			t.Fatalf("expected 1 LookupAuthor call for alice, got %d", authors.byHandle["alice"])
		}
	})

	t.Run("distinct handles run concurrently and waiter cancellation does not poison siblings", func(t *testing.T) {
		aliceEntered := make(chan struct{})
		bobEntered := make(chan struct{})
		releaseAlice := make(chan struct{})
		authors := &stubAuthorLookup{
			profiles: map[domain.AuthorHandle]domain.AuthorProfile{
				"alice": {Handle: "alice", TenureDays: 500, SecurityTrained: true},
				"bob":   {Handle: "bob", TenureDays: 400, SecurityTrained: false, RecentIncidents: 1},
			},
			onLookup: func(ctx context.Context, h domain.AuthorHandle) {
				if h == "alice" {
					close(aliceEntered)
					select {
					case <-releaseAlice:
					case <-ctx.Done():
					}
					return
				}
				close(bobEntered)
				select {
				case <-aliceEntered:
				case <-ctx.Done():
				}
			},
		}
		resolver := NewAuthorResolver(authors, nil, nil)
		baseCtx, baseCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer baseCancel()
		scope := resolver.NewScope(baseCtx)
		defer scope.Wait()

		waiterCtx, waiterCancel := context.WithCancel(context.Background())
		canceledErrCh := make(chan error, 1)
		go func() {
			_, err := scope.ResolveByHandle(waiterCtx, "alice")
			canceledErrCh <- err
		}()
		<-aliceEntered

		// Start bob concurrently with alice; bob completes once alice has entered.
		bobStanding, err := scope.ResolveByHandle(baseCtx, "bob")
		if err != nil || bobStanding.Risk != 75 {
			t.Fatalf("bob = (%+v, %v), want risk 75", bobStanding, err)
		}

		// Cancel only the first waiter while a second waiter shares the same alice lookup.
		siblingRes := make(chan AuthorStanding, 1)
		siblingErr := make(chan error, 1)
		go func() {
			st, err := scope.ResolveByHandle(baseCtx, "alice")
			siblingRes <- st
			siblingErr <- err
		}()
		waiterCancel()
		if err := <-canceledErrCh; !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled waiter err = %v, want context.Canceled", err)
		}

		close(releaseAlice)
		if err := <-siblingErr; err != nil {
			t.Fatalf("sibling waiter err = %v, want nil", err)
		}
		if st := <-siblingRes; st.Handle != "alice" || st.Risk != 0 {
			t.Fatalf("unexpected sibling standing: %+v", st)
		}
	})

	t.Run("ResolveByCommit propagates commit lookup error", func(t *testing.T) {
		resolver := NewAuthorResolver(&stubAuthorLookup{}, &stubEmailLookup{}, &stubCommitLookup{})
		scope := resolver.NewScope(context.Background())
		defer scope.Wait()
		if _, err := scope.ResolveByCommit(context.Background(), "missing"); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("err = %v, want ErrNotFound", err)
		}
	})
}
