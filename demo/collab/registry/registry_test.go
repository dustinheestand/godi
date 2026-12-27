package registry

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/dustinheestand/godi-demo/domain"
)

func TestRegistry_looksUpSeededRecords(t *testing.T) {
	createdAt := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	wantAuthor := domain.AuthorProfile{Handle: "alice", TenureDays: 500, SecurityTrained: true}
	wantArtifact := domain.ArtifactRecord{ID: "api@v1", Digest: "sha256:1", Signed: true, CreatedAt: createdAt}
	wantVuln := domain.VulnReport{ArtifactID: "api@v1", High: 1}
	wantCommit := domain.CommitRecord{SHA: "abc", AuthorEmail: "alice@example.com"}

	mem := NewMemoryStore()
	mem.PutAuthor(wantAuthor)
	mem.PutArtifact(wantArtifact)
	mem.PutVulnReport("sha256:1", wantVuln)
	mem.PutCommit(wantCommit)
	mem.PutEmail("alice@example.com", "alice")
	mem.PutTicketRoute("REL-1", domain.EnvProd)

	reg := &Registry{Store: mem}

	gotAuthor, err := reg.LookupAuthor(t.Context(), "alice")
	if err != nil {
		t.Fatalf("LookupAuthor: %v", err)
	}
	if diff := cmp.Diff(wantAuthor, gotAuthor); diff != "" {
		t.Fatalf("AuthorProfile mismatch (-want +got):\n%s", diff)
	}

	gotArtifact, err := reg.LookupArtifact(t.Context(), "api@v1")
	if err != nil {
		t.Fatalf("LookupArtifact: %v", err)
	}
	if diff := cmp.Diff(wantArtifact, gotArtifact); diff != "" {
		t.Fatalf("ArtifactRecord mismatch (-want +got):\n%s", diff)
	}

	gotVuln, err := reg.LookupVulnReport(t.Context(), "sha256:1")
	if err != nil {
		t.Fatalf("LookupVulnReport: %v", err)
	}
	if diff := cmp.Diff(wantVuln, gotVuln); diff != "" {
		t.Fatalf("VulnReport mismatch (-want +got):\n%s", diff)
	}

	gotCommit, err := reg.LookupCommit(t.Context(), "abc")
	if err != nil {
		t.Fatalf("LookupCommit: %v", err)
	}
	if diff := cmp.Diff(wantCommit, gotCommit); diff != "" {
		t.Fatalf("CommitRecord mismatch (-want +got):\n%s", diff)
	}

	gotHandle, err := reg.LookupAuthorByEmail(t.Context(), "alice@example.com")
	if err != nil {
		t.Fatalf("LookupAuthorByEmail: %v", err)
	}
	if diff := cmp.Diff(domain.AuthorHandle("alice"), gotHandle); diff != "" {
		t.Fatalf("AuthorHandle mismatch (-want +got):\n%s", diff)
	}

	gotEnv, err := reg.LookupTicketEnv(t.Context(), "REL-1")
	if err != nil {
		t.Fatalf("LookupTicketEnv: %v", err)
	}
	if diff := cmp.Diff(domain.EnvProd, gotEnv); diff != "" {
		t.Fatalf("Environment mismatch (-want +got):\n%s", diff)
	}
}

func TestRegistry_missingKeysReturnErrNotFound(t *testing.T) {
	reg := &Registry{Store: NewMemoryStore()}

	if _, err := reg.LookupAuthor(t.Context(), "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("LookupAuthor got err %v, want ErrNotFound", err)
	}
	if _, err := reg.LookupArtifact(t.Context(), "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("LookupArtifact got err %v, want ErrNotFound", err)
	}
	if _, err := reg.LookupVulnReport(t.Context(), "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("LookupVulnReport got err %v, want ErrNotFound", err)
	}
	if _, err := reg.LookupCommit(t.Context(), "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("LookupCommit got err %v, want ErrNotFound", err)
	}
	if _, err := reg.LookupAuthorByEmail(t.Context(), "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("LookupAuthorByEmail got err %v, want ErrNotFound", err)
	}
	if _, err := reg.LookupTicketEnv(t.Context(), "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("LookupTicketEnv got err %v, want ErrNotFound", err)
	}
}

func TestRegistry_cancelledContextShortCircuits(t *testing.T) {
	reg := &Registry{Store: NewMemoryStore()}
	canceledCtx, cancel := context.WithCancel(t.Context())
	cancel()

	if _, err := reg.LookupAuthor(canceledCtx, "alice"); !errors.Is(err, context.Canceled) {
		t.Fatalf("LookupAuthor got err %v, want context.Canceled", err)
	}
	if _, err := reg.LookupArtifact(canceledCtx, "api@v1"); !errors.Is(err, context.Canceled) {
		t.Fatalf("LookupArtifact got err %v, want context.Canceled", err)
	}
	if _, err := reg.LookupVulnReport(canceledCtx, "sha256:1"); !errors.Is(err, context.Canceled) {
		t.Fatalf("LookupVulnReport got err %v, want context.Canceled", err)
	}
	if _, err := reg.LookupCommit(canceledCtx, "abc"); !errors.Is(err, context.Canceled) {
		t.Fatalf("LookupCommit got err %v, want context.Canceled", err)
	}
	if _, err := reg.LookupAuthorByEmail(canceledCtx, "alice@example.com"); !errors.Is(err, context.Canceled) {
		t.Fatalf("LookupAuthorByEmail got err %v, want context.Canceled", err)
	}
	if _, err := reg.LookupTicketEnv(canceledCtx, "REL-1"); !errors.Is(err, context.Canceled) {
		t.Fatalf("LookupTicketEnv got err %v, want context.Canceled", err)
	}
}
