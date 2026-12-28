package policyfile_test

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"go.uber.org/fx"
	"go.uber.org/fx/fxtest"

	"github.com/dustinheestand/godi/demo/collab/policyfile"
	"github.com/dustinheestand/godi/demo/collab/policyfile/policyfiletest"
	"github.com/dustinheestand/godi/demo/domain"
)

func TestStore_readsRealDiskFile(t *testing.T) {
	dir := t.TempDir()
	content := `{"start":"2026-11-28T11:00:00Z","end":"2026-11-28T15:00:00Z","reason":"holiday freeze"}`
	if err := os.WriteFile(filepath.Join(dir, policyfile.DefaultFreezePath), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	store := &policyfile.Store{
		ReadFile:   policyfile.ReadFromFS(os.DirFS(dir)),
		FreezePath: policyfile.DefaultFreezePath,
	}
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

func TestPolicyFileModule_wiresFromInjectedCollaborators(t *testing.T) {
	pfMod, ctrl := policyfiletest.Module(t)
	var store *policyfile.Store
	app := fxtest.New(t, fx.NopLogger, pfMod, fx.Populate(&store))
	app.RequireStart()
	defer app.RequireStop()

	want := domain.FreezeWindow{
		Start:  time.Date(2026, 11, 28, 11, 0, 0, 0, time.UTC),
		End:    time.Date(2026, 11, 28, 15, 0, 0, 0, time.UTC),
		Reason: "holiday freeze",
	}
	ctrl.SetFreezeWindow(want)
	got, err := store.ReadFreezeWindow(t.Context())
	if err != nil {
		t.Fatalf("ReadFreezeWindow: %v", err)
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("FreezeWindow mismatch (-want +got):\n%s", diff)
	}
}

func TestStore_missingFileReturnsZeroWindow(t *testing.T) {
	store := &policyfile.Store{
		ReadFile:   func(string) ([]byte, error) { return nil, fs.ErrNotExist },
		FreezePath: policyfile.DefaultFreezePath,
	}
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
		store := &policyfile.Store{
			ReadFile:   func(string) ([]byte, error) { return nil, fs.ErrNotExist },
			FreezePath: policyfile.DefaultFreezePath,
		}
		if _, err := store.ReadFreezeWindow(ctx); !errors.Is(err, context.Canceled) {
			t.Fatalf("got err %v, want context.Canceled", err)
		}
	})

	t.Run("filesystem read error", func(t *testing.T) {
		boom := errors.New("permission denied")
		store := &policyfile.Store{
			ReadFile:   func(string) ([]byte, error) { return nil, boom },
			FreezePath: policyfile.DefaultFreezePath,
		}
		if _, err := store.ReadFreezeWindow(t.Context()); !errors.Is(err, boom) {
			t.Fatalf("got err %v, want %v", err, boom)
		}
	})

	t.Run("corrupt JSON", func(t *testing.T) {
		store := &policyfile.Store{
			ReadFile:   func(string) ([]byte, error) { return []byte(`{"start":`), nil },
			FreezePath: "custom.json",
		}
		if _, err := store.ReadFreezeWindow(t.Context()); err == nil {
			t.Fatal("expected JSON decode error")
		}
	})
}
