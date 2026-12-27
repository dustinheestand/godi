package policyfile_test

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/dustinheestand/godi/demo/collab/policyfile"
	"github.com/dustinheestand/godi/demo/domain"
)

type failingFS struct{ err error }

func (f failingFS) Open(string) (fs.File, error) { return nil, f.err }

func TestStore_readsRealDiskFile(t *testing.T) {
	dir := t.TempDir()
	content := `{"start":"2026-11-28T11:00:00Z","end":"2026-11-28T15:00:00Z","reason":"holiday freeze"}`
	if err := os.WriteFile(filepath.Join(dir, "freeze.json"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	store := &policyfile.Store{FS: os.DirFS(dir)}
	got, err := store.ReadFreezeWindow(t.Context())
	if err != nil {
		t.Fatalf("ReadFreezeWindow: %v", err)
	}
	want := domain.FreezeWindow{
		Start:  time.Date(2026, 11, 28, 11, 0, 0, 0, time.UTC),
		End:    time.Date(2026, 11, 28, 15, 0, 0, 0, time.UTC),
		Reason: "holiday freeze",
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("FreezeWindow mismatch (-want +got):\n%s", diff)
	}
}

func TestStore_missingFileReturnsZeroWindow(t *testing.T) {
	store := &policyfile.Store{FS: fstest.MapFS{}}
	got, err := store.ReadFreezeWindow(t.Context())
	if err != nil {
		t.Fatalf("ReadFreezeWindow: %v", err)
	}
	if diff := cmp.Diff(domain.FreezeWindow{}, got); diff != "" {
		t.Fatalf("FreezeWindow mismatch (-want +got):\n%s", diff)
	}
}

func TestStore_propagatesErrors(t *testing.T) {
	t.Run("canceled context", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		store := &policyfile.Store{FS: fstest.MapFS{}}
		if _, err := store.ReadFreezeWindow(ctx); !errors.Is(err, context.Canceled) {
			t.Fatalf("got err %v, want context.Canceled", err)
		}
	})

	t.Run("filesystem read error", func(t *testing.T) {
		boom := errors.New("permission denied")
		store := &policyfile.Store{FS: failingFS{err: boom}}
		if _, err := store.ReadFreezeWindow(t.Context()); !errors.Is(err, boom) {
			t.Fatalf("got err %v, want %v", err, boom)
		}
	})

	t.Run("corrupt JSON", func(t *testing.T) {
		store := &policyfile.Store{
			FS:         fstest.MapFS{"custom.json": &fstest.MapFile{Data: []byte(`{"start":`)}},
			FreezePath: "custom.json",
		}
		if _, err := store.ReadFreezeWindow(t.Context()); err == nil {
			t.Fatal("expected JSON decode error")
		}
	})
}
