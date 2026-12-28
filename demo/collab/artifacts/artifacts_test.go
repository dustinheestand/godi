package artifacts_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"go.uber.org/fx"
	"go.uber.org/fx/fxtest"

	"github.com/dustinheestand/godi/demo/collab/artifacts"
	"github.com/dustinheestand/godi/demo/collab/artifacts/artifactstest"
	"github.com/dustinheestand/godi/demo/domain"
)

func TestClient_decodesArtifactAndVulnJSON(t *testing.T) {
	artMod, ctrl := artifactstest.Module(t)
	var c *artifacts.Client
	app := fxtest.New(t,
		fx.NopLogger,
		artMod,
		fx.Supply(&http.Client{}),
		fx.Populate(&c),
	)
	app.RequireStart()
	defer app.RequireStop()

	created := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	wantArt := domain.ArtifactRecord{
		ID:        "api@v2.4.0",
		Digest:    "sha256:abc",
		CommitSHA: "deadbeef",
		BuiltBy:   "alice",
		KeyID:     "releng-2026",
		Signature: "c2ln",
		CreatedAt: created,
	}
	wantVuln := domain.VulnReport{ArtifactID: "api@v2.4.0", Critical: 0, High: 1, Medium: 3}
	ctrl.SeedArtifact(wantArt)
	ctrl.SeedVulnReport("sha256:abc", wantVuln)

	gotArt, err := c.LookupArtifact(t.Context(), "api@v2.4.0")
	if err != nil {
		t.Fatalf("LookupArtifact: %v", err)
	}
	if diff := cmp.Diff(wantArt, gotArt); diff != "" {
		t.Fatalf("ArtifactRecord mismatch (-want +got):\n%s", diff)
	}

	gotVuln, err := c.LookupVulnReport(t.Context(), "sha256:abc")
	if err != nil {
		t.Fatalf("LookupVulnReport: %v", err)
	}
	if diff := cmp.Diff(wantVuln, gotVuln); diff != "" {
		t.Fatalf("VulnReport mismatch (-want +got):\n%s", diff)
	}
}

func TestClient_maps404ToErrNotFound(t *testing.T) {
	c, _ := artifactstest.New(t)

	if _, err := c.LookupArtifact(t.Context(), "missing@v1"); !errors.Is(err, artifacts.ErrNotFound) || !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("LookupArtifact err = %v, want ErrNotFound", err)
	}
	if _, err := c.LookupVulnReport(t.Context(), "sha256:missing"); !errors.Is(err, artifacts.ErrNotFound) || !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("LookupVulnReport err = %v, want ErrNotFound", err)
	}
}

func TestClient_handlesHTTPErrorsMalformedJSONAndInvalidURL(t *testing.T) {
	t.Run("non-200 status", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
		}))
		defer ts.Close()
		c := &artifacts.Client{BaseURL: ts.URL, HTTPClient: ts.Client()}
		if _, err := c.LookupArtifact(t.Context(), "api@v1"); err == nil {
			t.Fatal("expected error for HTTP 503")
		}
	})

	t.Run("malformed upstream JSON", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"id":`))
		}))
		defer ts.Close()
		c := &artifacts.Client{BaseURL: ts.URL, HTTPClient: ts.Client()}
		if _, err := c.LookupArtifact(t.Context(), "api@v1"); err == nil {
			t.Fatal("expected error for malformed JSON")
		}
	})

	t.Run("invalid base URL", func(t *testing.T) {
		c := &artifacts.Client{BaseURL: "://bad-url", HTTPClient: &http.Client{}}
		if _, err := c.LookupArtifact(t.Context(), "api@v1"); err == nil {
			t.Fatal("expected error for invalid URL")
		}
	})

	t.Run("canceled context propagates transport error", func(t *testing.T) {
		c, _ := artifactstest.New(t)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := c.LookupArtifact(ctx, "api@v1"); !errors.Is(err, context.Canceled) {
			t.Fatalf("got err %v, want context.Canceled", err)
		}
	})
}
