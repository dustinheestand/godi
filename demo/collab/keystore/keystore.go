// Package keystore loads trusted Ed25519 public keys (<key_id>.pub in PKIX PEM
// format) from an fs.FS and cryptographically verifies artifact signatures.
//
// Module asks DI for Config{FS} with zero secret defaults: production supplies
// os.DirFS(...); tests use keystoretest.Module over os.DirFS(t.TempDir()).
package keystore

import (
	"context"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"strings"

	"go.uber.org/fx"
)

// ErrUnknownKey indicates that no trusted public key matches the requested key ID.
var ErrUnknownKey = errors.New("keystore: unknown signing key")

// Config holds the filesystem containing trusted <key_id>.pub PEM files.
type Config struct {
	FS fs.FS
}

// Module provides *Store wired from an injected Config.
func Module() fx.Option {
	return fx.Provide(func(cfg Config) *Store {
		return &Store{FS: cfg.FS}
	})
}

// EncodePublicKeyPEM encodes an Ed25519 public key as a standard PKIX PEM block.
func EncodePublicKeyPEM(pub ed25519.PublicKey) ([]byte, error) {
	if len(pub) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("keystore: invalid ed25519 public key length %d (want %d)", len(pub), ed25519.PublicKeySize)
	}
	der, _ := x509.MarshalPKIXPublicKey(pub)
	return pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}), nil
}

// Store verifies artifact digest signatures against trusted PEM keys on FS.
type Store struct {
	FS fs.FS
}

// VerifyDigest reads <keyID>.pub from FS and verifies the base64-encoded
// Ed25519 signature over digest.
//
//   - Unknown/unsafe keyIDs return (false, ErrUnknownKey).
//   - Malformed base64 or cryptographically invalid signatures return (false, nil).
//   - Corrupt key files on disk or filesystem I/O errors return (false, err).
func (s *Store) VerifyDigest(ctx context.Context, keyID, digest, signatureB64 string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	trimmedID := strings.TrimSpace(keyID)
	filename := trimmedID + ".pub"
	if trimmedID == "" || strings.ContainsAny(trimmedID, `/\`) || !fs.ValidPath(filename) {
		return false, fmt.Errorf("%w: %q", ErrUnknownKey, keyID)
	}

	raw, err := fs.ReadFile(s.FS, filename)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, fmt.Errorf("%w: %q", ErrUnknownKey, keyID)
		}
		return false, fmt.Errorf("keystore: reading key %q: %w", keyID, err)
	}

	block, _ := pem.Decode(raw)
	if block == nil {
		return false, fmt.Errorf("keystore: key %q is not valid PEM", keyID)
	}
	parsed, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return false, fmt.Errorf("keystore: parsing key %q: %w", keyID, err)
	}
	pub, ok := parsed.(ed25519.PublicKey)
	if !ok {
		return false, fmt.Errorf("keystore: key %q is %T, want ed25519.PublicKey", keyID, parsed)
	}

	sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(signatureB64))
	if err != nil || len(sig) != ed25519.SignatureSize {
		return false, nil
	}
	return ed25519.Verify(pub, []byte(digest), sig), nil
}
