// Package git has helpers for running git commands.
package git

import (
	"context"
	"log/slog"
	"strings"
	"time"

	iteratorexec "github.com/jcchavezs/gh-iterator/exec"
)

const (
	defaultRetryAttempts = 3
	defaultRetryBackoff  = 2 * time.Second
)

// RetryOptions configures RetryOnTransient. The zero value makes up to 3 attempts,
// waiting 2s and then 4s.
type RetryOptions struct {
	// Attempts is the total number of attempts, including the first one. Defaults to 3 when 0,
	// a negative value (or 1) disables retrying.
	Attempts int
	// Backoff is the wait before the second attempt, doubling on each following one.
	// Defaults to 2s when 0.
	Backoff time.Duration
}

// transientStderrMarkers are lower-cased git, ssh or curl stderr fragments of failures
// that are likely to succeed on a later attempt.
var transientStderrMarkers = []string{
	"http/2 stream",
	"could not fetch",
	"from promisor remote",
	"could not resolve host",
	"connection reset",
	"connection timed out",
	"operation timed out",
	"connection closed",
	"early eof",
	"the remote end hung up",
	"rpc failed",
	"unexpected disconnect",
	"kex_exchange_identification",
	"ssl_read",
	"tls connection",
	"returned error: 429",
	"returned error: 5",
}

// isTransientError reports whether err is a failed command whose stderr looks like a transient
// network or remote failure, as opposed to a permanent one such as bad credentials.
func isTransientError(err error) bool {
	if err == nil {
		return false
	}

	stderr, ok := iteratorexec.GetStderr(err)
	if !ok {
		return false
	}

	stderr = strings.ToLower(stderr)
	for _, m := range transientStderrMarkers {
		if strings.Contains(stderr, m) {
			return true
		}
	}

	return false
}

// RetryOnTransient calls fn again with a doubling backoff while it fails with a transient git
// error, until the attempts run out or ctx is done. fn must be safe to repeat.
func RetryOnTransient(ctx context.Context, xr iteratorexec.Execer, opts RetryOptions, fn func() error) error {
	attempts := opts.Attempts
	if attempts == 0 {
		attempts = defaultRetryAttempts
	}

	backoff := opts.Backoff
	if backoff == 0 {
		backoff = defaultRetryBackoff
	}

	var err error
	for attempt := 1; ; attempt++ {
		err = fn()
		if err == nil || attempt >= attempts || !isTransientError(err) {
			return err
		}

		xr.Log(ctx, slog.LevelWarn, "Transient network error, retrying",
			"attempt", attempt, "max_attempts", attempts, "backoff", backoff.String(), "error", err.Error())

		select {
		case <-ctx.Done():
			return err
		case <-time.After(backoff):
		}

		backoff *= 2
	}
}
