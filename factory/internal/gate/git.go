package gate

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	executor "github.com/jaeyeom/go-cmdexec"
)

// gitCommandTimeout matches the herdr and gh call timeout.
// A stuck git command becomes a reason instead of hanging the command.
const gitCommandTimeout = 60 * time.Second

// GitStatus returns the function Inputs.GitStatus expects.
// It runs `git -C dir status --porcelain` through exec.
// A non-zero exit or an executor error is returned as an error.
// Successful porcelain text is returned unchanged.
func GitStatus(exec executor.Executor) func(context.Context, string) (string, error) {
	return func(ctx context.Context, dir string) (string, error) {
		return gitOutput(ctx, exec, "git status", dir, "status", "--porcelain")
	}
}

// GitBranch returns the function Inputs.GitBranch expects.
// It runs `git -C dir rev-parse --abbrev-ref HEAD`.
// A detached HEAD is the name HEAD. A non-zero exit is an error.
func GitBranch(exec executor.Executor) func(context.Context, string) (string, error) {
	return func(ctx context.Context, dir string) (string, error) {
		out, err := gitOutput(ctx, exec, "git rev-parse", dir, "rev-parse", "--abbrev-ref", "HEAD")
		if err != nil {
			return "", err
		}
		name := strings.TrimSpace(out)
		if name == "" || strings.ContainsAny(name, "\r\n") {
			return "", fmt.Errorf("git rev-parse: expected one branch name, found %q", out)
		}
		return name, nil
	}
}

// GitAhead returns the function Inputs.GitAhead expects.
// It runs `git -C dir rev-list --count origin/<base>..HEAD` and does not fetch.
// base is the branch name, not a remote-tracking ref.
// A count of zero includes a checkout that is behind origin/base:
// the check is commits on HEAD that are not on that ref, not equality with it.
// An empty base is an error and does not run git.
func GitAhead(exec executor.Executor) func(context.Context, string, string) (int, error) {
	return func(ctx context.Context, dir, base string) (int, error) {
		if base == "" {
			return 0, errors.New("git rev-list: expected a branch, found empty")
		}
		rev := "origin/" + base + "..HEAD"
		out, err := gitOutput(ctx, exec, "git rev-list", dir, "rev-list", "--count", rev)
		if err != nil {
			return 0, err
		}
		text := strings.TrimSpace(out)
		n, convErr := strconv.Atoi(text)
		if convErr != nil {
			return 0, fmt.Errorf("git rev-list: expected an integer, found %q", out)
		}
		if n < 0 {
			return 0, fmt.Errorf("git rev-list: expected a non-negative count, found %d", n)
		}
		return n, nil
	}
}

// GitStashCount returns the number of lines from `git -C dir stash list`.
// An empty list is zero. A non-zero exit is an error.
func GitStashCount(exec executor.Executor) func(context.Context, string) (int, error) {
	return func(ctx context.Context, dir string) (int, error) {
		out, err := gitOutput(ctx, exec, "git stash list", dir, "stash", "list")
		if err != nil {
			return 0, err
		}
		return stashLines(out), nil
	}
}

// GitWorktreeAdd creates a git worktree at worktreeDir on a new branch from
// origin/<base> when base is non-empty (fetching origin <base> first and
// falling back to local base when origin/<base> does not exist), or from HEAD
// when base is empty. If branch already exists with zero commits ahead of the
// start point and is not checked out in another worktree, it resets branch with
// -B; if branch has unmerged commits, it preserves the branch and returns an
// error with a recovery hint.
func GitWorktreeAdd(exec executor.Executor) func(ctx context.Context, repoDir, worktreeDir, branch, base string) error {
	return func(ctx context.Context, repoDir, worktreeDir, branch, base string) error {
		if exec == nil {
			return errors.New("git worktree add: expected an executor, found nil")
		}
		if repoDir == "" {
			return errors.New("git worktree add: expected a directory, found empty")
		}
		if worktreeDir == "" {
			return errors.New("git worktree add: expected a worktree directory, found empty")
		}
		if branch == "" {
			return errors.New("git worktree add: expected a branch name, found empty")
		}
		args := []string{"worktree", "add", "-b", branch, worktreeDir}
		startPoint := ""
		if base != "" {
			var err error
			startPoint, err = worktreeStartPoint(ctx, exec, repoDir, base)
			if err != nil {
				return err
			}
			args = append(args, startPoint)
		}
		result, err := gitExecute(ctx, exec, "git worktree add", repoDir, args...)
		if err != nil {
			return err
		}
		if result.ExitCode == 0 {
			return nil
		}
		addErr := gitFailure("git worktree add", result)
		return recoverExistingWorktreeBranch(ctx, exec, repoDir, worktreeDir, branch, startPoint, addErr)
	}
}

func recoverExistingWorktreeBranch(ctx context.Context, exec executor.Executor, repoDir, worktreeDir, branch, startPoint string, addErr error) error {
	exists, err := gitRefExists(ctx, exec, repoDir, "refs/heads/"+branch)
	if err != nil {
		return err
	}
	if !exists {
		return addErr
	}
	baseRef := startPoint
	if baseRef == "" {
		baseRef = "HEAD"
	}
	ahead, ok, err := gitBranchAhead(ctx, exec, repoDir, baseRef, branch)
	if err != nil {
		return err
	}
	if !ok {
		return addErr
	}
	if ahead > 0 {
		return fmt.Errorf("%w (existing branch %s has %d commit(s) ahead of %s; inspect or remove it with git branch -d %s)", addErr, branch, ahead, baseRef, branch)
	}
	retryArgs := []string{"worktree", "add", "-B", branch, worktreeDir}
	if startPoint != "" {
		retryArgs = append(retryArgs, startPoint)
	}
	_, err = gitOutput(ctx, exec, "git worktree add", repoDir, retryArgs...)
	return err
}

func gitBranchAhead(ctx context.Context, exec executor.Executor, dir, baseRef, branch string) (int, bool, error) {
	rev := baseRef + "..refs/heads/" + branch
	result, err := gitExecute(ctx, exec, "git rev-list", dir, "rev-list", "--count", rev)
	if err != nil {
		return 0, false, err
	}
	if result.ExitCode != 0 {
		return 0, false, nil
	}
	n, convErr := strconv.Atoi(strings.TrimSpace(result.Output))
	if convErr != nil || n < 0 {
		return 0, false, nil
	}
	return n, true, nil
}

// GitFastForward fetches origin/<base> (best-effort) and fast-forwards the
// current branch in dir to origin/<base> with `git merge --ff-only`.
// A non-zero exit from fetch is ignored so a local origin/<base> ref (for
// example after a local push while offline) can still fast-forward.
func GitFastForward(exec executor.Executor) func(ctx context.Context, dir, base string) error {
	return func(ctx context.Context, dir, base string) error {
		if exec == nil {
			return errors.New("git merge --ff-only: expected an executor, found nil")
		}
		if dir == "" {
			return errors.New("git merge --ff-only: expected a directory, found empty")
		}
		branch := strings.TrimPrefix(base, "origin/")
		if branch == "" {
			return errors.New("git merge --ff-only: expected a branch, found empty")
		}
		if err := gitFetchBestEffort(ctx, exec, dir, branch); err != nil {
			return err
		}
		_, err := gitOutput(ctx, exec, "git merge --ff-only", dir, "merge", "--ff-only", "origin/"+branch)
		return err
	}
}

func worktreeStartPoint(ctx context.Context, exec executor.Executor, repoDir, base string) (string, error) {
	branch := strings.TrimPrefix(base, "origin/")
	if branch == "" {
		return base, nil
	}
	if err := gitFetchBestEffort(ctx, exec, repoDir, branch); err != nil {
		return "", err
	}
	remoteRef := "origin/" + branch
	ok, err := gitRefExists(ctx, exec, repoDir, "refs/remotes/"+remoteRef)
	if err != nil {
		return "", err
	}
	if ok {
		return remoteRef, nil
	}
	return base, nil
}

func gitFetchBestEffort(ctx context.Context, exec executor.Executor, dir, branch string) error {
	result, err := gitExecute(ctx, exec, "git fetch", dir, "fetch", "origin", branch)
	if err != nil {
		return err
	}
	if result.ExitCode != 0 {
		slog.Debug("git fetch origin failed; continuing with local refs", "dir", dir, "branch", branch, "err", gitFailure("git fetch", result))
	}
	return nil
}

func gitRefExists(ctx context.Context, exec executor.Executor, dir, ref string) (bool, error) {
	result, err := gitExecute(ctx, exec, "git rev-parse", dir, "rev-parse", "--verify", "--quiet", ref)
	if err != nil {
		return false, err
	}
	return result.ExitCode == 0, nil
}

// GitWorktreeRemove removes a git worktree at worktreeDir.
func GitWorktreeRemove(exec executor.Executor) func(ctx context.Context, repoDir, worktreeDir string) error {
	return func(ctx context.Context, repoDir, worktreeDir string) error {
		if worktreeDir == "" {
			return errors.New("git worktree remove: expected a worktree directory, found empty")
		}
		_, err := gitOutput(ctx, exec, "git worktree remove", repoDir, "worktree", "remove", worktreeDir)
		return err
	}
}

// GitBranchDelete deletes branch in repoDir using safe `git branch -d`.
// If refs/heads/<branch> does not exist, it returns nil.
// If branch has unmerged commits, `git branch -d` refuses and its error is returned.
func GitBranchDelete(exec executor.Executor) func(ctx context.Context, repoDir, branch string) error {
	return func(ctx context.Context, repoDir, branch string) error {
		if exec == nil {
			return errors.New("git branch -d: expected an executor, found nil")
		}
		if repoDir == "" {
			return errors.New("git branch -d: expected a directory, found empty")
		}
		if branch == "" {
			return errors.New("git branch -d: expected a branch name, found empty")
		}
		exists, err := gitRefExists(ctx, exec, repoDir, "refs/heads/"+branch)
		if err != nil {
			return err
		}
		if !exists {
			return nil
		}
		_, err = gitOutput(ctx, exec, "git branch -d", repoDir, "branch", "-d", branch)
		return err
	}
}

func stashLines(out string) int {
	n := 0
	for _, line := range strings.Split(out, "\n") {
		if strings.TrimSpace(line) != "" {
			n++
		}
	}
	return n
}

func gitOutput(ctx context.Context, exec executor.Executor, label, dir string, args ...string) (string, error) {
	result, err := gitExecute(ctx, exec, label, dir, args...)
	if err != nil {
		return "", err
	}
	if result.ExitCode != 0 {
		return "", gitFailure(label, result)
	}
	return result.Output, nil
}

func gitExecute(ctx context.Context, exec executor.Executor, label, dir string, args ...string) (*executor.ExecutionResult, error) {
	if exec == nil {
		return nil, fmt.Errorf("%s: expected an executor, found nil", label)
	}
	if dir == "" {
		return nil, fmt.Errorf("%s: expected a directory, found empty", label)
	}
	full := make([]string, 0, len(args)+2)
	full = append(full, "-C", dir)
	full = append(full, args...)
	result, err := exec.Execute(ctx, executor.ToolConfig{
		Command: "git",
		Args:    full,
		Timeout: gitCommandTimeout,
	})
	if err != nil {
		return nil, fmt.Errorf("%s: %w", label, err)
	}
	if result == nil {
		return nil, fmt.Errorf("%s: expected an execution result, found nil", label)
	}
	return result, nil
}

func gitFailure(label string, result *executor.ExecutionResult) error {
	detail := strings.TrimSpace(result.Stderr)
	if detail == "" {
		detail = strings.TrimSpace(result.Output)
	}
	if detail == "" {
		return fmt.Errorf("%s: expected success, found exit %d", label, result.ExitCode)
	}
	return fmt.Errorf("%s: %s", label, detail)
}
