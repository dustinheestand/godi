package conventional

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/dustinheestand/godi/demo/collab/keystore"
	"github.com/dustinheestand/godi/demo/domain"
)

type fakeArtifactCatalog struct {
	mu           sync.Mutex
	artifacts    map[domain.ArtifactID]domain.ArtifactRecord
	vulns        map[string]domain.VulnReport
	artCalls     map[domain.ArtifactID]int
	vulnCalls    map[string]int
	artErr       error
	vulnErr      error
	onLookupArt  func(ctx context.Context, id domain.ArtifactID)
	onLookupVuln func(ctx context.Context, digest string)
}

func newFakeArtifactCatalog() *fakeArtifactCatalog {
	return &fakeArtifactCatalog{
		artifacts: make(map[domain.ArtifactID]domain.ArtifactRecord),
		vulns:     make(map[string]domain.VulnReport),
		artCalls:  make(map[domain.ArtifactID]int),
		vulnCalls: make(map[string]int),
	}
}

func (f *fakeArtifactCatalog) LookupArtifact(ctx context.Context, id domain.ArtifactID) (domain.ArtifactRecord, error) {
	f.mu.Lock()
	f.artCalls[id]++
	art, ok := f.artifacts[id]
	err := f.artErr
	hook := f.onLookupArt
	f.mu.Unlock()

	if hook != nil {
		hook(ctx, id)
	}
	if err != nil {
		return domain.ArtifactRecord{}, err
	}
	if !ok {
		return domain.ArtifactRecord{}, domain.ErrNotFound
	}
	return art, nil
}

func (f *fakeArtifactCatalog) LookupVulnReport(ctx context.Context, digest string) (domain.VulnReport, error) {
	f.mu.Lock()
	f.vulnCalls[digest]++
	rep, ok := f.vulns[digest]
	err := f.vulnErr
	hook := f.onLookupVuln
	f.mu.Unlock()

	if hook != nil {
		hook(ctx, digest)
	}
	if err != nil {
		return domain.VulnReport{}, err
	}
	if !ok {
		return domain.VulnReport{}, domain.ErrNotFound
	}
	return rep, nil
}

type fakeDigestVerifier struct {
	mu       sync.Mutex
	calls    int
	valid    map[string]bool // key: keyID + ":" + digest + ":" + sig
	keys     map[string]bool
	err      error
	onVerify func(ctx context.Context, keyID string)
}

func newFakeDigestVerifier() *fakeDigestVerifier {
	return &fakeDigestVerifier{
		valid: make(map[string]bool),
		keys:  make(map[string]bool),
	}
}

func (f *fakeDigestVerifier) VerifyDigest(ctx context.Context, keyID, digest, sig string) (bool, error) {
	f.mu.Lock()
	f.calls++
	err := f.err
	known := f.keys[keyID]
	ok := f.valid[keyID+":"+digest+":"+sig]
	hook := f.onVerify
	f.mu.Unlock()

	if hook != nil {
		hook(ctx, keyID)
	}
	if err != nil {
		return false, err
	}
	if !known {
		return false, keystore.ErrUnknownKey
	}
	return ok, nil
}

func TestArtifactLoader_VerifySignature(t *testing.T) {
	t.Run("unsigned artifact skips verifier", func(t *testing.T) {
		v := newFakeDigestVerifier()
		loader := NewArtifactLoader(nil, v, nil)

		for _, art := range []domain.ArtifactRecord{
			{ID: "a@v1", Digest: "sha256:a"},
			{ID: "b@v1", Digest: "sha256:b", KeyID: "k1"},
			{ID: "c@v1", Digest: "sha256:c", Signature: "sig"},
		} {
			got, err := loader.VerifySignature(context.Background(), art)
			if err != nil {
				t.Fatalf("VerifySignature(%s): %v", art.ID, err)
			}
			want := domain.SignatureCheck{State: domain.SignatureUnsigned}
			if diff := cmp.Diff(want, got); diff != "" {
				t.Fatalf("mismatch (-want +got):\n%s", diff)
			}
		}
		if v.calls != 0 {
			t.Fatalf("expected 0 verifier calls for unsigned artifacts, got %d", v.calls)
		}
	})

	t.Run("classifies valid, invalid, untrusted key, and backend errors", func(t *testing.T) {
		v := newFakeDigestVerifier()
		v.keys["releng"] = true
		v.valid["releng:sha256:ok:goodsig"] = true
		loader := NewArtifactLoader(nil, v, nil)

		gotValid, err := loader.VerifySignature(context.Background(), domain.ArtifactRecord{
			ID: "ok@v1", Digest: "sha256:ok", KeyID: "releng", Signature: "goodsig",
		})
		if err != nil {
			t.Fatalf("valid: %v", err)
		}
		if diff := cmp.Diff(domain.SignatureCheck{KeyID: "releng", State: domain.SignatureValid}, gotValid); diff != "" {
			t.Fatalf("valid mismatch (-want +got):\n%s", diff)
		}

		gotInvalid, err := loader.VerifySignature(context.Background(), domain.ArtifactRecord{
			ID: "bad@v1", Digest: "sha256:ok", KeyID: "releng", Signature: "badsig",
		})
		if err != nil {
			t.Fatalf("invalid: %v", err)
		}
		if diff := cmp.Diff(domain.SignatureCheck{KeyID: "releng", State: domain.SignatureInvalid}, gotInvalid); diff != "" {
			t.Fatalf("invalid mismatch (-want +got):\n%s", diff)
		}

		gotUntrusted, err := loader.VerifySignature(context.Background(), domain.ArtifactRecord{
			ID: "rogue@v1", Digest: "sha256:ok", KeyID: "rogue", Signature: "sig",
		})
		if err != nil {
			t.Fatalf("untrusted: %v", err)
		}
		if diff := cmp.Diff(domain.SignatureCheck{KeyID: "rogue", State: domain.SignatureUntrustedKey}, gotUntrusted); diff != "" {
			t.Fatalf("untrusted mismatch (-want +got):\n%s", diff)
		}

		boom := errors.New("corrupt pem")
		v.err = boom
		if _, err := loader.VerifySignature(context.Background(), domain.ArtifactRecord{
			ID: "err@v1", Digest: "sha256:ok", KeyID: "releng", Signature: "sig",
		}); !errors.Is(err, boom) {
			t.Fatalf("err = %v, want %v", err, boom)
		}
	})
}

func TestArtifactLoader_Load_runsVerifyVulnAndBuilderInParallel(t *testing.T) {
	cat := newFakeArtifactCatalog()
	v := newFakeDigestVerifier()
	authors := &stubAuthorLookup{
		profiles: map[domain.AuthorHandle]domain.AuthorProfile{
			"bob": {Handle: "bob", TenureDays: 400, SecurityTrained: false, RecentIncidents: 1},
		},
	}
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)

	rec := domain.ArtifactRecord{
		ID: "api@v1", Digest: "sha256:api", CommitSHA: "abc", BuiltBy: "bob", KeyID: "releng", Signature: "sig", CreatedAt: now,
	}
	rep := domain.VulnReport{ArtifactID: "api@v1", High: 1}
	cat.artifacts["api@v1"] = rec
	cat.vulns["sha256:api"] = rep
	v.keys["releng"] = true
	v.valid["releng:sha256:api:sig"] = true

	// 3-way rendezvous barrier proves VerifyDigest, LookupVulnReport, and LookupAuthor overlap concurrently.
	verifyEntered := make(chan struct{})
	vulnEntered := make(chan struct{})
	authorEntered := make(chan struct{})
	waitAll := func(ctx context.Context) {
		for _, ch := range []chan struct{}{verifyEntered, vulnEntered, authorEntered} {
			select {
			case <-ch:
			case <-ctx.Done():
				return
			}
		}
	}
	v.onVerify = func(ctx context.Context, _ string) {
		close(verifyEntered)
		waitAll(ctx)
	}
	cat.onLookupVuln = func(ctx context.Context, _ string) {
		close(vulnEntered)
		waitAll(ctx)
	}
	authors.onLookup = func(ctx context.Context, _ domain.AuthorHandle) {
		close(authorEntered)
		waitAll(ctx)
	}

	loader := NewArtifactLoader(cat, v, NewAuthorResolver(authors, nil, nil))
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	got, err := loader.Load(ctx, "api@v1")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	want := ArtifactSnapshot{
		Record:      rec,
		SigCheck:    domain.SignatureCheck{KeyID: "releng", State: domain.SignatureValid},
		Vulns:       rep,
		BuilderRisk: 75,
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("snapshot mismatch (-want +got):\n%s", diff)
	}
}

func TestArtifactLoader_Load_errorHandling(t *testing.T) {
	t.Run("missing artifact skips verify, vuln, and builder lookup", func(t *testing.T) {
		cat := newFakeArtifactCatalog()
		v := newFakeDigestVerifier()
		authors := &stubAuthorLookup{}
		loader := NewArtifactLoader(cat, v, NewAuthorResolver(authors, nil, nil))

		if _, err := loader.Load(context.Background(), "missing@v1"); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("err = %v, want ErrNotFound", err)
		}
		if v.calls != 0 || len(cat.vulnCalls) != 0 || authors.calls != 0 {
			t.Fatalf("expected 0 downstream calls, got verify=%d vulns=%v authors=%d", v.calls, cat.vulnCalls, authors.calls)
		}
	})

	t.Run("empty BuiltBy skips author lookup", func(t *testing.T) {
		cat := newFakeArtifactCatalog()
		cat.artifacts["api@v1"] = domain.ArtifactRecord{ID: "api@v1", Digest: "sha256:api"}
		cat.vulns["sha256:api"] = domain.VulnReport{ArtifactID: "api@v1"}
		authors := &stubAuthorLookup{}
		loader := NewArtifactLoader(cat, newFakeDigestVerifier(), NewAuthorResolver(authors, nil, nil))

		snap, err := loader.Load(context.Background(), "api@v1")
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if snap.BuilderRisk != 0 || authors.calls != 0 {
			t.Fatalf("expected BuilderRisk=0 and 0 author lookups, got risk=%d calls=%d", snap.BuilderRisk, authors.calls)
		}
	})

	t.Run("propagates missing builder ErrNotFound", func(t *testing.T) {
		cat := newFakeArtifactCatalog()
		cat.artifacts["api@v1"] = domain.ArtifactRecord{ID: "api@v1", Digest: "sha256:api", BuiltBy: "ghost"}
		cat.vulns["sha256:api"] = domain.VulnReport{ArtifactID: "api@v1"}
		loader := NewArtifactLoader(cat, newFakeDigestVerifier(), NewAuthorResolver(&stubAuthorLookup{}, nil, nil))

		if _, err := loader.Load(context.Background(), "api@v1"); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("err = %v, want ErrNotFound", err)
		}
	})

	t.Run("propagates builder lookup backend error", func(t *testing.T) {
		boom := errors.New("directory unavailable")
		cat := newFakeArtifactCatalog()
		cat.artifacts["api@v1"] = domain.ArtifactRecord{ID: "api@v1", Digest: "sha256:api", BuiltBy: "bob"}
		cat.vulns["sha256:api"] = domain.VulnReport{ArtifactID: "api@v1"}
		loader := NewArtifactLoader(cat, newFakeDigestVerifier(), NewAuthorResolver(&stubAuthorLookup{err: boom}, nil, nil))

		if _, err := loader.Load(context.Background(), "api@v1"); !errors.Is(err, boom) {
			t.Fatalf("err = %v, want %v", err, boom)
		}
	})

	t.Run("propagates vuln lookup error", func(t *testing.T) {
		boom := errors.New("scanner down")
		cat := newFakeArtifactCatalog()
		cat.artifacts["api@v1"] = domain.ArtifactRecord{ID: "api@v1", Digest: "sha256:api"}
		cat.vulnErr = boom
		loader := NewArtifactLoader(cat, newFakeDigestVerifier(), nil)

		if _, err := loader.Load(context.Background(), "api@v1"); !errors.Is(err, boom) {
			t.Fatalf("err = %v, want %v", err, boom)
		}
	})

	t.Run("propagates verifier error", func(t *testing.T) {
		boom := errors.New("keystore IO error")
		cat := newFakeArtifactCatalog()
		cat.artifacts["api@v1"] = domain.ArtifactRecord{
			ID: "api@v1", Digest: "sha256:api", KeyID: "releng", Signature: "sig",
		}
		cat.vulns["sha256:api"] = domain.VulnReport{ArtifactID: "api@v1"}
		v := newFakeDigestVerifier()
		v.err = boom
		loader := NewArtifactLoader(cat, v, nil)

		if _, err := loader.Load(context.Background(), "api@v1"); !errors.Is(err, boom) {
			t.Fatalf("err = %v, want %v", err, boom)
		}
	})
}

func TestArtifactLoader_LoadMany_deduplicatesAndRunsConcurrently(t *testing.T) {
	cat := newFakeArtifactCatalog()
	v := newFakeDigestVerifier()
	authors := &stubAuthorLookup{
		profiles: map[domain.AuthorHandle]domain.AuthorProfile{
			"bob": {Handle: "bob", TenureDays: 400, SecurityTrained: false, RecentIncidents: 1},
		},
	}
	v.keys["releng"] = true
	for _, id := range []domain.ArtifactID{"api@v1", "worker@v1"} {
		d := "sha256:" + string(id)
		cat.artifacts[id] = domain.ArtifactRecord{
			ID: id, Digest: d, BuiltBy: "bob", KeyID: "releng", Signature: "sig-" + string(id),
		}
		cat.vulns[d] = domain.VulnReport{ArtifactID: id}
		v.valid["releng:"+d+":sig-"+string(id)] = true
	}

	// Barrier proves the two unique artifacts are fetched concurrently.
	var entered sync.WaitGroup
	entered.Add(2)
	cat.onLookupArt = func(ctx context.Context, _ domain.ArtifactID) {
		entered.Done()
		done := make(chan struct{})
		go func() {
			entered.Wait()
			close(done)
		}()
		select {
		case <-done:
		case <-ctx.Done():
		}
	}

	loader := NewArtifactLoader(cat, v, NewAuthorResolver(authors, nil, nil))
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	got, err := loader.LoadMany(ctx, []domain.ArtifactID{"api@v1", "worker@v1", "api@v1", "worker@v1"})
	if err != nil {
		t.Fatalf("LoadMany: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("len(got) = %d, want 2", len(got))
	}
	if got["api@v1"].BuilderRisk != 75 || got["worker@v1"].BuilderRisk != 75 {
		t.Fatalf("unexpected builder risks: api=%d worker=%d", got["api@v1"].BuilderRisk, got["worker@v1"].BuilderRisk)
	}
	if cat.artCalls["api@v1"] != 1 || cat.artCalls["worker@v1"] != 1 {
		t.Fatalf("expected 1 artifact lookup each, got %v", cat.artCalls)
	}
	if cat.vulnCalls["sha256:api@v1"] != 1 || cat.vulnCalls["sha256:worker@v1"] != 1 {
		t.Fatalf("expected 1 vuln lookup each, got %v", cat.vulnCalls)
	}
	if v.calls != 2 {
		t.Fatalf("expected 2 signature verifications total, got %d", v.calls)
	}
	if authors.byHandle["bob"] != 1 {
		t.Fatalf("expected 1 deduplicated builder lookup for bob across 2 artifacts, got %d", authors.byHandle["bob"])
	}

	// Propagates errors from any unique artifact.
	cat.onLookupArt = nil
	if _, err := loader.LoadMany(context.Background(), []domain.ArtifactID{"api@v1", "missing@v1"}); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("LoadMany missing err = %v, want ErrNotFound", err)
	}
}
