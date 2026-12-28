// Package policyfiletest wires policyfile.Module() (or a real *policyfile.Store)
// over a real freeze.json file in t.TempDir() via os.DirFS alongside a
// behavioral Controller.
package policyfiletest

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"go.uber.org/fx"

	"github.com/dustinheestand/godi/demo/collab/policyfile"
	"github.com/dustinheestand/godi/demo/domain"
)

// Controller drives the freeze.json file on disk in t.TempDir() seen by a real
// *policyfile.Store.
type Controller struct {
	t   testing.TB
	tfs *testFS
}

func newTestFS(t testing.TB) *testFS {
	t.Helper()
	dir := t.TempDir()
	return &testFS{
		dir:  dir,
		base: os.DirFS(dir),
	}
}

// New returns a real *policyfile.Store backed by os.DirFS(t.TempDir()) and its Controller.
func New(t testing.TB) (*policyfile.Store, *Controller) {
	t.Helper()
	tfs := newTestFS(t)
	return &policyfile.Store{
		FS:         tfs,
		FreezePath: policyfile.DefaultFreezePath,
	}, &Controller{t: t, tfs: tfs}
}

// Module wires policyfile.Module() backed by os.DirFS(t.TempDir()) and returns its Controller.
func Module(t testing.TB) (fx.Option, *Controller) {
	t.Helper()
	tfs := newTestFS(t)
	opt := fx.Options(
		policyfile.Module(),
		fx.Supply(policyfile.Config{
			FS:         tfs,
			FreezePath: policyfile.DefaultFreezePath,
		}),
	)
	return opt, &Controller{t: t, tfs: tfs}
}

func (c *Controller) SetFreezeWindow(w domain.FreezeWindow) {
	c.t.Helper()
	data, err := json.Marshal(w)
	if err != nil {
		c.t.Fatalf("policyfiletest.SetFreezeWindow: %v", err)
	}
	c.SetRawJSON(data)
}

func (c *Controller) SetRawJSON(data []byte) {
	c.t.Helper()
	c.tfs.mu.Lock()
	defer c.tfs.mu.Unlock()
	if err := os.WriteFile(filepath.Join(c.tfs.dir, policyfile.DefaultFreezePath), data, 0o600); err != nil {
		c.t.Fatalf("policyfiletest.SetRawJSON: %v", err)
	}
}

func (c *Controller) Clear() {
	c.t.Helper()
	c.tfs.mu.Lock()
	defer c.tfs.mu.Unlock()
	if err := os.Remove(filepath.Join(c.tfs.dir, policyfile.DefaultFreezePath)); err != nil && !errors.Is(err, os.ErrNotExist) {
		c.t.Fatalf("policyfiletest.Clear: %v", err)
	}
}

func (c *Controller) FailReads(err error) {
	c.tfs.mu.Lock()
	c.tfs.readErr = err
	c.tfs.mu.Unlock()
}

func (c *Controller) ReadCount() int {
	c.tfs.mu.Lock()
	defer c.tfs.mu.Unlock()
	return c.tfs.reads
}

type testFS struct {
	dir     string
	base    fs.FS
	mu      sync.Mutex
	readErr error
	reads   int
}

func (f *testFS) Open(name string) (fs.File, error) {
	f.mu.Lock()
	f.reads++
	err := f.readErr
	f.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return f.base.Open(name)
}
