// Package keystoretest wires a real *keystore.Store over a controllable
// in-memory fs.FS with real generated Ed25519 keypairs.
package keystoretest

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"io/fs"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/dustinheestand/godi/demo/collab/keystore"
)

// Controller manages real Ed25519 keypairs and signs digests for tests using
// a real *keystore.Store.
type Controller struct {
	tfs *testFS
}

// New returns a real *keystore.Store backed by a controllable fs.FS and its Controller.
func New(t testing.TB) (*keystore.Store, *Controller) {
	t.Helper()
	tfs := &testFS{
		files:  make(map[string][]byte),
		privs:  make(map[string]ed25519.PrivateKey),
		counts: make(map[string]int),
	}
	return &keystore.Store{FS: tfs}, &Controller{tfs: tfs}
}

// SeedKey generates a real Ed25519 keypair, writes its PKIX PEM public key to
// <keyID>.pub on the store's fs.FS, and retains the private key for Sign.
func (c *Controller) SeedKey(keyID string) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		panic(err)
	}
	pemBytes, err := keystore.EncodePublicKeyPEM(pub)
	if err != nil {
		panic(err)
	}
	c.tfs.mu.Lock()
	c.tfs.files[keyID+".pub"] = pemBytes
	c.tfs.privs[keyID] = priv
	c.tfs.mu.Unlock()
}

// Sign produces a real base64-encoded Ed25519 signature over digest using the
// seeded private key for keyID (auto-seeding keyID if not yet created).
func (c *Controller) Sign(keyID, digest string) string {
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
	c.tfs.mu.Lock()
	c.tfs.files[keyID+".pub"] = append([]byte(nil), raw...)
	c.tfs.mu.Unlock()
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
	mu      sync.Mutex
	files   map[string][]byte
	privs   map[string]ed25519.PrivateKey
	counts  map[string]int
	readErr error
}

func (f *testFS) Open(name string) (fs.File, error) {
	keyID := strings.TrimSuffix(name, ".pub")
	f.mu.Lock()
	f.counts[keyID]++
	err := f.readErr
	data, ok := f.files[name]
	f.mu.Unlock()

	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	return fstest.MapFS{name: &fstest.MapFile{Data: append([]byte(nil), data...)}}.Open(name)
}
