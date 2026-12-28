// Package policyfile reads live operational policy configuration (such as the
// production deployment freeze window) via an injected ReadFileFunc.
//
// Module asks DI for Config and ReadFileFunc with zero secret defaults:
// production supplies Config{FreezePath: DefaultFreezePath} and
// ReadFromFS(os.DirFS(...)); tests use policyfiletest.Module.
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

// Config holds the filename of the freeze window JSON policy file.
type Config struct {
	FreezePath string
}

// ReadFileFunc reads a named policy file (returning fs.ErrNotExist when absent).
type ReadFileFunc func(name string) ([]byte, error)

// ReadFromFS adapts an fs.FS (e.g. os.DirFS) into a ReadFileFunc.
func ReadFromFS(fsys fs.FS) ReadFileFunc {
	return func(name string) ([]byte, error) {
		return fs.ReadFile(fsys, name)
	}
}

type moduleIn struct {
	fx.In

	Config   Config
	ReadFile ReadFileFunc
}

// Module provides *Store wired from injected Config and ReadFileFunc.
func Module() fx.Option {
	return fx.Provide(func(in moduleIn) *Store {
		return &Store{ReadFile: in.ReadFile, FreezePath: in.Config.FreezePath}
	})
}

// Store reads operational policy files via ReadFile.
type Store struct {
	ReadFile   ReadFileFunc
	FreezePath string
}

// ReadFreezeWindow reads and decodes the configured freeze window JSON file.
// If the file does not exist, a zero FreezeWindow (no active freeze) is
// returned with a nil error; unreadable or corrupt files return an error.
func (s *Store) ReadFreezeWindow(ctx context.Context) (domain.FreezeWindow, error) {
	if err := ctx.Err(); err != nil {
		return domain.FreezeWindow{}, err
	}
	raw, err := s.ReadFile(s.FreezePath)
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
