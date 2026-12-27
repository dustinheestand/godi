// Package ledger implements a durable, append-only promotion ledger backed by
// a JSONL (newline-delimited JSON) file on disk.
//
// Production code carries zero test-only hooks; ledgertest wires a real
// *Ledger backed by a FileStore in t.TempDir().
package ledger

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/dustinheestand/godi/demo/domain"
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

type receiptLine struct {
	PromotionID   string    `json:"promotion_id"`
	Env           string    `json:"env"`
	ArtifactIDs   []string  `json:"artifact_ids"`
	PromotedBy    string    `json:"promoted_by"`
	ApprovedBy    callerRec `json:"approved_by"`
	TicketID      string    `json:"ticket_id"`
	RecordedAt    time.Time `json:"recorded_at"`
	LedgerVersion int64     `json:"ledger_version"`
}

type callerRec struct {
	Subject string `json:"subject"`
	Team    string `json:"team"`
	IsBot   bool   `json:"is_bot,omitempty"`
}

// FileStore is a durable, concurrency-safe append-only JSONL Store on disk.
// On open, it replays any existing lines to restore monotonic versioning and
// duplicate-promotion conflict checks across restarts.
type FileStore struct {
	path string

	mu       sync.Mutex
	version  int64
	promoted map[promoKey]bool
	records  []domain.PromotionReceipt
}

// OpenFileStore opens (or initializes on first write) an append-only JSONL
// ledger at path, replaying any existing committed receipts from disk.
func OpenFileStore(path string) (*FileStore, error) {
	s := &FileStore{
		path:     path,
		promoted: make(map[promoKey]bool),
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return s, nil
		}
		return nil, fmt.Errorf("ledger: reading %q: %w", path, err)
	}

	sc := bufio.NewScanner(bytes.NewReader(data))
	lineNum := 0
	for sc.Scan() {
		lineNum++
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var rec receiptLine
		if err := json.Unmarshal(line, &rec); err != nil {
			return nil, fmt.Errorf("ledger: corrupt JSONL at %s:%d: %w", path, lineNum, err)
		}
		receipt := rec.toDomain()
		s.records = append(s.records, receipt)
		if receipt.LedgerVersion > s.version {
			s.version = receipt.LedgerVersion
		}
		for _, id := range receipt.ArtifactIDs {
			s.promoted[promoKey{env: receipt.Env, id: id}] = true
		}
	}
	return s, nil
}

func (s *FileStore) Append(_ context.Context, in RecordInput) (domain.PromotionReceipt, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	for _, id := range in.ArtifactIDs {
		if s.promoted[promoKey{env: in.Env, id: id}] {
			return domain.PromotionReceipt{}, fmt.Errorf("%w: %s -> %s", ErrAlreadyPromoted, id, in.Env)
		}
	}

	nextVersion := s.version + 1
	idsCopy := make([]domain.ArtifactID, len(in.ArtifactIDs))
	copy(idsCopy, in.ArtifactIDs)

	receipt := domain.PromotionReceipt{
		PromotionID:   fmt.Sprintf("promo-%04d", nextVersion),
		Env:           in.Env,
		ArtifactIDs:   idsCopy,
		PromotedBy:    in.PromotedBy,
		ApprovedBy:    in.ApprovedBy,
		TicketID:      in.TicketID,
		RecordedAt:    in.Now,
		LedgerVersion: nextVersion,
	}

	raw, err := json.Marshal(toReceiptLine(receipt))
	if err != nil {
		return domain.PromotionReceipt{}, fmt.Errorf("ledger: encoding receipt: %w", err)
	}
	if err := appendLine(s.path, append(raw, '\n')); err != nil {
		return domain.PromotionReceipt{}, err
	}

	s.version = nextVersion
	for _, id := range idsCopy {
		s.promoted[promoKey{env: in.Env, id: id}] = true
	}
	s.records = append(s.records, receipt)
	return receipt, nil
}

func (s *FileStore) List() []domain.PromotionReceipt {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]domain.PromotionReceipt, len(s.records))
	copy(out, s.records)
	return out
}

func appendLine(path string, line []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return fmt.Errorf("ledger: opening %q: %w", path, err)
	}
	_, writeErr := f.Write(line)
	syncErr := f.Sync()
	closeErr := f.Close()
	return errors.Join(writeErr, syncErr, closeErr)
}

func toReceiptLine(r domain.PromotionReceipt) receiptLine {
	ids := make([]string, len(r.ArtifactIDs))
	for i, id := range r.ArtifactIDs {
		ids[i] = string(id)
	}
	return receiptLine{
		PromotionID: r.PromotionID,
		Env:         string(r.Env),
		ArtifactIDs: ids,
		PromotedBy:  string(r.PromotedBy),
		ApprovedBy: callerRec{
			Subject: r.ApprovedBy.Subject,
			Team:    r.ApprovedBy.Team,
			IsBot:   r.ApprovedBy.IsBot,
		},
		TicketID:      string(r.TicketID),
		RecordedAt:    r.RecordedAt,
		LedgerVersion: r.LedgerVersion,
	}
}

func (r receiptLine) toDomain() domain.PromotionReceipt {
	ids := make([]domain.ArtifactID, len(r.ArtifactIDs))
	for i, id := range r.ArtifactIDs {
		ids[i] = domain.ArtifactID(id)
	}
	return domain.PromotionReceipt{
		PromotionID: r.PromotionID,
		Env:         domain.Environment(r.Env),
		ArtifactIDs: ids,
		PromotedBy:  domain.AuthorHandle(r.PromotedBy),
		ApprovedBy: domain.Caller{
			Subject: r.ApprovedBy.Subject,
			Team:    r.ApprovedBy.Team,
			IsBot:   r.ApprovedBy.IsBot,
		},
		TicketID:      domain.TicketID(r.TicketID),
		RecordedAt:    r.RecordedAt,
		LedgerVersion: r.LedgerVersion,
	}
}
