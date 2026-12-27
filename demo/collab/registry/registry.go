// Package registry implements a stateful collaborator storing authors,
// artifacts, vulnerability reports, and commit/directory metadata.
//
// Registry depends on a real Store backend (exported, immutable by convention)
// with zero test-only hooks in production code. In tests, registrytest wires a
// real *Registry with a private controllable Store implementation.
package registry

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/dustinheestand/godi-demo/domain"
)

var ErrNotFound = errors.New("registry: not found")

// Store is the backing storage / RPC dependency that Registry reads from.
type Store interface {
	GetAuthor(ctx context.Context, handle domain.AuthorHandle) (domain.AuthorProfile, error)
	GetArtifact(ctx context.Context, id domain.ArtifactID) (domain.ArtifactRecord, error)
	GetVulnReport(ctx context.Context, digest string) (domain.VulnReport, error)
	GetCommit(ctx context.Context, sha domain.CommitSHA) (domain.CommitRecord, error)
	GetAuthorByEmail(ctx context.Context, email string) (domain.AuthorHandle, error)
	GetTicketEnv(ctx context.Context, ticketID domain.TicketID) (domain.Environment, error)
}

// Registry is a stateful collaborator wrapping a Store backend.
// Store is exported for clean struct construction and treated as immutable.
type Registry struct {
	Store Store
}

func (r *Registry) LookupAuthor(ctx context.Context, handle domain.AuthorHandle) (domain.AuthorProfile, error) {
	if err := ctx.Err(); err != nil {
		return domain.AuthorProfile{}, err
	}
	return r.Store.GetAuthor(ctx, handle)
}

func (r *Registry) LookupArtifact(ctx context.Context, id domain.ArtifactID) (domain.ArtifactRecord, error) {
	if err := ctx.Err(); err != nil {
		return domain.ArtifactRecord{}, err
	}
	return r.Store.GetArtifact(ctx, id)
}

func (r *Registry) LookupVulnReport(ctx context.Context, digest string) (domain.VulnReport, error) {
	if err := ctx.Err(); err != nil {
		return domain.VulnReport{}, err
	}
	return r.Store.GetVulnReport(ctx, digest)
}

func (r *Registry) LookupCommit(ctx context.Context, sha domain.CommitSHA) (domain.CommitRecord, error) {
	if err := ctx.Err(); err != nil {
		return domain.CommitRecord{}, err
	}
	return r.Store.GetCommit(ctx, sha)
}

func (r *Registry) LookupAuthorByEmail(ctx context.Context, email string) (domain.AuthorHandle, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return r.Store.GetAuthorByEmail(ctx, email)
}

func (r *Registry) LookupTicketEnv(ctx context.Context, ticketID domain.TicketID) (domain.Environment, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return r.Store.GetTicketEnv(ctx, ticketID)
}

// MemoryStore is an in-memory Store implementation suitable for demos and
// standalone local runs.
type MemoryStore struct {
	mu           sync.RWMutex
	authors      map[domain.AuthorHandle]domain.AuthorProfile
	artifacts    map[domain.ArtifactID]domain.ArtifactRecord
	vulns        map[string]domain.VulnReport
	commits      map[domain.CommitSHA]domain.CommitRecord
	emails       map[string]domain.AuthorHandle
	ticketRoutes map[domain.TicketID]domain.Environment
}

func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		authors:      make(map[domain.AuthorHandle]domain.AuthorProfile),
		artifacts:    make(map[domain.ArtifactID]domain.ArtifactRecord),
		vulns:        make(map[string]domain.VulnReport),
		commits:      make(map[domain.CommitSHA]domain.CommitRecord),
		emails:       make(map[string]domain.AuthorHandle),
		ticketRoutes: make(map[domain.TicketID]domain.Environment),
	}
}

func (s *MemoryStore) PutAuthor(p domain.AuthorProfile) {
	s.mu.Lock()
	s.authors[p.Handle] = p
	s.mu.Unlock()
}

func (s *MemoryStore) PutArtifact(a domain.ArtifactRecord) {
	s.mu.Lock()
	s.artifacts[a.ID] = a
	s.mu.Unlock()
}

func (s *MemoryStore) PutVulnReport(digest string, rep domain.VulnReport) {
	s.mu.Lock()
	s.vulns[digest] = rep
	s.mu.Unlock()
}

func (s *MemoryStore) PutCommit(c domain.CommitRecord) {
	s.mu.Lock()
	s.commits[c.SHA] = c
	s.mu.Unlock()
}

func (s *MemoryStore) PutEmail(email string, handle domain.AuthorHandle) {
	s.mu.Lock()
	s.emails[email] = handle
	s.mu.Unlock()
}

func (s *MemoryStore) PutTicketRoute(ticketID domain.TicketID, env domain.Environment) {
	s.mu.Lock()
	s.ticketRoutes[ticketID] = env
	s.mu.Unlock()
}

func (s *MemoryStore) GetAuthor(_ context.Context, handle domain.AuthorHandle) (domain.AuthorProfile, error) {
	s.mu.RLock()
	p, ok := s.authors[handle]
	s.mu.RUnlock()
	if !ok {
		return domain.AuthorProfile{}, fmt.Errorf("%w: author %q", ErrNotFound, handle)
	}
	return p, nil
}

func (s *MemoryStore) GetArtifact(_ context.Context, id domain.ArtifactID) (domain.ArtifactRecord, error) {
	s.mu.RLock()
	a, ok := s.artifacts[id]
	s.mu.RUnlock()
	if !ok {
		return domain.ArtifactRecord{}, fmt.Errorf("%w: artifact %q", ErrNotFound, id)
	}
	return a, nil
}

func (s *MemoryStore) GetVulnReport(_ context.Context, digest string) (domain.VulnReport, error) {
	s.mu.RLock()
	rep, ok := s.vulns[digest]
	s.mu.RUnlock()
	if !ok {
		return domain.VulnReport{}, fmt.Errorf("%w: vuln report for digest %q", ErrNotFound, digest)
	}
	return rep, nil
}

func (s *MemoryStore) GetCommit(_ context.Context, sha domain.CommitSHA) (domain.CommitRecord, error) {
	s.mu.RLock()
	c, ok := s.commits[sha]
	s.mu.RUnlock()
	if !ok {
		return domain.CommitRecord{}, fmt.Errorf("%w: commit %q", ErrNotFound, sha)
	}
	return c, nil
}

func (s *MemoryStore) GetAuthorByEmail(_ context.Context, email string) (domain.AuthorHandle, error) {
	s.mu.RLock()
	h, ok := s.emails[email]
	s.mu.RUnlock()
	if !ok {
		return "", fmt.Errorf("%w: email %q", ErrNotFound, email)
	}
	return h, nil
}

func (s *MemoryStore) GetTicketEnv(_ context.Context, ticketID domain.TicketID) (domain.Environment, error) {
	s.mu.RLock()
	env, ok := s.ticketRoutes[ticketID]
	s.mu.RUnlock()
	if !ok {
		return "", fmt.Errorf("%w: ticket route %q", ErrNotFound, ticketID)
	}
	return env, nil
}
