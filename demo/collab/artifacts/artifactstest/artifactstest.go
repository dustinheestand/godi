// Package artifactstest runs a real loopback httptest.Server implementing the
// Artifact Registry and Security Scanner HTTP+JSON API alongside a behavioral
// Controller, exercising real HTTP/TCP network machinery.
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

// Controller seeds upstream JSON data, injects HTTP error statuses/delays, and
// records lookup counts on the loopback httptest.Server.
type Controller struct {
	srv *fakeServer
}

func startServer(t testing.TB) (*httptest.Server, *Controller) {
	t.Helper()
	srv := &fakeServer{
		artifacts: make(map[domain.ArtifactID]domain.ArtifactRecord),
		vulns:     make(map[string]domain.VulnReport),
		artCounts: make(map[domain.ArtifactID]int),
		vlnCounts: make(map[string]int),
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	return ts, &Controller{srv: srv}
}

// New starts a loopback httptest.Server and returns a real *artifacts.Client
// pointing at it alongside its behavioral Controller.
func New(t testing.TB) (*artifacts.Client, *Controller) {
	t.Helper()
	ts, ctrl := startServer(t)
	return &artifacts.Client{BaseURL: ts.URL, HTTPClient: ts.Client()}, ctrl
}

// Module starts a loopback httptest.Server and wires artifacts.Module() with
// its Config{BaseURL} (using the shared *http.Client provided to fx).
func Module(t testing.TB) (fx.Option, *Controller) {
	t.Helper()
	ts, ctrl := startServer(t)
	opt := fx.Options(
		artifacts.Module(),
		fx.Supply(artifacts.Config{BaseURL: ts.URL}),
	)
	return opt, ctrl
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

// FailArtifactLookups causes artifact lookups to respond with HTTP statusCode
// (pass 0 to clear).
func (c *Controller) FailArtifactLookups(statusCode int) {
	c.srv.mu.Lock()
	c.srv.artFailStatus = statusCode
	c.srv.mu.Unlock()
}

// FailVulnLookups causes vulnerability scan lookups to respond with HTTP
// statusCode (pass 0 to clear).
func (c *Controller) FailVulnLookups(statusCode int) {
	c.srv.mu.Lock()
	c.srv.vlnFailStatus = statusCode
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
	mu            sync.Mutex
	delay         time.Duration
	artifacts     map[domain.ArtifactID]domain.ArtifactRecord
	vulns         map[string]domain.VulnReport
	artFailStatus int
	vlnFailStatus int
	artCounts     map[domain.ArtifactID]int
	vlnCounts     map[string]int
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

func (s *fakeServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rawPath := r.URL.EscapedPath()
	switch {
	case strings.HasPrefix(rawPath, "/v1/artifacts/"):
		idStr, err := url.PathUnescape(strings.TrimPrefix(rawPath, "/v1/artifacts/"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		id := domain.ArtifactID(idStr)
		s.mu.Lock()
		s.artCounts[id]++
		failStatus := s.artFailStatus
		art, ok := s.artifacts[id]
		s.mu.Unlock()
		if failStatus != 0 {
			http.Error(w, http.StatusText(failStatus), failStatus)
			return
		}
		if err := s.waitDelay(r.Context()); err != nil {
			return
		}
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(art)

	case strings.HasPrefix(rawPath, "/v1/scans/"):
		digest, err := url.PathUnescape(strings.TrimPrefix(rawPath, "/v1/scans/"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		s.mu.Lock()
		s.vlnCounts[digest]++
		failStatus := s.vlnFailStatus
		rep, ok := s.vulns[digest]
		s.mu.Unlock()
		if failStatus != 0 {
			http.Error(w, http.StatusText(failStatus), failStatus)
			return
		}
		if err := s.waitDelay(r.Context()); err != nil {
			return
		}
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"artifact_id": rep.ArtifactID,
			"findings": map[string]int{
				"critical": rep.Critical,
				"high":     rep.High,
				"medium":   rep.Medium,
			},
		})

	default:
		http.NotFound(w, r)
	}
}
