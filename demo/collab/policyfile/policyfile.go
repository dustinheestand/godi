// Package policyfile reads live operational policy configuration (such as the
// production deployment freeze window) from a filesystem via fs.FS.
//
// Reading from fs.FS (e.g. os.DirFS over a mounted ConfigMap directory) allows
// operators to edit freeze.json without restarting the service, while godi's
// per-request singleflight memoization ensures the file is read at most once
// per incoming RPC regardless of how many artifacts are evaluated.
package policyfile

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"time"

	"github.com/dustinheestand/godi/demo/domain"
)

// DefaultFreezePath is the filename read when Store.FreezePath is empty.
const DefaultFreezePath = "freeze.json"

type freezeWire struct {
	Start  time.Time `json:"start"`
	End    time.Time `json:"end"`
	Reason string    `json:"reason"`
}

// Store reads operational policy files from FS.
type Store struct {
	FS         fs.FS
	FreezePath string
}

// ReadFreezeWindow reads and decodes the configured freeze window JSON file.
// If the file does not exist, a zero FreezeWindow (no active freeze) is
// returned with a nil error; unreadable or corrupt files return an error.
func (s *Store) ReadFreezeWindow(ctx context.Context) (domain.FreezeWindow, error) {
	if err := ctx.Err(); err != nil {
		return domain.FreezeWindow{}, err
	}
	path := s.FreezePath
	if path == "" {
		path = DefaultFreezePath
	}
	raw, err := fs.ReadFile(s.FS, path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return domain.FreezeWindow{}, nil
		}
		return domain.FreezeWindow{}, fmt.Errorf("policyfile: reading %q: %w", path, err)
	}

	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var w freezeWire
	if err := dec.Decode(&w); err != nil {
		return domain.FreezeWindow{}, fmt.Errorf("policyfile: decoding %q: %w", path, err)
	}
	return domain.FreezeWindow{
		Start:  w.Start,
		End:    w.End,
		Reason: w.Reason,
	}, nil
}
