package exec

import (
	"context"
	"log/slog"
	"strings"
	"time"
)

const (
	defaultRetryAttempts = 3
	defaultRetryBackoff  = 2 * time.Second
)

// GitRetryOptions configures RetryGitTransient. The zero value retries up to 3 attempts in total
// waiting 2s, 4s, ... between them.
type GitRetryOptions struct {
	// Attempts is the total number of attempts, including the first one. Defaults to 3 when 0,
	// a negative value (or 1) disables retrying.
	Attempts int
	// Backoff is the wait before the second attempt, doubling on each following one.
	// Defaults to 2s when 0.
	Backoff time.Duration
}

// transientStderrMarkers are lower-cased fragments of the stderr of git, ssh or curl when the
// network or the remote failed in a way that is likely to succeed on a later attempt.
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

// isTransientGitError reports whether err is a failed command whose stderr looks like a
// transient network or remote failure (e.g. a closed HTTP/2 stream or a 5xx), as opposed to
// a permanent one such as bad credentials or a missing ref.
func isTransientGitError(err error) bool {
	if err == nil {
		return false
	}

	stderr, ok := GetStderr(err)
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

// RetryGitTransient calls fn and, while it fails with an error matching isTransientGitError,
// calls it again after a doubling backoff, until the attempts are exhausted or ctx is done.
// The last error is returned. fn must be safe to repeat.
func RetryGitTransient(ctx context.Context, xr Execer, opts GitRetryOptions, fn func() error) error {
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
		if err == nil || attempt >= attempts || !isTransientGitError(err) {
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
