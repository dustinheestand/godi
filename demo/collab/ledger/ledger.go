// Package ledger implements a stateful append-only promotion ledger backed by
// a Store dependency (with zero test-only hooks in production code).
package ledger

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/dustinheestand/godi-demo/domain"
)

var ErrAlreadyPromoted = errors.New("ledger: artifact already promoted to environment")

// RecordInput describes a release promotion write request.
type RecordInput struct {
	Env         domain.Environment
	ArtifactIDs []domain.ArtifactID
	PromotedBy  domain.AuthorHandle
	ApprovedBy  domain.Caller
	TicketID    domain.TicketID
	Now         time.Time
}

// Store is the persistence backend used by Ledger.
type Store interface {
	Append(ctx context.Context, in RecordInput) (domain.PromotionReceipt, error)
	List() []domain.PromotionReceipt
}

// Ledger is a stateful collaborator wrapping a Store backend.
// Store is exported for clean struct construction and treated as immutable.
type Ledger struct {
	Store Store
}

// RecordPromotion records a release promotion via the backing Store.
func (l *Ledger) RecordPromotion(ctx context.Context, in RecordInput) (domain.PromotionReceipt, error) {
	if err := ctx.Err(); err != nil {
		return domain.PromotionReceipt{}, err
	}
	return l.Store.Append(ctx, in)
}

// ListPromotions returns a snapshot of all committed promotion receipts.
func (l *Ledger) ListPromotions() []domain.PromotionReceipt {
	return l.Store.List()
}

type promoKey struct {
	env domain.Environment
	id  domain.ArtifactID
}

// MemoryStore is an in-memory, concurrency-safe Store implementation with
// monotonic versioning and duplicate-promotion conflict checks.
type MemoryStore struct {
	mu       sync.Mutex
	version  int64
	promoted map[promoKey]bool
	records  []domain.PromotionReceipt
}

func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		promoted: make(map[promoKey]bool),
	}
}

func (s *MemoryStore) Append(_ context.Context, in RecordInput) (domain.PromotionReceipt, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	for _, id := range in.ArtifactIDs {
		if s.promoted[promoKey{env: in.Env, id: id}] {
			return domain.PromotionReceipt{}, fmt.Errorf("%w: %s -> %s", ErrAlreadyPromoted, id, in.Env)
		}
	}

	s.version++
	idsCopy := make([]domain.ArtifactID, len(in.ArtifactIDs))
	copy(idsCopy, in.ArtifactIDs)
	for _, id := range idsCopy {
		s.promoted[promoKey{env: in.Env, id: id}] = true
	}

	receipt := domain.PromotionReceipt{
		PromotionID:   fmt.Sprintf("promo-%04d", s.version),
		Env:           in.Env,
		ArtifactIDs:   idsCopy,
		PromotedBy:    in.PromotedBy,
		ApprovedBy:    in.ApprovedBy,
		TicketID:      in.TicketID,
		RecordedAt:    in.Now,
		LedgerVersion: s.version,
	}
	s.records = append(s.records, receipt)
	return receipt, nil
}

func (s *MemoryStore) List() []domain.PromotionReceipt {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]domain.PromotionReceipt, len(s.records))
	copy(out, s.records)
	return out
}
