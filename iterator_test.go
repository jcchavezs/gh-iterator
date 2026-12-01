package iterator

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/jcchavezs/gh-iterator/exec"
	"github.com/jcchavezs/gh-iterator/exec/mock"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
)

func TestFillLines(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "test")
	require.NoError(t, err)

	err = fillLines(f.Name(), []string{"README.md", "LICENSE"})
	require.NoError(t, err)

	require.NoError(t, f.Close())

	f, err = os.Open(f.Name())
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, f.Close())
	})

	fc, err := io.ReadAll(f)
	require.NoError(t, err)
	require.Equal(t, "README.md\nLICENSE\n", string(fc))
}

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

func mockLSRemoteCheck(t *testing.T) {
	t.Helper()
	overrideExecerFactory(t, func(s string, l *slog.Logger) exec.Execer {
		return mock.Execer{
			RunXFn: func(ctx context.Context, command string, args ...string) (string, error) {
				if command == "git" && len(args) >= 3 && args[0] == "ls-remote" {
					return "", nil
				}
				return "", errors.New("unexpected command")
			},
		}
	})
}

func TestRunForReposConcurrently(t *testing.T) {
	ctx := context.Background()

	// Generate a large number of repositories for testing
	var repoPages [][]Repository
	for i := range 10 {
		var page []Repository
		for j := range 100 {
			page = append(page, Repository{Name: fmt.Sprintf("repo-%d-%d", i, j)})
		}
		repoPages = append(repoPages, page)
	}

	nOfWorkers := 5
	var processedRepos []string
	var processedMux sync.Mutex

	processor := func(ctx context.Context, repository Repository, exec exec.Execer) error {
		processedMux.Lock()
		defer processedMux.Unlock()
		processedRepos = append(processedRepos, repository.Name)
		return nil
	}

	opts := Options{
		Debug: true,
	}

	mockLSRemoteCheck(t)

	result, err := runForReposConcurrently(ctx, staticPages(repoPages), nOfWorkers, func(repo Repository) bool { return true }, processRepository, processor, opts)
	require.NoError(t, err)
	require.Equal(t, 1000, result.Found)
	require.Equal(t, 1000, result.Inspected)
	require.Equal(t, 1000, result.Processed)

	processedMux.Lock()
	defer processedMux.Unlock()
	require.Len(t, processedRepos, 1000)
}

func TestRunForReposConcurrentlyFilteredRepos(t *testing.T) {
	ctx := context.Background()

	repoPages := [][]Repository{
		{
			{Name: "repo1", Language: "Go"},
			{Name: "repo2", Language: "Python"},
		},
		{
			{Name: "repo3", Language: "Go"},
		},
	}

	nOfWorkers := 2
	var processedRepos []string
	var processedMux sync.Mutex

	processor := func(ctx context.Context, repository Repository, exec exec.Execer) error {
		processedMux.Lock()
		defer processedMux.Unlock()
		processedRepos = append(processedRepos, repository.Name)
		return nil
	}

	opts := Options{
		Debug: true,
	}

	filterIn := func(repo Repository) bool {
		return repo.Language == "Go"
	}

	mockLSRemoteCheck(t)

	result, err := runForReposConcurrently(ctx, staticPages(repoPages), nOfWorkers, filterIn, processRepository, processor, opts)
	require.NoError(t, err)
	require.Equal(t, 3, result.Found)
	require.Equal(t, 3, result.Inspected)
	require.Equal(t, 2, result.Processed)

	processedMux.Lock()
	defer processedMux.Unlock()
	require.ElementsMatch(t, []string{"repo1", "repo3"}, processedRepos)
}

func TestRunForReposConcurrentlyEmptyRepos(t *testing.T) {
	ctx := context.Background()

	repoPages := [][]Repository{}

	nOfWorkers := 2
	processor := func(ctx context.Context, repository Repository, exec exec.Execer) error {
		return nil
	}

	opts := Options{}

	result, err := runForReposConcurrently(ctx, staticPages(repoPages), nOfWorkers, func(repo Repository) bool { return true }, processRepository, processor, opts)
	require.NoError(t, err)
	require.Equal(t, 0, result.Found)
	require.Equal(t, 0, result.Inspected)
	require.Equal(t, 0, result.Processed)
}

func TestRunForReposConcurrentlyContextCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())

	repoPages := [][]Repository{
		{
			{Name: "repo1"},
			{Name: "repo2"},
		},
		{
			{Name: "repo3"},
		},
	}

	nOfWorkers := 2
	processor := func(ctx context.Context, repository Repository, exec exec.Execer) error {
		cancel() // Cancel the context during processing
		return nil
	}

	opts := Options{}
	mockLSRemoteCheck(t)

	_, err := runForReposConcurrently(ctx, staticPages(repoPages), nOfWorkers, func(repo Repository) bool { return true }, processRepository, processor, opts)

	require.ErrorIs(t, err, context.Canceled)
}

func TestRunForReposConcurrentlyErrorInProcessor(t *testing.T) {
	ctx := context.Background()

	repoPages := [][]Repository{
		{
			{Name: "repo1"},
			{Name: "repo2"},
		},
	}

	nOfWorkers := 2
	processor := func(ctx context.Context, repository Repository, exec exec.Execer) error {
		if repository.Name == "repo2" {
			return fmt.Errorf("error processing %s", repository.Name)
		}
		return nil
	}

	opts := Options{}

	mockLSRemoteCheck(t)

	_, err := runForReposConcurrently(ctx, staticPages(repoPages), nOfWorkers, func(repo Repository) bool { return true }, processRepository, processor, opts)
	require.Error(t, err)
	require.Contains(t, err.Error(), "error processing repo2")
}

func TestRunForReposConcurrentlyOnRepositoryErrSkips(t *testing.T) {
	repoPages := [][]Repository{{{Name: "repo1"}, {Name: "repo2"}, {Name: "repo3"}}}

	var (
		mu        sync.Mutex
		processed []string
		skipped   []string
	)
	processor := func(_ context.Context, r Repository, _ exec.Execer) error {
		if r.Name == "repo2" {
			return errors.New("boom")
		}
		mu.Lock()
		defer mu.Unlock()
		processed = append(processed, r.Name)
		return nil
	}
	opts := Options{OnRepositoryErr: func(_ context.Context, r Repository, err error) error {
		mu.Lock()
		defer mu.Unlock()
		skipped = append(skipped, r.Name+": "+err.Error())
		return nil
	}}

	mockLSRemoteCheck(t)

	_, err := runForReposConcurrently(context.Background(), staticPages(repoPages), 1, func(Repository) bool { return true }, processRepository, processor, opts)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"repo1", "repo3"}, processed)
	require.Len(t, skipped, 1)
	require.Contains(t, skipped[0], "repo2: ")
}

func TestRunForReposConcurrentlyOnRepositoryErrAborts(t *testing.T) {
	repoPages := [][]Repository{{{Name: "repo1"}}}
	processor := func(context.Context, Repository, exec.Execer) error { return errors.New("boom") }
	opts := Options{OnRepositoryErr: func(_ context.Context, _ Repository, err error) error {
		return fmt.Errorf("fatal: %w", err)
	}}

	mockLSRemoteCheck(t)

	_, err := runForReposConcurrently(context.Background(), staticPages(repoPages), 1, func(Repository) bool { return true }, processRepository, processor, opts)
	require.ErrorContains(t, err, `processing "repo1": fatal: `)
}

// TestRunForReposConcurrentlyAllWorkersFailed ensures the producer does not block forever
// (goleak in TestMain would report it) when the only worker exits after an error.
func TestRunForReposConcurrentlyAllWorkersFailed(t *testing.T) {
	repoPages := [][]Repository{{{Name: "repo1"}, {Name: "repo2"}, {Name: "repo3"}, {Name: "repo4"}}}
	processor := func(context.Context, Repository, exec.Execer) error { return errors.New("boom") }

	mockLSRemoteCheck(t)

	_, err := runForReposConcurrently(context.Background(), staticPages(repoPages), 1, func(Repository) bool { return true }, processRepository, processor, Options{})
	require.ErrorContains(t, err, "boom")
}

// staticPages emits the given pages through a closed channel.
func staticPages(repoPages [][]Repository) <-chan repoPage {
	c := make(chan repoPage, len(repoPages))
	for _, rp := range repoPages {
		c <- repoPage{repos: rp}
	}
	close(c)
	return c
}

func TestWithGitEnvForceHTTP11(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()

	version := func(opts Options) string {
		out, _ := withGitEnv(exec.NewExecer(dir), opts).RunX(ctx, "git", "config", "--get", "http.version")
		return strings.TrimSpace(out)
	}

	require.Equal(t, "HTTP/1.1", version(Options{ForceHTTP11: true}))
	require.Empty(t, version(Options{}))
}
