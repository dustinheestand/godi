// Package gitrepo resolves commit metadata by invoking `git show` against a
// local git repository.
//
// Module asks DI for Config with zero secret defaults; tests use
// gitrepotest.Module backed by a real temporary git repository in t.TempDir().
package gitrepo

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strings"

	"go.uber.org/fx"

	"github.com/dustinheestand/godi/demo/domain"
)

// ErrNotFound wraps domain.ErrNotFound when git reports an unknown revision.
var ErrNotFound = fmt.Errorf("gitrepo: %w", domain.ErrNotFound)

// Config holds the local repository directory queried by Client.
type Config struct {
	RepoDir string
}

// Module provides *Client wired from injected Config.
func Module() fx.Option {
	return fx.Provide(func(cfg Config) *Client {
		return &Client{RepoDir: cfg.RepoDir}
	})
}

// Client queries a local git repository for commit provenance.
type Client struct {
	RepoDir string
}

func (c *Client) LookupCommit(ctx context.Context, sha domain.CommitSHA) (domain.CommitRecord, error) {
	rawSHA := strings.TrimSpace(string(sha))
	if rawSHA == "" || strings.HasPrefix(rawSHA, "-") {
		return domain.CommitRecord{}, fmt.Errorf("%w: commit %q", ErrNotFound, sha)
	}

	cmd := exec.CommandContext(ctx, "git", "show", "-s", "--format=%ae", rawSHA)
	cmd.Dir = c.RepoDir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return domain.CommitRecord{}, ctxErr
		}
		errMsg := strings.TrimSpace(stderr.String())
		lower := strings.ToLower(errMsg)
		if strings.Contains(lower, "unknown revision") ||
			strings.Contains(lower, "bad object") ||
			strings.Contains(lower, "ambiguous argument") {
			return domain.CommitRecord{}, fmt.Errorf("%w: commit %q", ErrNotFound, sha)
		}
		return domain.CommitRecord{}, fmt.Errorf("gitrepo: git show %q: %w (%s)", sha, err, errMsg)
	}

	email := strings.TrimSpace(stdout.String())
	if email == "" {
		return domain.CommitRecord{}, fmt.Errorf("gitrepo: commit %q has empty author email", sha)
	}
	return domain.CommitRecord{
		SHA:         sha,
		AuthorEmail: email,
	}, nil
}
