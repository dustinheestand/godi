// Package keystoretest wires keystore.Module() (or a real *keystore.Store)
// over an in-memory ReadFileFunc with real generated Ed25519 keypairs.
package keystoretest

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"io/fs"
	"strings"
	"sync"
	"testing"

	"go.uber.org/fx"

	"github.com/dustinheestand/godi/demo/collab/keystore"
)

// Controller manages real Ed25519 keypairs and signs digests for tests using
// a real *keystore.Store.
type Controller struct {
	mu      sync.Mutex
	files   map[string][]byte
	privs   map[string]ed25519.PrivateKey
	counts  map[string]int
	readErr error
}

func newController() *Controller {
	return &Controller{
		files:  make(map[string][]byte),
		privs:  make(map[string]ed25519.PrivateKey),
		counts: make(map[string]int),
	}
}

// New returns a real *keystore.Store backed by an in-memory ReadFileFunc and its Controller.
func New(t testing.TB) (*keystore.Store, *Controller) {
	t.Helper()
	ctrl := newController()
	return &keystore.Store{ReadFile: ctrl.readFile}, ctrl
}

// Module wires keystore.Module() backed by an in-memory ReadFileFunc and returns its Controller.
func Module(t testing.TB) (fx.Option, *Controller) {
	t.Helper()
	ctrl := newController()
	opt := fx.Options(
		keystore.Module(),
		fx.Supply(keystore.ReadFileFunc(ctrl.readFile)),
	)
	return opt, ctrl
}

// SeedKey generates a real Ed25519 keypair, stores its PKIX PEM public key at
// <keyID>.pub, and retains the private key for Sign.
func (c *Controller) SeedKey(keyID string) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		panic(err)
	}
	pemBytes, err := keystore.EncodePublicKeyPEM(pub)
	if err != nil {
		panic(err)
	}
	c.mu.Lock()
	c.files[keyID+".pub"] = pemBytes
	c.privs[keyID] = priv
	c.mu.Unlock()
}

// Sign produces a real base64-encoded Ed25519 signature over digest using the
// seeded private key for keyID (auto-seeding keyID if not yet created).
func (c *Controller) Sign(keyID, digest string) string {
	c.mu.Lock()
	priv, ok := c.privs[keyID]
	c.mu.Unlock()
	if !ok {
		c.SeedKey(keyID)
		c.mu.Lock()
		priv = c.privs[keyID]
		c.mu.Unlock()
	}
	return base64.StdEncoding.EncodeToString(ed25519.Sign(priv, []byte(digest)))
}

func (c *Controller) SeedCorruptKey(keyID string, raw []byte) {
	c.mu.Lock()
	c.files[keyID+".pub"] = append([]byte(nil), raw...)
	c.mu.Unlock()
}

func (c *Controller) FailReads(err error) {
	c.mu.Lock()
	c.readErr = err
	c.mu.Unlock()
}

func (c *Controller) LookupCount(keyID string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.counts[keyID]
}

func (c *Controller) readFile(name string) ([]byte, error) {
	keyID := strings.TrimSuffix(name, ".pub")
	c.mu.Lock()
	c.counts[keyID]++
	err := c.readErr
	data, ok := c.files[name]
	c.mu.Unlock()

	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	return append([]byte(nil), data...), nil
}
