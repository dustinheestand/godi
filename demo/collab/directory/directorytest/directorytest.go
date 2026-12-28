// Package directorytest runs a real loopback httptest.Server implementing the
// Author Directory and Ticket Routing HTTP+JSON API alongside a behavioral
// Controller, exercising real HTTP/TCP network machinery.
package directorytest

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

	"github.com/dustinheestand/godi/demo/collab/directory"
	"github.com/dustinheestand/godi/demo/domain"
)

// Controller seeds upstream JSON directory/ticket records, injects HTTP error
// statuses/delays, and tracks lookup counts on the loopback httptest.Server.
type Controller struct {
	srv *fakeServer
}

func startServer(t testing.TB) (*httptest.Server, *Controller) {
	t.Helper()
	srv := &fakeServer{
		authors:      make(map[domain.AuthorHandle]domain.AuthorProfile),
		emails:       make(map[string]domain.AuthorHandle),
		ticketRoutes: make(map[domain.TicketID]domain.Environment),
		authorCounts: make(map[domain.AuthorHandle]int),
		emailCounts:  make(map[string]int),
		ticketCounts: make(map[domain.TicketID]int),
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	return ts, &Controller{srv: srv}
}

// New starts a loopback httptest.Server and returns a real *directory.Client
// pointing at it alongside its behavioral Controller.
func New(t testing.TB) (*directory.Client, *Controller) {
	t.Helper()
	ts, ctrl := startServer(t)
	return &directory.Client{BaseURL: ts.URL, HTTPClient: ts.Client()}, ctrl
}

// Module starts a loopback httptest.Server and wires directory.Module() with
// its Config{BaseURL} (using the shared *http.Client provided to fx).
func Module(t testing.TB) (fx.Option, *Controller) {
	t.Helper()
	ts, ctrl := startServer(t)
	opt := fx.Options(
		directory.Module(),
		fx.Supply(directory.Config{BaseURL: ts.URL}),
	)
	return opt, ctrl
}

func (c *Controller) SeedAuthor(p domain.AuthorProfile) {
	c.srv.mu.Lock()
	c.srv.authors[p.Handle] = p
	c.srv.mu.Unlock()
}

func (c *Controller) SeedEmail(email string, handle domain.AuthorHandle) {
	c.srv.mu.Lock()
	c.srv.emails[email] = handle
	c.srv.mu.Unlock()
}

func (c *Controller) SeedTicketRoute(id domain.TicketID, env domain.Environment) {
	c.srv.mu.Lock()
	c.srv.ticketRoutes[id] = env
	c.srv.mu.Unlock()
}

// FailAuthorLookups causes author lookups to respond with HTTP statusCode
// (pass 0 to clear).
func (c *Controller) FailAuthorLookups(statusCode int) {
	c.srv.mu.Lock()
	c.srv.authorFailStatus = statusCode
	c.srv.mu.Unlock()
}

// FailEmailLookups causes email lookups to respond with HTTP statusCode
// (pass 0 to clear).
func (c *Controller) FailEmailLookups(statusCode int) {
	c.srv.mu.Lock()
	c.srv.emailFailStatus = statusCode
	c.srv.mu.Unlock()
}

// FailTicketRouteLookups causes ticket-route lookups to respond with HTTP
// statusCode (pass 0 to clear).
func (c *Controller) FailTicketRouteLookups(statusCode int) {
	c.srv.mu.Lock()
	c.srv.ticketFailStatus = statusCode
	c.srv.mu.Unlock()
}

func (c *Controller) SetLookupDelay(d time.Duration) {
	c.srv.mu.Lock()
	c.srv.delay = d
	c.srv.mu.Unlock()
}

func (c *Controller) AuthorLookupCount(h domain.AuthorHandle) int {
	c.srv.mu.Lock()
	defer c.srv.mu.Unlock()
	return c.srv.authorCounts[h]
}

func (c *Controller) EmailLookupCount(email string) int {
	c.srv.mu.Lock()
	defer c.srv.mu.Unlock()
	return c.srv.emailCounts[email]
}

func (c *Controller) TicketRouteLookupCount(id domain.TicketID) int {
	c.srv.mu.Lock()
	defer c.srv.mu.Unlock()
	return c.srv.ticketCounts[id]
}

type fakeServer struct {
	mu               sync.Mutex
	delay            time.Duration
	authors          map[domain.AuthorHandle]domain.AuthorProfile
	emails           map[string]domain.AuthorHandle
	ticketRoutes     map[domain.TicketID]domain.Environment
	authorFailStatus int
	emailFailStatus  int
	ticketFailStatus int
	authorCounts     map[domain.AuthorHandle]int
	emailCounts      map[string]int
	ticketCounts     map[domain.TicketID]int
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
	case strings.HasPrefix(rawPath, "/v1/authors/"):
		hStr, err := url.PathUnescape(strings.TrimPrefix(rawPath, "/v1/authors/"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		handle := domain.AuthorHandle(hStr)
		s.mu.Lock()
		s.authorCounts[handle]++
		failStatus := s.authorFailStatus
		p, ok := s.authors[handle]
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
		_ = json.NewEncoder(w).Encode(p)

	case rawPath == "/v1/users":
		email := r.URL.Query().Get("email")
		s.mu.Lock()
		s.emailCounts[email]++
		failStatus := s.emailFailStatus
		handle, ok := s.emails[email]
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
		_ = json.NewEncoder(w).Encode(map[string]any{"handle": handle})

	case strings.HasPrefix(rawPath, "/v1/tickets/") && strings.HasSuffix(rawPath, "/route"):
		trimmed := strings.TrimSuffix(strings.TrimPrefix(rawPath, "/v1/tickets/"), "/route")
		tStr, err := url.PathUnescape(trimmed)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		ticketID := domain.TicketID(tStr)
		s.mu.Lock()
		s.ticketCounts[ticketID]++
		failStatus := s.ticketFailStatus
		env, ok := s.ticketRoutes[ticketID]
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
		_ = json.NewEncoder(w).Encode(map[string]any{"env": env})

	default:
		http.NotFound(w, r)
	}
}
