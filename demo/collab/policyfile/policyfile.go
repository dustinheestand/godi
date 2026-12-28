// Package policyfile reads live operational policy configuration (such as the
// production deployment freeze window) from an fs.FS.
//
// Module asks DI for Config{FS, FreezePath} with zero secret defaults:
// production supplies os.DirFS(...) and DefaultFreezePath; tests use
// policyfiletest.Module over os.DirFS(t.TempDir()).
package policyfile

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"

	"go.uber.org/fx"

	"github.com/dustinheestand/godi/demo/domain"
)

// DefaultFreezePath is the standard freeze policy filename supplied in production.
const DefaultFreezePath = "freeze.json"

// Config holds the filesystem and filename for the freeze window JSON policy file.
type Config struct {
	FS         fs.FS
	FreezePath string
}

// Module provides *Store wired from an injected Config.
func Module() fx.Option {
	return fx.Provide(func(cfg Config) *Store {
		return &Store{FS: cfg.FS, FreezePath: cfg.FreezePath}
	})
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
	raw, err := fs.ReadFile(s.FS, s.FreezePath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return domain.FreezeWindow{}, nil
		}
		return domain.FreezeWindow{}, fmt.Errorf("policyfile: reading %q: %w", s.FreezePath, err)
	}

	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var w domain.FreezeWindow
	if err := dec.Decode(&w); err != nil {
		return domain.FreezeWindow{}, fmt.Errorf("policyfile: decoding %q: %w", s.FreezePath, err)
	}
	return w, nil
}
