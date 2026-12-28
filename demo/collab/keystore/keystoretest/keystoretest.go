// Package keystoretest wires keystore.Module() (or a real *keystore.Store)
// over real PEM key files in t.TempDir() via os.DirFS alongside a behavioral
// Controller.
package keystoretest

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"go.uber.org/fx"

	"github.com/dustinheestand/godi/demo/collab/keystore"
)

// Controller manages real Ed25519 keypairs on disk in t.TempDir() and signs
// digests for tests using a real *keystore.Store.
type Controller struct {
	t   testing.TB
	tfs *testFS
}

func newTestFS(t testing.TB) *testFS {
	t.Helper()
	dir := t.TempDir()
	return &testFS{
		dir:    dir,
		base:   os.DirFS(dir),
		privs:  make(map[string]ed25519.PrivateKey),
		counts: make(map[string]int),
	}
}

// New returns a real *keystore.Store backed by os.DirFS(t.TempDir()) and its Controller.
func New(t testing.TB) (*keystore.Store, *Controller) {
	t.Helper()
	tfs := newTestFS(t)
	return &keystore.Store{FS: tfs}, &Controller{t: t, tfs: tfs}
}

// Module wires keystore.Module() backed by os.DirFS(t.TempDir()) and returns its Controller.
func Module(t testing.TB) (fx.Option, *Controller) {
	t.Helper()
	tfs := newTestFS(t)
	opt := fx.Options(
		keystore.Module(),
		fx.Supply(keystore.Config{FS: tfs}),
	)
	return opt, &Controller{t: t, tfs: tfs}
}

// SeedKey generates a real Ed25519 keypair, writes its PKIX PEM public key to
// <keyID>.pub inside t.TempDir(), and retains the private key for Sign.
func (c *Controller) SeedKey(keyID string) {
	c.t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		c.t.Fatalf("keystoretest.SeedKey: %v", err)
	}
	pemBytes, err := keystore.EncodePublicKeyPEM(pub)
	if err != nil {
		c.t.Fatalf("keystoretest.SeedKey: %v", err)
	}
	c.tfs.mu.Lock()
	defer c.tfs.mu.Unlock()
	if err := os.WriteFile(filepath.Join(c.tfs.dir, keyID+".pub"), pemBytes, 0o600); err != nil {
		c.t.Fatalf("keystoretest.SeedKey: %v", err)
	}
	c.tfs.privs[keyID] = priv
}

// Sign produces a real base64-encoded Ed25519 signature over digest using the
// seeded private key for keyID (auto-seeding keyID if not yet created).
func (c *Controller) Sign(keyID, digest string) string {
	c.t.Helper()
	c.tfs.mu.Lock()
	priv, ok := c.tfs.privs[keyID]
	c.tfs.mu.Unlock()
	if !ok {
		c.SeedKey(keyID)
		c.tfs.mu.Lock()
		priv = c.tfs.privs[keyID]
		c.tfs.mu.Unlock()
	}
	return base64.StdEncoding.EncodeToString(ed25519.Sign(priv, []byte(digest)))
}

func (c *Controller) SeedCorruptKey(keyID string, raw []byte) {
	c.t.Helper()
	c.tfs.mu.Lock()
	defer c.tfs.mu.Unlock()
	if err := os.WriteFile(filepath.Join(c.tfs.dir, keyID+".pub"), raw, 0o600); err != nil {
		c.t.Fatalf("keystoretest.SeedCorruptKey: %v", err)
	}
}

func (c *Controller) FailReads(err error) {
	c.tfs.mu.Lock()
	c.tfs.readErr = err
	c.tfs.mu.Unlock()
}

func (c *Controller) LookupCount(keyID string) int {
	c.tfs.mu.Lock()
	defer c.tfs.mu.Unlock()
	return c.tfs.counts[keyID]
}

type testFS struct {
	dir     string
	base    fs.FS
	mu      sync.Mutex
	privs   map[string]ed25519.PrivateKey
	counts  map[string]int
	readErr error
}

func (f *testFS) Open(name string) (fs.File, error) {
	keyID := strings.TrimSuffix(name, ".pub")
	f.mu.Lock()
	f.counts[keyID]++
	err := f.readErr
	f.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return f.base.Open(name)
}
