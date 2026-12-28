// Package artifactstest wires artifacts.Module() (or a real *artifacts.Client)
// over an in-process HTTP+JSON RoundTripper alongside a behavioral Controller
// (zero mocks, zero sockets, exercises real URL building, JSON encoding/decoding,
// and status codes).
package artifactstest

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"go.uber.org/fx"

	"github.com/dustinheestand/godi/demo/collab/artifacts"
	"github.com/dustinheestand/godi/demo/domain"
)

// Controller seeds upstream JSON data, injects transport failures, and records
// lookup counts for a real *artifacts.Client in tests.
type Controller struct {
	srv *fakeServer
}

func newFakeServer() *fakeServer {
	return &fakeServer{
		artifacts: make(map[domain.ArtifactID]domain.ArtifactRecord),
		vulns:     make(map[string]domain.VulnReport),
		artCounts: make(map[domain.ArtifactID]int),
		vlnCounts: make(map[string]int),
	}
}

// New returns a real *artifacts.Client backed by an in-process HTTP+JSON
// transport and its behavioral Controller.
func New(t testing.TB) (*artifacts.Client, *Controller) {
	t.Helper()
	srv := newFakeServer()
	client := &artifacts.Client{
		BaseURL: "http://artifacts.test",
		Do:      (&http.Client{Transport: srv}).Do,
	}
	return client, &Controller{srv: srv}
}

// Module wires artifacts.Module() over an in-process HTTP+JSON transport and
// returns its behavioral Controller.
func Module(t testing.TB) (fx.Option, *Controller) {
	t.Helper()
	srv := newFakeServer()
	opt := fx.Options(
		artifacts.Module(),
		fx.Supply(
			artifacts.Config{BaseURL: "http://artifacts.test"},
			artifacts.DoFunc((&http.Client{Transport: srv}).Do),
		),
	)
	return opt, &Controller{srv: srv}
}

func (c *Controller) SeedArtifact(a domain.ArtifactRecord) {
	c.srv.mu.Lock()
	c.srv.artifacts[a.ID] = a
	c.srv.mu.Unlock()
}

func (c *Controller) SeedVulnReport(digest string, rep domain.VulnReport) {
	c.srv.mu.Lock()
	c.srv.vulns[digest] = rep
	c.srv.mu.Unlock()
}

func (c *Controller) FailArtifactLookups(err error) {
	c.srv.mu.Lock()
	c.srv.artErr = err
	c.srv.mu.Unlock()
}

func (c *Controller) FailVulnLookups(err error) {
	c.srv.mu.Lock()
	c.srv.vlnErr = err
	c.srv.mu.Unlock()
}

func (c *Controller) SetLookupDelay(d time.Duration) {
	c.srv.mu.Lock()
	c.srv.delay = d
	c.srv.mu.Unlock()
}

func (c *Controller) ArtifactLookupCount(id domain.ArtifactID) int {
	c.srv.mu.Lock()
	defer c.srv.mu.Unlock()
	return c.srv.artCounts[id]
}

func (c *Controller) VulnLookupCount(digest string) int {
	c.srv.mu.Lock()
	defer c.srv.mu.Unlock()
	return c.srv.vlnCounts[digest]
}

type fakeServer struct {
	mu        sync.Mutex
	delay     time.Duration
	artifacts map[domain.ArtifactID]domain.ArtifactRecord
	vulns     map[string]domain.VulnReport
	artErr    error
	vlnErr    error
	artCounts map[domain.ArtifactID]int
	vlnCounts map[string]int
}

func (s *fakeServer) waitDelay(ctx context.Context) error {
	s.mu.Lock()
	d := s.delay
	s.mu.Unlock()
	if d <= 0 {
		return nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *fakeServer) RoundTrip(r *http.Request) (*http.Response, error) {
	if err := r.Context().Err(); err != nil {
		return nil, err
	}

	rawPath := r.URL.EscapedPath()
	switch {
	case strings.HasPrefix(rawPath, "/v1/artifacts/"):
		idStr, err := url.PathUnescape(strings.TrimPrefix(rawPath, "/v1/artifacts/"))
		if err != nil {
			return nil, err
		}
		id := domain.ArtifactID(idStr)
		s.mu.Lock()
		s.artCounts[id]++
		injectErr := s.artErr
		art, ok := s.artifacts[id]
		s.mu.Unlock()
		if injectErr != nil {
			return nil, injectErr
		}
		if err := s.waitDelay(r.Context()); err != nil {
			return nil, err
		}
		rec := httptest.NewRecorder()
		if !ok {
			rec.WriteHeader(http.StatusNotFound)
			return rec.Result(), nil
		}
		rec.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(rec).Encode(art)
		return rec.Result(), nil

	case strings.HasPrefix(rawPath, "/v1/scans/"):
		digest, err := url.PathUnescape(strings.TrimPrefix(rawPath, "/v1/scans/"))
		if err != nil {
			return nil, err
		}
		s.mu.Lock()
		s.vlnCounts[digest]++
		injectErr := s.vlnErr
		rep, ok := s.vulns[digest]
		s.mu.Unlock()
		if injectErr != nil {
			return nil, injectErr
		}
		if err := s.waitDelay(r.Context()); err != nil {
			return nil, err
		}
		rec := httptest.NewRecorder()
		if !ok {
			rec.WriteHeader(http.StatusNotFound)
			return rec.Result(), nil
		}
		rec.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(rec).Encode(map[string]any{
			"artifact_id": rep.ArtifactID,
			"findings": map[string]int{
				"critical": rep.Critical,
				"high":     rep.High,
				"medium":   rep.Medium,
			},
		})
		return rec.Result(), nil

	default:
		rec := httptest.NewRecorder()
		rec.WriteHeader(http.StatusNotFound)
		return rec.Result(), nil
	}
}
