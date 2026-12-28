// Package directory implements an outbound HTTP+JSON RPC client for the
// Author Directory and Release-Ticket Routing service.
//
// Module asks DI for Config and DoFunc with zero secret defaults: production
// supplies an *http.Client's Do method; tests use directorytest.Module.
package directory

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"go.uber.org/fx"

	"github.com/dustinheestand/godi/demo/domain"
)

// ErrNotFound wraps domain.ErrNotFound when the upstream service returns 404.
var ErrNotFound = fmt.Errorf("directory: %w", domain.ErrNotFound)

// Config holds the upstream base URL for the Author Directory service.
type Config struct {
	BaseURL string
}

// DoFunc executes an outbound HTTP request (satisfied by (*http.Client).Do).
type DoFunc func(*http.Request) (*http.Response, error)

type moduleIn struct {
	fx.In

	Config Config
	Do     DoFunc
}

// Module provides *Client wired from injected Config and DoFunc.
func Module() fx.Option {
	return fx.Provide(func(in moduleIn) *Client {
		return &Client{BaseURL: in.Config.BaseURL, Do: in.Do}
	})
}

// Client talks HTTP+JSON to the Author Directory & Ticket Routing service.
type Client struct {
	BaseURL string
	Do      DoFunc
}

type userByEmailWire struct {
	Handle string `json:"handle"`
}

type ticketRouteWire struct {
	Env string `json:"env"`
}

func (c *Client) LookupAuthor(ctx context.Context, handle domain.AuthorHandle) (domain.AuthorProfile, error) {
	path := "/v1/authors/" + url.PathEscape(string(handle))
	return getJSON[domain.AuthorProfile](ctx, c, path, fmt.Sprintf("author %q", handle))
}

func (c *Client) LookupAuthorByEmail(ctx context.Context, email string) (domain.AuthorHandle, error) {
	path := "/v1/users?email=" + url.QueryEscape(email)
	w, err := getJSON[userByEmailWire](ctx, c, path, fmt.Sprintf("email %q", email))
	if err != nil {
		return "", err
	}
	handle := strings.TrimSpace(w.Handle)
	if handle == "" {
		return "", fmt.Errorf("directory: empty handle returned for email %q", email)
	}
	return domain.AuthorHandle(handle), nil
}

func (c *Client) LookupTicketEnv(ctx context.Context, ticketID domain.TicketID) (domain.Environment, error) {
	path := "/v1/tickets/" + url.PathEscape(string(ticketID)) + "/route"
	w, err := getJSON[ticketRouteWire](ctx, c, path, fmt.Sprintf("ticket route %q", ticketID))
	if err != nil {
		return "", err
	}
	env, err := domain.ParseEnvironment(w.Env)
	if err != nil {
		return "", fmt.Errorf("directory: invalid environment %q for ticket %q", w.Env, ticketID)
	}
	return env, nil
}

func getJSON[T any](ctx context.Context, c *Client, path, desc string) (T, error) {
	var zero T
	endpoint := strings.TrimRight(c.BaseURL, "/") + path
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return zero, fmt.Errorf("directory: building request for %s: %w", desc, err)
	}
	req.Header.Set("Accept", "application/json")

	resp, err := c.Do(req)
	if err != nil {
		return zero, fmt.Errorf("directory: fetching %s: %w", desc, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return zero, fmt.Errorf("%w: %s", ErrNotFound, desc)
	}
	if resp.StatusCode != http.StatusOK {
		return zero, fmt.Errorf("directory: %s returned HTTP %d", desc, resp.StatusCode)
	}

	var out T
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return zero, fmt.Errorf("directory: decoding %s: %w", desc, err)
	}
	return out, nil
}
