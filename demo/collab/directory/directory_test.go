package directory_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/go-cmp/cmp"
	"go.uber.org/fx"
	"go.uber.org/fx/fxtest"

	"github.com/dustinheestand/godi/demo/collab/directory"
	"github.com/dustinheestand/godi/demo/collab/directory/directorytest"
	"github.com/dustinheestand/godi/demo/domain"
)

func TestClient_decodesAuthorEmailAndTicketRoute(t *testing.T) {
	dirMod, ctrl := directorytest.Module(t)
	var c *directory.Client
	app := fxtest.New(t, fx.NopLogger, dirMod, fx.Populate(&c))
	app.RequireStart()
	defer app.RequireStop()

	wantAuthor := domain.AuthorProfile{Handle: "alice", TenureDays: 500, RecentIncidents: 1, SecurityTrained: true}
	ctrl.SeedAuthor(wantAuthor)
	ctrl.SeedEmail("alice@example.com", "alice")
	ctrl.SeedTicketRoute("REL-9001", domain.EnvStaging)

	gotAuthor, err := c.LookupAuthor(t.Context(), "alice")
	if err != nil {
		t.Fatalf("LookupAuthor: %v", err)
	}
	if diff := cmp.Diff(wantAuthor, gotAuthor); diff != "" {
		t.Fatalf("AuthorProfile mismatch (-want +got):\n%s", diff)
	}

	gotHandle, err := c.LookupAuthorByEmail(t.Context(), "alice@example.com")
	if err != nil {
		t.Fatalf("LookupAuthorByEmail: %v", err)
	}
	if gotHandle != "alice" {
		t.Fatalf("got handle %q, want alice", gotHandle)
	}

	gotEnv, err := c.LookupTicketEnv(t.Context(), "REL-9001")
	if err != nil {
		t.Fatalf("LookupTicketEnv: %v", err)
	}
	if gotEnv != domain.EnvStaging {
		t.Fatalf("got env %q, want staging", gotEnv)
	}
}

func TestClient_maps404ToErrNotFound(t *testing.T) {
	c, _ := directorytest.New(t)

	if _, err := c.LookupAuthor(t.Context(), "missing"); !errors.Is(err, directory.ErrNotFound) || !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("LookupAuthor err = %v, want ErrNotFound", err)
	}
	if _, err := c.LookupAuthorByEmail(t.Context(), "missing@example.com"); !errors.Is(err, directory.ErrNotFound) {
		t.Fatalf("LookupAuthorByEmail err = %v, want ErrNotFound", err)
	}
	if _, err := c.LookupTicketEnv(t.Context(), "REL-MISSING"); !errors.Is(err, directory.ErrNotFound) {
		t.Fatalf("LookupTicketEnv err = %v, want ErrNotFound", err)
	}
}

func TestClient_handlesUpstreamProtocolAndValidationErrors(t *testing.T) {
	t.Run("non-200 status", func(t *testing.T) {
		c := &directory.Client{
			BaseURL: "http://directory.test",
			Do: func(_ *http.Request) (*http.Response, error) {
				rec := httptest.NewRecorder()
				rec.WriteHeader(http.StatusBadGateway)
				return rec.Result(), nil
			},
		}
		if _, err := c.LookupAuthor(t.Context(), "alice"); err == nil {
			t.Fatal("expected error for HTTP 502")
		}
	})

	t.Run("malformed JSON", func(t *testing.T) {
		c := &directory.Client{
			BaseURL: "http://directory.test",
			Do: func(_ *http.Request) (*http.Response, error) {
				rec := httptest.NewRecorder()
				rec.WriteHeader(http.StatusOK)
				_, _ = rec.WriteString(`{"handle":`)
				return rec.Result(), nil
			},
		}
		if _, err := c.LookupAuthor(t.Context(), "alice"); err == nil {
			t.Fatal("expected error for malformed JSON")
		}
	})

	t.Run("empty handle for email", func(t *testing.T) {
		c := &directory.Client{
			BaseURL: "http://directory.test",
			Do: func(_ *http.Request) (*http.Response, error) {
				rec := httptest.NewRecorder()
				rec.WriteHeader(http.StatusOK)
				_, _ = rec.WriteString(`{"handle":"  "}`)
				return rec.Result(), nil
			},
		}
		if _, err := c.LookupAuthorByEmail(t.Context(), "alice@example.com"); err == nil {
			t.Fatal("expected error for empty handle")
		}
	})

	t.Run("invalid env in ticket route", func(t *testing.T) {
		c := &directory.Client{
			BaseURL: "http://directory.test",
			Do: func(_ *http.Request) (*http.Response, error) {
				rec := httptest.NewRecorder()
				rec.WriteHeader(http.StatusOK)
				_, _ = rec.WriteString(`{"env":"mars"}`)
				return rec.Result(), nil
			},
		}
		if _, err := c.LookupTicketEnv(t.Context(), "REL-1"); err == nil {
			t.Fatal("expected error for invalid env")
		}
	})

	t.Run("invalid base URL", func(t *testing.T) {
		c := &directory.Client{BaseURL: "://bad"}
		if _, err := c.LookupAuthor(t.Context(), "alice"); err == nil {
			t.Fatal("expected error for invalid URL")
		}
	})

	t.Run("transport error propagates", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		c := &directory.Client{
			BaseURL: "http://directory.test",
			Do:      func(r *http.Request) (*http.Response, error) { return nil, r.Context().Err() },
		}
		if _, err := c.LookupAuthor(ctx, "alice"); !errors.Is(err, context.Canceled) {
			t.Fatalf("got err %v, want context.Canceled", err)
		}
	})
}
