// Package policyfiletest wires policyfile.Module() (or a real *policyfile.Store)
// over a controllable in-memory ReadFileFunc alongside a behavioral Controller.
package policyfiletest

import (
	"encoding/json"
	"io/fs"
	"sync"
	"testing"

	"go.uber.org/fx"

	"github.com/dustinheestand/godi/demo/collab/policyfile"
	"github.com/dustinheestand/godi/demo/domain"
)

// Controller drives the freeze.json file seen by a real *policyfile.Store.
type Controller struct {
	mu      sync.Mutex
	data    []byte
	exists  bool
	readErr error
	reads   int
}

// New returns a real *policyfile.Store and its behavioral Controller.
func New(t testing.TB) (*policyfile.Store, *Controller) {
	t.Helper()
	ctrl := &Controller{}
	return &policyfile.Store{
		ReadFile:   ctrl.readFile,
		FreezePath: policyfile.DefaultFreezePath,
	}, ctrl
}

// Module wires policyfile.Module() backed by an in-memory ReadFileFunc and returns its Controller.
func Module(t testing.TB) (fx.Option, *Controller) {
	t.Helper()
	ctrl := &Controller{}
	opt := fx.Options(
		policyfile.Module(),
		fx.Supply(
			policyfile.Config{FreezePath: policyfile.DefaultFreezePath},
			policyfile.ReadFileFunc(ctrl.readFile),
		),
	)
	return opt, ctrl
}

func (c *Controller) SetFreezeWindow(w domain.FreezeWindow) {
	data, err := json.Marshal(w)
	if err != nil {
		panic(err)
	}
	c.SetRawJSON(data)
}

func (c *Controller) SetRawJSON(data []byte) {
	c.mu.Lock()
	c.data = append([]byte(nil), data...)
	c.exists = true
	c.mu.Unlock()
}

func (c *Controller) Clear() {
	c.mu.Lock()
	c.data = nil
	c.exists = false
	c.mu.Unlock()
}

func (c *Controller) FailReads(err error) {
	c.mu.Lock()
	c.readErr = err
	c.mu.Unlock()
}

func (c *Controller) ReadCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.reads
}

func (c *Controller) readFile(name string) ([]byte, error) {
	c.mu.Lock()
	c.reads++
	err := c.readErr
	exists := c.exists
	data := append([]byte(nil), c.data...)
	c.mu.Unlock()

	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	return data, nil
}
