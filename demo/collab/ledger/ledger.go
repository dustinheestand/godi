// Package ledger implements a durable, append-only promotion ledger backed by
// a JSONL (newline-delimited JSON) file on disk.
//
// Production code carries zero test-only hooks; ledgertest wires a real
// *Ledger in t.TempDir() via Ledger.WriteLine.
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

type promoKey struct {
	env domain.Environment
	id  domain.ArtifactID
}

// Ledger is a durable, concurrency-safe append-only JSONL promotion ledger on
// disk. On Open, it replays existing lines to restore monotonic versioning and
// duplicate-promotion conflict checks across restarts.
//
// WriteLine optionally overrides how each encoded JSONL line is persisted;
// when nil, Ledger appends and fsyncs directly to the backing file via AppendLine.
type Ledger struct {
	WriteLine func(path string, line []byte) error

	path     string
	mu       sync.Mutex
	version  int64
	promoted map[promoKey]bool
	records  []domain.PromotionReceipt
}

// Open opens (or initializes on first write) an append-only JSONL ledger at
// path, replaying any existing committed receipts from disk.
func Open(path string) (*Ledger, error) {
	l := &Ledger{
		path:     path,
		promoted: make(map[promoKey]bool),
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return l, nil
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
		var receipt domain.PromotionReceipt
		if err := json.Unmarshal(line, &receipt); err != nil {
			return nil, fmt.Errorf("ledger: corrupt JSONL at %s:%d: %w", path, lineNum, err)
		}
		l.records = append(l.records, receipt)
		if receipt.LedgerVersion > l.version {
			l.version = receipt.LedgerVersion
		}
		for _, id := range receipt.ArtifactIDs {
			l.promoted[promoKey{env: receipt.Env, id: id}] = true
		}
	}
	return l, nil
}

// RecordPromotion checks for duplicate promotions, encodes and persists the
// receipt as a JSONL line, and returns the committed PromotionReceipt.
func (l *Ledger) RecordPromotion(ctx context.Context, in RecordInput) (domain.PromotionReceipt, error) {
	if err := ctx.Err(); err != nil {
		return domain.PromotionReceipt{}, err
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	if l.promoted == nil {
		l.promoted = make(map[promoKey]bool)
	}
	for _, id := range in.ArtifactIDs {
		if l.promoted[promoKey{env: in.Env, id: id}] {
			return domain.PromotionReceipt{}, fmt.Errorf("%w: %s -> %s", ErrAlreadyPromoted, id, in.Env)
		}
	}

	nextVersion := l.version + 1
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

	raw, err := json.Marshal(receipt)
	if err != nil {
		return domain.PromotionReceipt{}, fmt.Errorf("ledger: encoding receipt: %w", err)
	}
	writeLine := l.WriteLine
	if writeLine == nil {
		writeLine = AppendLine
	}
	if err := writeLine(l.path, append(raw, '\n')); err != nil {
		return domain.PromotionReceipt{}, err
	}

	l.version = nextVersion
	for _, id := range idsCopy {
		l.promoted[promoKey{env: in.Env, id: id}] = true
	}
	l.records = append(l.records, receipt)
	return receipt, nil
}

// ListPromotions returns a snapshot of all committed promotion receipts.
func (l *Ledger) ListPromotions() []domain.PromotionReceipt {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]domain.PromotionReceipt, len(l.records))
	copy(out, l.records)
	return out
}

// AppendLine appends line to path and fsyncs the file before closing.
func AppendLine(path string, line []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return fmt.Errorf("ledger: opening %q: %w", path, err)
	}
	_, writeErr := f.Write(line)
	syncErr := f.Sync()
	closeErr := f.Close()
	return errors.Join(writeErr, syncErr, closeErr)
}
