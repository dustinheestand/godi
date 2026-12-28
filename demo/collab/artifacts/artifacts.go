// Package artifacts implements an outbound HTTP+JSON RPC client for the
// Artifact Registry and Security Scanner service.
//
// Module asks DI for Config and DoFunc with zero secret defaults: production
// supplies an *http.Client's Do method; tests use artifactstest.Module.
package artifacts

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
var ErrNotFound = fmt.Errorf("artifacts: %w", domain.ErrNotFound)

// Config holds the upstream base URL for the Artifact Registry service.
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

// Client talks HTTP+JSON to the Artifact & Vulnerability Scanner service.
type Client struct {
	BaseURL string
	Do      DoFunc
}

type scanWire struct {
	ArtifactID string `json:"artifact_id"`
	Findings   struct {
		Critical int `json:"critical"`
		High     int `json:"high"`
		Medium   int `json:"medium"`
	} `json:"findings"`
}

func (c *Client) LookupArtifact(ctx context.Context, id domain.ArtifactID) (domain.ArtifactRecord, error) {
	path := "/v1/artifacts/" + url.PathEscape(string(id))
	return getJSON[domain.ArtifactRecord](ctx, c, path, fmt.Sprintf("artifact %q", id))
}

func (c *Client) LookupVulnReport(ctx context.Context, digest string) (domain.VulnReport, error) {
	path := "/v1/scans/" + url.PathEscape(digest)
	w, err := getJSON[scanWire](ctx, c, path, fmt.Sprintf("vuln report for digest %q", digest))
	if err != nil {
		return domain.VulnReport{}, err
	}
	return domain.VulnReport{
		ArtifactID: domain.ArtifactID(w.ArtifactID),
		Critical:   w.Findings.Critical,
		High:       w.Findings.High,
		Medium:     w.Findings.Medium,
	}, nil
}

func getJSON[T any](ctx context.Context, c *Client, path, desc string) (T, error) {
	var zero T
	endpoint := strings.TrimRight(c.BaseURL, "/") + path
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return zero, fmt.Errorf("artifacts: building request for %s: %w", desc, err)
	}
	req.Header.Set("Accept", "application/json")

	resp, err := c.Do(req)
	if err != nil {
		return zero, fmt.Errorf("artifacts: fetching %s: %w", desc, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return zero, fmt.Errorf("%w: %s", ErrNotFound, desc)
	}
	if resp.StatusCode != http.StatusOK {
		return zero, fmt.Errorf("artifacts: %s returned HTTP %d", desc, resp.StatusCode)
	}

	var out T
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return zero, fmt.Errorf("artifacts: decoding %s: %w", desc, err)
	}
	return out, nil
}
