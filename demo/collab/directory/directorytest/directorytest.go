// Package directorytest wires directory.Module() (or a real *directory.Client)
// over an in-process HTTP+JSON RoundTripper alongside a behavioral Controller.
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

// Controller seeds upstream JSON directory/ticket records, injects failures,
// and tracks lookup counts for a real *directory.Client in tests.
type Controller struct {
	srv *fakeServer
}

func newFakeServer() *fakeServer {
	return &fakeServer{
		authors:      make(map[domain.AuthorHandle]domain.AuthorProfile),
		emails:       make(map[string]domain.AuthorHandle),
		ticketRoutes: make(map[domain.TicketID]domain.Environment),
		authorCounts: make(map[domain.AuthorHandle]int),
		emailCounts:  make(map[string]int),
		ticketCounts: make(map[domain.TicketID]int),
	}
}

// New returns a real *directory.Client backed by an in-process HTTP+JSON
// transport and its behavioral Controller.
func New(t testing.TB) (*directory.Client, *Controller) {
	t.Helper()
	srv := newFakeServer()
	client := &directory.Client{
		BaseURL: "http://directory.test",
		Do:      (&http.Client{Transport: srv}).Do,
	}
	return client, &Controller{srv: srv}
}

// Module wires directory.Module() over an in-process HTTP+JSON transport and
// returns its behavioral Controller.
func Module(t testing.TB) (fx.Option, *Controller) {
	t.Helper()
	srv := newFakeServer()
	opt := fx.Options(
		directory.Module(),
		fx.Supply(
			directory.Config{BaseURL: "http://directory.test"},
			directory.DoFunc((&http.Client{Transport: srv}).Do),
		),
	)
	return opt, &Controller{srv: srv}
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

func (c *Controller) FailAuthorLookups(err error) {
	c.srv.mu.Lock()
	c.srv.authorErr = err
	c.srv.mu.Unlock()
}

func (c *Controller) FailEmailLookups(err error) {
	c.srv.mu.Lock()
	c.srv.emailErr = err
	c.srv.mu.Unlock()
}

func (c *Controller) FailTicketRouteLookups(err error) {
	c.srv.mu.Lock()
	c.srv.ticketErr = err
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
	mu           sync.Mutex
	delay        time.Duration
	authors      map[domain.AuthorHandle]domain.AuthorProfile
	emails       map[string]domain.AuthorHandle
	ticketRoutes map[domain.TicketID]domain.Environment
	authorErr    error
	emailErr     error
	ticketErr    error
	authorCounts map[domain.AuthorHandle]int
	emailCounts  map[string]int
	ticketCounts map[domain.TicketID]int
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
	case strings.HasPrefix(rawPath, "/v1/authors/"):
		hStr, err := url.PathUnescape(strings.TrimPrefix(rawPath, "/v1/authors/"))
		if err != nil {
			return nil, err
		}
		handle := domain.AuthorHandle(hStr)
		s.mu.Lock()
		s.authorCounts[handle]++
		injectErr := s.authorErr
		p, ok := s.authors[handle]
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
		_ = json.NewEncoder(rec).Encode(p)
		return rec.Result(), nil

	case rawPath == "/v1/users":
		email := r.URL.Query().Get("email")
		s.mu.Lock()
		s.emailCounts[email]++
		injectErr := s.emailErr
		handle, ok := s.emails[email]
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
		_ = json.NewEncoder(rec).Encode(map[string]any{"handle": handle})
		return rec.Result(), nil

	case strings.HasPrefix(rawPath, "/v1/tickets/") && strings.HasSuffix(rawPath, "/route"):
		trimmed := strings.TrimSuffix(strings.TrimPrefix(rawPath, "/v1/tickets/"), "/route")
		tStr, err := url.PathUnescape(trimmed)
		if err != nil {
			return nil, err
		}
		ticketID := domain.TicketID(tStr)
		s.mu.Lock()
		s.ticketCounts[ticketID]++
		injectErr := s.ticketErr
		env, ok := s.ticketRoutes[ticketID]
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
		_ = json.NewEncoder(rec).Encode(map[string]any{"env": env})
		return rec.Result(), nil

	default:
		rec := httptest.NewRecorder()
		rec.WriteHeader(http.StatusNotFound)
		return rec.Result(), nil
	}
}
