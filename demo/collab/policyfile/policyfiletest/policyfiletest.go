// Package policyfiletest wires a real *policyfile.Store over a controllable
// in-memory fs.FS alongside a behavioral Controller.
package policyfiletest

import (
	"encoding/json"
	"io/fs"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/dustinheestand/godi/demo/collab/policyfile"
	"github.com/dustinheestand/godi/demo/domain"
)

// Controller drives the freeze.json file seen by a real *policyfile.Store.
type Controller struct {
	tfs *testFS
}

// New returns a real *policyfile.Store and its behavioral Controller.
func New(t testing.TB) (*policyfile.Store, *Controller) {
	t.Helper()
	tfs := &testFS{}
	return &policyfile.Store{FS: tfs}, &Controller{tfs: tfs}
}

func (c *Controller) SetFreezeWindow(w domain.FreezeWindow) {
	data, err := json.Marshal(map[string]any{
		"start":  w.Start,
		"end":    w.End,
		"reason": w.Reason,
	})
	if err != nil {
		panic(err)
	}
	c.SetRawJSON(data)
}

func (c *Controller) SetRawJSON(data []byte) {
	c.tfs.mu.Lock()
	c.tfs.data = append([]byte(nil), data...)
	c.tfs.exists = true
	c.tfs.mu.Unlock()
}

func (c *Controller) Clear() {
	c.tfs.mu.Lock()
	c.tfs.data = nil
	c.tfs.exists = false
	c.tfs.mu.Unlock()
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
	mu      sync.Mutex
	data    []byte
	exists  bool
	readErr error
	reads   int
}

func (f *testFS) Open(name string) (fs.File, error) {
	f.mu.Lock()
	f.reads++
	err := f.readErr
	exists := f.exists
	data := append([]byte(nil), f.data...)
	f.mu.Unlock()

	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	return fstest.MapFS{name: &fstest.MapFile{Data: data}}.Open(name)
}
