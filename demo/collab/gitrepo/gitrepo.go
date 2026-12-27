// Package gitrepo resolves commit metadata by spawning a real `git` subprocess
// via os/exec.CommandContext.
//
// Production code carries zero test hooks; tests may run real git repos in
// t.TempDir() or inject a fast controllable Runner via gitrepotest.
package gitrepo

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strings"

	"github.com/dustinheestand/godi/demo/domain"
)

// ErrNotFound wraps domain.ErrNotFound when git reports an unknown revision.
var ErrNotFound = fmt.Errorf("gitrepo: %w", domain.ErrNotFound)

// Runner executes git subcommands in a working directory.
type Runner interface {
	Run(ctx context.Context, dir string, args ...string) (stdout, stderr []byte, err error)
}

type execRunner struct{}

func (execRunner) Run(ctx context.Context, dir string, args ...string) ([]byte, []byte, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stdout.Bytes(), stderr.Bytes(), err
}

// Client queries a local git repository for commit provenance.
// If Runner is nil, Client executes real `git` commands via os/exec.
type Client struct {
	RepoDir string
	Runner  Runner
}

func (c *Client) LookupCommit(ctx context.Context, sha domain.CommitSHA) (domain.CommitRecord, error) {
	if err := ctx.Err(); err != nil {
		return domain.CommitRecord{}, err
	}
	rawSHA := strings.TrimSpace(string(sha))
	if rawSHA == "" || strings.HasPrefix(rawSHA, "-") {
		return domain.CommitRecord{}, fmt.Errorf("%w: commit %q", ErrNotFound, sha)
	}

	runner := c.Runner
	if runner == nil {
		runner = execRunner{}
	}
	stdout, stderr, err := runner.Run(ctx, c.RepoDir, "show", "-s", "--format=%ae", rawSHA)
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
