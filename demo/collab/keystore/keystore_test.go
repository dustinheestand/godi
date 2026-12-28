package keystore_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"go.uber.org/fx"
	"go.uber.org/fx/fxtest"

	"github.com/dustinheestand/godi/demo/collab/keystore"
	"github.com/dustinheestand/godi/demo/collab/keystore/keystoretest"
)

func staticKeyFile(name string, data []byte) keystore.ReadFileFunc {
	return func(req string) ([]byte, error) {
		if req != name {
			return nil, fs.ErrNotExist
		}
		return data, nil
	}
}

func TestStore_verifiesRealEd25519SignatureFromDisk(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pemBytes, err := keystore.EncodePublicKeyPEM(pub)
	if err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "releng-2026.pub"), pemBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	store := &keystore.Store{ReadFile: keystore.ReadFromFS(os.DirFS(dir))}

	sig := base64.StdEncoding.EncodeToString(ed25519.Sign(priv, []byte("sha256:abc")))
	ok, err := store.VerifyDigest(t.Context(), "releng-2026", "sha256:abc", sig)
	if err != nil || !ok {
		t.Fatalf("VerifyDigest valid = (%v, %v), want (true, nil)", ok, err)
	}

	tampered, err := store.VerifyDigest(t.Context(), "releng-2026", "sha256:tampered", sig)
	if err != nil || tampered {
		t.Fatalf("VerifyDigest tampered = (%v, %v), want (false, nil)", tampered, err)
	}

	badB64, err := store.VerifyDigest(t.Context(), "releng-2026", "sha256:abc", "not-base64!!!")
	if err != nil || badB64 {
		t.Fatalf("VerifyDigest bad base64 = (%v, %v), want (false, nil)", badB64, err)
	}
}

func TestKeystoreModule_wiresFromInjectedReadFile(t *testing.T) {
	ksMod, ctrl := keystoretest.Module(t)
	var store *keystore.Store
	app := fxtest.New(t, fx.NopLogger, ksMod, fx.Populate(&store))
	app.RequireStart()
	defer app.RequireStop()

	sig := ctrl.Sign("releng-2026", "sha256:abc")
	ok, err := store.VerifyDigest(t.Context(), "releng-2026", "sha256:abc", sig)
	if err != nil || !ok {
		t.Fatalf("VerifyDigest = (%v, %v), want (true, nil)", ok, err)
	}
}

func TestStore_handlesUnknownKeysCorruptPEMAndIOErrors(t *testing.T) {
	t.Run("unknown key or traversal", func(t *testing.T) {
		store := &keystore.Store{ReadFile: func(string) ([]byte, error) { return nil, fs.ErrNotExist }}
		for _, id := range []string{"", "../secret", "a/b", "missing-key"} {
			if _, err := store.VerifyDigest(t.Context(), id, "sha256:abc", "sig"); !errors.Is(err, keystore.ErrUnknownKey) {
				t.Fatalf("key %q err = %v, want ErrUnknownKey", id, err)
			}
		}
	})

	t.Run("canceled context", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		store := &keystore.Store{ReadFile: func(string) ([]byte, error) { return nil, fs.ErrNotExist }}
		if _, err := store.VerifyDigest(ctx, "k1", "sha256:abc", "sig"); !errors.Is(err, context.Canceled) {
			t.Fatalf("got err %v, want context.Canceled", err)
		}
	})

	t.Run("filesystem read error", func(t *testing.T) {
		boom := errors.New("disk I/O error")
		store := &keystore.Store{ReadFile: func(string) ([]byte, error) { return nil, boom }}
		if _, err := store.VerifyDigest(t.Context(), "k1", "sha256:abc", "sig"); !errors.Is(err, boom) {
			t.Fatalf("got err %v, want %v", err, boom)
		}
	})

	t.Run("invalid PEM", func(t *testing.T) {
		store := &keystore.Store{ReadFile: staticKeyFile("k1.pub", []byte("not pem"))}
		if _, err := store.VerifyDigest(t.Context(), "k1", "sha256:abc", "sig"); err == nil {
			t.Fatal("expected error for invalid PEM")
		}
	})

	t.Run("invalid DER inside PEM", func(t *testing.T) {
		badPEM := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: []byte("junk")})
		store := &keystore.Store{ReadFile: staticKeyFile("k1.pub", badPEM)}
		if _, err := store.VerifyDigest(t.Context(), "k1", "sha256:abc", "sig"); err == nil {
			t.Fatal("expected error for invalid DER")
		}
	})

	t.Run("non-ed25519 key type", func(t *testing.T) {
		ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		der, err := x509.MarshalPKIXPublicKey(&ecKey.PublicKey)
		if err != nil {
			t.Fatal(err)
		}
		ecPEM := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})
		store := &keystore.Store{ReadFile: staticKeyFile("ec.pub", ecPEM)}
		if _, err := store.VerifyDigest(t.Context(), "ec", "sha256:abc", "sig"); err == nil {
			t.Fatal("expected error for non-ed25519 key")
		}
	})

	t.Run("EncodePublicKeyPEM rejects invalid key length", func(t *testing.T) {
		if _, err := keystore.EncodePublicKeyPEM(ed25519.PublicKey([]byte("short"))); err == nil {
			t.Fatal("expected marshal error for short Ed25519 public key")
		}
	})
}
