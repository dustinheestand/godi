// Package directory implements an outbound HTTP+JSON RPC client for the
// Author Directory and Release-Ticket Routing service.
//
// Production code carries zero test-only hooks; tests wire a real *Client over
// an in-process http.RoundTripper via directorytest.
package directory

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/dustinheestand/godi/demo/domain"
)

// ErrNotFound wraps domain.ErrNotFound when the upstream service returns 404.
var ErrNotFound = fmt.Errorf("directory: %w", domain.ErrNotFound)

// Client talks HTTP+JSON to the Author Directory & Ticket Routing service.
type Client struct {
	BaseURL    string
	HTTPClient *http.Client
}

type authorWire struct {
	Handle          string `json:"handle"`
	TenureDays      int    `json:"tenure_days"`
	RecentIncidents int    `json:"recent_incidents"`
	SecurityTrained bool   `json:"security_trained"`
}

type userByEmailWire struct {
	Handle string `json:"handle"`
}

type ticketRouteWire struct {
	Env string `json:"env"`
}

func (c *Client) LookupAuthor(ctx context.Context, handle domain.AuthorHandle) (domain.AuthorProfile, error) {
	path := "/v1/authors/" + url.PathEscape(string(handle))
	w, err := getJSON[authorWire](ctx, c, path, fmt.Sprintf("author %q", handle))
	if err != nil {
		return domain.AuthorProfile{}, err
	}
	return domain.AuthorProfile{
		Handle:          domain.AuthorHandle(w.Handle),
		TenureDays:      w.TenureDays,
		RecentIncidents: w.RecentIncidents,
		SecurityTrained: w.SecurityTrained,
	}, nil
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

	hc := c.HTTPClient
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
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
