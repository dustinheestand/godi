// Package artifacts implements an outbound HTTP+JSON RPC client for the
// Artifact Registry and Security Scanner service.
//
// Production code carries zero test-only hooks; tests wire a real *Client over
// an in-process http.RoundTripper via artifactstest.
package artifacts

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/dustinheestand/godi/demo/domain"
)

// ErrNotFound wraps domain.ErrNotFound when the upstream service returns 404.
var ErrNotFound = fmt.Errorf("artifacts: %w", domain.ErrNotFound)

// Client talks HTTP+JSON to the Artifact & Vulnerability Scanner service.
type Client struct {
	BaseURL    string
	HTTPClient *http.Client
}

type artifactWire struct {
	ID        string    `json:"id"`
	Digest    string    `json:"digest"`
	CommitSHA string    `json:"commit_sha"`
	BuiltBy   string    `json:"built_by"`
	KeyID     string    `json:"key_id"`
	Signature string    `json:"signature"`
	CreatedAt time.Time `json:"created_at"`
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
	w, err := getJSON[artifactWire](ctx, c, path, fmt.Sprintf("artifact %q", id))
	if err != nil {
		return domain.ArtifactRecord{}, err
	}
	return domain.ArtifactRecord{
		ID:        domain.ArtifactID(w.ID),
		Digest:    w.Digest,
		CommitSHA: domain.CommitSHA(w.CommitSHA),
		BuiltBy:   domain.AuthorHandle(w.BuiltBy),
		KeyID:     w.KeyID,
		Signature: w.Signature,
		CreatedAt: w.CreatedAt,
	}, nil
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

	hc := c.HTTPClient
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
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
