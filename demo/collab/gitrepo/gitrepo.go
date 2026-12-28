// Package gitrepo resolves commit metadata by invoking an injected git
// command runner (ExecGit in production, fake RunFunc via gitrepotest in tests).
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

// RunFunc executes a git command in dir and returns stdout, stderr, and error.
type RunFunc func(ctx context.Context, dir string, args ...string) (stdout, stderr []byte, err error)

// ExecGit executes a real `git` subprocess via os/exec.CommandContext.
func ExecGit(ctx context.Context, dir string, args ...string) ([]byte, []byte, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stdout.Bytes(), stderr.Bytes(), err
}

type moduleIn struct {
	fx.In

	Config Config
	Run    RunFunc
}

// Module provides *Client wired from injected Config and RunFunc.
func Module() fx.Option {
	return fx.Provide(func(in moduleIn) *Client {
		return &Client{RepoDir: in.Config.RepoDir, Run: in.Run}
	})
}

// Client queries a local git repository for commit provenance.
type Client struct {
	RepoDir string
	Run     RunFunc
}

func (c *Client) LookupCommit(ctx context.Context, sha domain.CommitSHA) (domain.CommitRecord, error) {
	if err := ctx.Err(); err != nil {
		return domain.CommitRecord{}, err
	}
	rawSHA := strings.TrimSpace(string(sha))
	if rawSHA == "" || strings.HasPrefix(rawSHA, "-") {
		return domain.CommitRecord{}, fmt.Errorf("%w: commit %q", ErrNotFound, sha)
	}

	stdout, stderr, err := c.Run(ctx, c.RepoDir, "show", "-s", "--format=%ae", rawSHA)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return domain.CommitRecord{}, ctxErr
		}
		errMsg := strings.TrimSpace(string(stderr))
		lower := strings.ToLower(errMsg)
		if strings.Contains(lower, "unknown revision") ||
			strings.Contains(lower, "bad object") ||
			strings.Contains(lower, "ambiguous argument") {
			return domain.CommitRecord{}, fmt.Errorf("%w: commit %q", ErrNotFound, sha)
		}
		return domain.CommitRecord{}, fmt.Errorf("gitrepo: git show %q: %w (%s)", sha, err, errMsg)
	}

	email := strings.TrimSpace(string(stdout))
	if email == "" {
		return domain.CommitRecord{}, fmt.Errorf("gitrepo: commit %q has empty author email", sha)
	}
	return domain.CommitRecord{
		SHA:         sha,
		AuthorEmail: email,
	}, nil
}
