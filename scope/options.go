package scope

import (
	"context"
	"errors"
)

// ErrorCachePolicy determines whether a non-nil error returned by a source
// should be memoized for the remainder of the scope.
type ErrorCachePolicy func(err error) bool

// DefaultErrorCachePolicy caches every error except context.Canceled and
// context.DeadlineExceeded.
func DefaultErrorCachePolicy(err error) bool {
	return !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded)
}

type config struct {
	name             string
	errorCachePolicy ErrorCachePolicy
	uncached         bool
}

// Option customizes memoization and tracing for Scoped / Memoize.
type Option func(*config)

// WithErrorCachePolicy configures which errors are memoized within a scope.
func WithErrorCachePolicy(policy ErrorCachePolicy) Option {
	return func(c *config) {
		if policy != nil {
			c.errorCachePolicy = policy
		}
	}
}

// CacheAllErrors memoizes every error, including cancellation and deadlines.
func CacheAllErrors() Option {
	return WithErrorCachePolicy(func(error) bool { return true })
}

// CacheNoErrors retries on every error and only memoizes successful results.
func CacheNoErrors() Option {
	return WithErrorCachePolicy(func(error) bool { return false })
}

// WithoutMemoization disables caching for a bound source.
func WithoutMemoization() Option {
	return func(c *config) {
		c.uncached = true
	}
}

// WithName overrides the node label emitted to any attached Tracer.
func WithName(name string) Option {
	return func(c *config) {
		if name != "" {
			c.name = name
		}
	}
}

func applyOptions(defaultName string, opts []Option) config {
	cfg := config{
		name:             defaultName,
		errorCachePolicy: DefaultErrorCachePolicy,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	return cfg
}
