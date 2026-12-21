package gate

import (
	"context"
	"errors"
	"strings"
	"testing"

	executor "github.com/jaeyeom/go-cmdexec"
)

func TestGitWorktreeAddStartPoint(t *testing.T) {
	t.Parallel()

	t.Run("fetches origin and branches from origin/base", func(t *testing.T) {
		t.Parallel()
		mock := executor.NewMockExecutor()
		mock.SetDefaultBehavior(nil, errors.New("unexpected command"))
		mock.ExpectCommandWithArgs("git", "-C", "/repo", "fetch", "origin", "main").
			WillSucceed("", 0).Once().Build()
		mock.ExpectCommandWithArgs("git", "-C", "/repo", "rev-parse", "--verify", "--quiet", "refs/remotes/origin/main").
			WillSucceed("abc1234\n", 0).Once().Build()
		mock.ExpectCommandWithArgs("git", "-C", "/repo", "worktree", "add", "-b", "factory/PRJ-1", "/repo-wt/slot-1", "origin/main").
			WillSucceed("", 0).Once().Build()

		if err := GitWorktreeAdd(mock)(context.Background(), "/repo", "/repo-wt/slot-1", "factory/PRJ-1", "main"); err != nil {
			t.Fatalf("GitWorktreeAdd: %v", err)
		}
		if err := mock.AssertExpectationsMet(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("falls back to local base when origin does not exist", func(t *testing.T) {
		t.Parallel()
		mock := executor.NewMockExecutor()
		mock.SetDefaultBehavior(nil, errors.New("unexpected command"))
		mock.ExpectCommandWithArgs("git", "-C", "/repo", "fetch", "origin", "main").
			WillFail("fatal: 'origin' does not appear to be a git repository\n", 128).Once().Build()
		mock.ExpectCommandWithArgs("git", "-C", "/repo", "rev-parse", "--verify", "--quiet", "refs/remotes/origin/main").
			WillFail("", 1).Once().Build()
		mock.ExpectCommandWithArgs("git", "-C", "/repo", "worktree", "add", "-b", "factory/PRJ-1", "/repo-wt/slot-1", "main").
			WillSucceed("", 0).Once().Build()

		if err := GitWorktreeAdd(mock)(context.Background(), "/repo", "/repo-wt/slot-1", "factory/PRJ-1", "main"); err != nil {
			t.Fatalf("GitWorktreeAdd: %v", err)
		}
		if err := mock.AssertExpectationsMet(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("uses existing local origin/base when fetch fails offline", func(t *testing.T) {
		t.Parallel()
		mock := executor.NewMockExecutor()
		mock.SetDefaultBehavior(nil, errors.New("unexpected command"))
		mock.ExpectCommandWithArgs("git", "-C", "/repo", "fetch", "origin", "main").
			WillFail("fatal: unable to access remote\n", 128).Once().Build()
		mock.ExpectCommandWithArgs("git", "-C", "/repo", "rev-parse", "--verify", "--quiet", "refs/remotes/origin/main").
			WillSucceed("def5678\n", 0).Once().Build()
		mock.ExpectCommandWithArgs("git", "-C", "/repo", "worktree", "add", "-b", "factory/PRJ-1", "/repo-wt/slot-1", "origin/main").
			WillSucceed("", 0).Once().Build()

		if err := GitWorktreeAdd(mock)(context.Background(), "/repo", "/repo-wt/slot-1", "factory/PRJ-1", "main"); err != nil {
			t.Fatalf("GitWorktreeAdd: %v", err)
		}
		if err := mock.AssertExpectationsMet(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("empty base uses HEAD without fetching", func(t *testing.T) {
		t.Parallel()
		mock := executor.NewMockExecutor()
		mock.SetDefaultBehavior(nil, errors.New("unexpected command"))
		mock.ExpectCommandWithArgs("git", "-C", "/repo", "worktree", "add", "-b", "factory/PRJ-1", "/repo-wt/slot-1").
			WillSucceed("", 0).Once().Build()

		if err := GitWorktreeAdd(mock)(context.Background(), "/repo", "/repo-wt/slot-1", "factory/PRJ-1", ""); err != nil {
			t.Fatalf("GitWorktreeAdd: %v", err)
		}
		if err := mock.AssertExpectationsMet(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("executor error during fetch stops immediately", func(t *testing.T) {
		t.Parallel()
		mock := executor.NewMockExecutor()
		mock.SetDefaultBehavior(nil, errors.New("unexpected command"))
		mock.ExpectCommandWithArgs("git", "-C", "/repo", "fetch", "origin", "main").
			WillError(context.Canceled).Once().Build()

		err := GitWorktreeAdd(mock)(context.Background(), "/repo", "/repo-wt/slot-1", "factory/PRJ-1", "main")
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
		if err := mock.AssertExpectationsMet(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("validation errors", func(t *testing.T) {
		t.Parallel()
		mock := executor.NewMockExecutor()
		if err := GitWorktreeAdd(nil)(context.Background(), "/repo", "/wt", "b", "main"); err == nil || !strings.Contains(err.Error(), "expected an executor") {
			t.Fatalf("nil exec err = %v", err)
		}
		if err := GitWorktreeAdd(mock)(context.Background(), "", "/wt", "b", "main"); err == nil || !strings.Contains(err.Error(), "expected a directory") {
			t.Fatalf("empty dir err = %v", err)
		}
		if err := GitWorktreeAdd(mock)(context.Background(), "/repo", "", "b", "main"); err == nil || !strings.Contains(err.Error(), "expected a worktree directory") {
			t.Fatalf("empty worktree err = %v", err)
		}
		if err := GitWorktreeAdd(mock)(context.Background(), "/repo", "/wt", "", "main"); err == nil || !strings.Contains(err.Error(), "expected a branch name") {
			t.Fatalf("empty branch err = %v", err)
		}
	})
}

func TestGitFastForward(t *testing.T) {
	t.Parallel()

	t.Run("fetches origin and merges ff-only", func(t *testing.T) {
		t.Parallel()
		mock := executor.NewMockExecutor()
		mock.SetDefaultBehavior(nil, errors.New("unexpected command"))
		mock.ExpectCommandWithArgs("git", "-C", "/repo", "fetch", "origin", "main").
			WillSucceed("", 0).Once().Build()
		mock.ExpectCommandWithArgs("git", "-C", "/repo", "merge", "--ff-only", "origin/main").
			WillSucceed("Fast-forward\n", 0).Once().Build()

		if err := GitFastForward(mock)(context.Background(), "/repo", "main"); err != nil {
			t.Fatalf("GitFastForward: %v", err)
		}
		if err := mock.AssertExpectationsMet(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("continues with local origin/base when fetch fails offline", func(t *testing.T) {
		t.Parallel()
		mock := executor.NewMockExecutor()
		mock.SetDefaultBehavior(nil, errors.New("unexpected command"))
		mock.ExpectCommandWithArgs("git", "-C", "/repo", "fetch", "origin", "main").
			WillFail("fatal: unable to access remote\n", 128).Once().Build()
		mock.ExpectCommandWithArgs("git", "-C", "/repo", "merge", "--ff-only", "origin/main").
			WillSucceed("Updating aaa..bbb\n", 0).Once().Build()

		if err := GitFastForward(mock)(context.Background(), "/repo", "main"); err != nil {
			t.Fatalf("GitFastForward: %v", err)
		}
		if err := mock.AssertExpectationsMet(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("returns error when diverged", func(t *testing.T) {
		t.Parallel()
		mock := executor.NewMockExecutor()
		mock.SetDefaultBehavior(nil, errors.New("unexpected command"))
		mock.ExpectCommandWithArgs("git", "-C", "/repo", "fetch", "origin", "main").
			WillSucceed("", 0).Once().Build()
		mock.ExpectCommandWithArgs("git", "-C", "/repo", "merge", "--ff-only", "origin/main").
			WillFail("fatal: Not possible to fast-forward, aborting.\n", 128).Once().Build()

		err := GitFastForward(mock)(context.Background(), "/repo", "main")
		if err == nil || !strings.Contains(err.Error(), "Not possible to fast-forward") {
			t.Fatalf("err = %v", err)
		}
		if err := mock.AssertExpectationsMet(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("validation errors", func(t *testing.T) {
		t.Parallel()
		mock := executor.NewMockExecutor()
		if err := GitFastForward(nil)(context.Background(), "/repo", "main"); err == nil || !strings.Contains(err.Error(), "expected an executor") {
			t.Fatalf("nil exec err = %v", err)
		}
		if err := GitFastForward(mock)(context.Background(), "", "main"); err == nil || !strings.Contains(err.Error(), "expected a directory") {
			t.Fatalf("empty dir err = %v", err)
		}
		if err := GitFastForward(mock)(context.Background(), "/repo", ""); err == nil || !strings.Contains(err.Error(), "expected a branch") {
			t.Fatalf("empty base err = %v", err)
		}
	})
}
