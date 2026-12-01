package exec

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestIsTransientGitError(t *testing.T) {
	transient := "fatal: unable to access 'https://github.com/o/r.git/': HTTP/2 stream 1 was closed cleanly"
	permanent := "fatal: unable to access 'https://github.com/o/r.git/': The requested URL returned error: 403"

	require.True(t, isTransientGitError(NewExecErr("git push", transient, 128)))
	require.True(t, isTransientGitError(NewExecErr("git checkout", "fatal: could not fetch abc from promisor remote", 128)))
	require.True(t, isTransientGitError(NewExecErr("git fetch", "The requested URL returned error: 503", 128)))
	require.False(t, isTransientGitError(NewExecErr("git push", permanent, 128)))
	require.False(t, isTransientGitError(errors.New(transient)), "no stderr attached")
	require.False(t, isTransientGitError(nil))
}

func TestRetryOnGitTransient(t *testing.T) {
	transientErr := NewExecErr("git push", "HTTP/2 stream 1 was closed", 128)
	opts := GitRetryOptions{Attempts: 3, Backoff: time.Millisecond}
	xr := NewExecer("")

	t.Run("succeeds after transient failures", func(t *testing.T) {
		calls := 0
		err := RetryOnGitTransient(context.Background(), xr, opts, func() error {
			calls++
			if calls < 3 {
				return transientErr
			}
			return nil
		})
		require.NoError(t, err)
		require.Equal(t, 3, calls)
	})

	t.Run("gives up after the attempts", func(t *testing.T) {
		calls := 0
		err := RetryOnGitTransient(context.Background(), xr, opts, func() error { calls++; return transientErr })
		require.ErrorIs(t, err, transientErr)
		require.Equal(t, 3, calls)
	})

	t.Run("does not retry permanent errors", func(t *testing.T) {
		calls := 0
		permanent := NewExecErr("git push", "Permission denied", 128)
		err := RetryOnGitTransient(context.Background(), xr, opts, func() error { calls++; return permanent })
		require.ErrorIs(t, err, permanent)
		require.Equal(t, 1, calls)
	})

	t.Run("negative attempts disables retrying", func(t *testing.T) {
		calls := 0
		_ = RetryOnGitTransient(context.Background(), xr, GitRetryOptions{Attempts: -1}, func() error { calls++; return transientErr })
		require.Equal(t, 1, calls)
	})

	t.Run("stops when the context is done", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		calls := 0
		err := RetryOnGitTransient(ctx, xr, GitRetryOptions{Attempts: 5, Backoff: time.Hour}, func() error {
			calls++
			cancel()
			return transientErr
		})
		require.ErrorIs(t, err, transientErr)
		require.Equal(t, 1, calls)
	})
}
