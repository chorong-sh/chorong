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

func TestGitWorktreeAddExistingBranch(t *testing.T) {
	t.Parallel()

	t.Run("resets orphaned branch with zero commits ahead of origin/base", func(t *testing.T) {
		t.Parallel()
		mock := executor.NewMockExecutor()
		mock.SetDefaultBehavior(nil, errors.New("unexpected command"))
		mock.ExpectCommandWithArgs("git", "-C", "/repo", "fetch", "origin", "main").
			WillSucceed("", 0).Once().Build()
		mock.ExpectCommandWithArgs("git", "-C", "/repo", "rev-parse", "--verify", "--quiet", "refs/remotes/origin/main").
			WillSucceed("abc1234\n", 0).Once().Build()
		mock.ExpectCommandWithArgs("git", "-C", "/repo", "worktree", "add", "-b", "factory/PRJ-1", "/repo-wt/slot-1", "origin/main").
			WillFail("fatal: a branch named 'factory/PRJ-1' already exists\n", 128).Once().Build()
		mock.ExpectCommandWithArgs("git", "-C", "/repo", "rev-parse", "--verify", "--quiet", "refs/heads/factory/PRJ-1").
			WillSucceed("abc1234\n", 0).Once().Build()
		mock.ExpectCommandWithArgs("git", "-C", "/repo", "rev-list", "--count", "origin/main..refs/heads/factory/PRJ-1").
			WillSucceed("0\n", 0).Once().Build()
		mock.ExpectCommandWithArgs("git", "-C", "/repo", "worktree", "add", "-B", "factory/PRJ-1", "/repo-wt/slot-1", "origin/main").
			WillSucceed("", 0).Once().Build()

		if err := GitWorktreeAdd(mock)(context.Background(), "/repo", "/repo-wt/slot-1", "factory/PRJ-1", "main"); err != nil {
			t.Fatalf("GitWorktreeAdd: %v", err)
		}
		if err := mock.AssertExpectationsMet(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("preserves existing branch with unmerged commits and returns recovery hint", func(t *testing.T) {
		t.Parallel()
		mock := executor.NewMockExecutor()
		mock.SetDefaultBehavior(nil, errors.New("unexpected command"))
		mock.ExpectCommandWithArgs("git", "-C", "/repo", "fetch", "origin", "main").
			WillSucceed("", 0).Once().Build()
		mock.ExpectCommandWithArgs("git", "-C", "/repo", "rev-parse", "--verify", "--quiet", "refs/remotes/origin/main").
			WillSucceed("abc1234\n", 0).Once().Build()
		mock.ExpectCommandWithArgs("git", "-C", "/repo", "worktree", "add", "-b", "factory/PRJ-1", "/repo-wt/slot-1", "origin/main").
			WillFail("fatal: a branch named 'factory/PRJ-1' already exists\n", 128).Once().Build()
		mock.ExpectCommandWithArgs("git", "-C", "/repo", "rev-parse", "--verify", "--quiet", "refs/heads/factory/PRJ-1").
			WillSucceed("def5678\n", 0).Once().Build()
		mock.ExpectCommandWithArgs("git", "-C", "/repo", "rev-list", "--count", "origin/main..refs/heads/factory/PRJ-1").
			WillSucceed("2\n", 0).Once().Build()

		err := GitWorktreeAdd(mock)(context.Background(), "/repo", "/repo-wt/slot-1", "factory/PRJ-1", "main")
		if err == nil {
			t.Fatal("expected error for existing branch with unmerged commits")
		}
		for _, want := range []string{"already exists", "2 commit(s) ahead of origin/main", "git branch -d factory/PRJ-1"} {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("err = %q, want substring %q", err.Error(), want)
			}
		}
		if err := mock.AssertExpectationsMet(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("fails when existing branch is checked out in another worktree", func(t *testing.T) {
		t.Parallel()
		mock := executor.NewMockExecutor()
		mock.SetDefaultBehavior(nil, errors.New("unexpected command"))
		mock.ExpectCommandWithArgs("git", "-C", "/repo", "worktree", "add", "-b", "factory/PRJ-1", "/repo-wt/slot-2").
			WillFail("fatal: a branch named 'factory/PRJ-1' already exists\n", 128).Once().Build()
		mock.ExpectCommandWithArgs("git", "-C", "/repo", "rev-parse", "--verify", "--quiet", "refs/heads/factory/PRJ-1").
			WillSucceed("abc1234\n", 0).Once().Build()
		mock.ExpectCommandWithArgs("git", "-C", "/repo", "rev-list", "--count", "HEAD..refs/heads/factory/PRJ-1").
			WillSucceed("0\n", 0).Once().Build()
		mock.ExpectCommandWithArgs("git", "-C", "/repo", "worktree", "add", "-B", "factory/PRJ-1", "/repo-wt/slot-2").
			WillFail("fatal: 'factory/PRJ-1' is already used by worktree at '/repo-wt/slot-1'\n", 128).Once().Build()

		err := GitWorktreeAdd(mock)(context.Background(), "/repo", "/repo-wt/slot-2", "factory/PRJ-1", "")
		if err == nil || !strings.Contains(err.Error(), "already used by worktree") {
			t.Fatalf("err = %v, want already used by worktree", err)
		}
		if err := mock.AssertExpectationsMet(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("returns original error when branch does not exist", func(t *testing.T) {
		t.Parallel()
		mock := executor.NewMockExecutor()
		mock.SetDefaultBehavior(nil, errors.New("unexpected command"))
		mock.ExpectCommandWithArgs("git", "-C", "/repo", "worktree", "add", "-b", "factory/PRJ-1", "/repo-wt/slot-1").
			WillFail("fatal: '/repo-wt/slot-1' already exists\n", 128).Once().Build()
		mock.ExpectCommandWithArgs("git", "-C", "/repo", "rev-parse", "--verify", "--quiet", "refs/heads/factory/PRJ-1").
			WillFail("", 1).Once().Build()

		err := GitWorktreeAdd(mock)(context.Background(), "/repo", "/repo-wt/slot-1", "factory/PRJ-1", "")
		if err == nil || !strings.Contains(err.Error(), "'/repo-wt/slot-1' already exists") {
			t.Fatalf("err = %v", err)
		}
		if err := mock.AssertExpectationsMet(); err != nil {
			t.Fatal(err)
		}
	})
}

func TestGitBranchDelete(t *testing.T) {
	t.Parallel()

	t.Run("deletes existing merged branch with -d", func(t *testing.T) {
		t.Parallel()
		mock := executor.NewMockExecutor()
		mock.SetDefaultBehavior(nil, errors.New("unexpected command"))
		mock.ExpectCommandWithArgs("git", "-C", "/repo", "rev-parse", "--verify", "--quiet", "refs/heads/factory/PRJ-1").
			WillSucceed("abc1234\n", 0).Once().Build()
		mock.ExpectCommandWithArgs("git", "-C", "/repo", "branch", "-d", "factory/PRJ-1").
			WillSucceed("Deleted branch factory/PRJ-1 (was abc1234).\n", 0).Once().Build()

		if err := GitBranchDelete(mock)(context.Background(), "/repo", "factory/PRJ-1"); err != nil {
			t.Fatalf("GitBranchDelete: %v", err)
		}
		if err := mock.AssertExpectationsMet(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("ignores missing branch", func(t *testing.T) {
		t.Parallel()
		mock := executor.NewMockExecutor()
		mock.SetDefaultBehavior(nil, errors.New("unexpected command"))
		mock.ExpectCommandWithArgs("git", "-C", "/repo", "rev-parse", "--verify", "--quiet", "refs/heads/factory/PRJ-1").
			WillFail("", 1).Once().Build()

		if err := GitBranchDelete(mock)(context.Background(), "/repo", "factory/PRJ-1"); err != nil {
			t.Fatalf("GitBranchDelete missing branch: %v", err)
		}
		if err := mock.AssertExpectationsMet(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("preserves branch with unmerged commits and returns error", func(t *testing.T) {
		t.Parallel()
		mock := executor.NewMockExecutor()
		mock.SetDefaultBehavior(nil, errors.New("unexpected command"))
		mock.ExpectCommandWithArgs("git", "-C", "/repo", "rev-parse", "--verify", "--quiet", "refs/heads/factory/PRJ-1").
			WillSucceed("def5678\n", 0).Once().Build()
		mock.ExpectCommandWithArgs("git", "-C", "/repo", "branch", "-d", "factory/PRJ-1").
			WillFail("error: The branch 'factory/PRJ-1' is not fully merged.\n", 1).Once().Build()

		err := GitBranchDelete(mock)(context.Background(), "/repo", "factory/PRJ-1")
		if err == nil || !strings.Contains(err.Error(), "not fully merged") {
			t.Fatalf("err = %v, want not fully merged", err)
		}
		if err := mock.AssertExpectationsMet(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("validation errors", func(t *testing.T) {
		t.Parallel()
		mock := executor.NewMockExecutor()
		if err := GitBranchDelete(nil)(context.Background(), "/repo", "factory/PRJ-1"); err == nil || !strings.Contains(err.Error(), "expected an executor") {
			t.Fatalf("nil exec err = %v", err)
		}
		if err := GitBranchDelete(mock)(context.Background(), "", "factory/PRJ-1"); err == nil || !strings.Contains(err.Error(), "expected a directory") {
			t.Fatalf("empty dir err = %v", err)
		}
		if err := GitBranchDelete(mock)(context.Background(), "/repo", ""); err == nil || !strings.Contains(err.Error(), "expected a branch name") {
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
