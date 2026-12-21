package main

import (
	"reflect"
	"testing"
)

func TestGitChangeDirs(t *testing.T) {
	t.Parallel()
	const cwd, home = "/start", "/home/u"
	for _, tt := range []struct {
		cmd  string
		want []string
	}{
		// Read-only git and other programs pass.
		{"git status", nil},
		{"git log --oneline -5", nil},
		{"git diff HEAD~1 && git show HEAD", nil},
		{"git fetch origin; git rev-parse HEAD", nil},
		{"git stash list", nil},
		{"git stash show -p", nil},
		{"git tag", nil},
		{"git tag -l 'v*'", nil},
		{"git branch -a", nil},
		{"git branch -vv --list", nil},
		{"git worktree list", nil},
		{"git worktree prune", nil},
		{"git worktree prune -v", nil},
		{"git worktree prune --dry-run --expire now", nil},
		{"git -C /repo worktree prune", nil},
		{"echo git commit", nil},
		{"ls; make test", nil},
		{"", nil},
		// State-changing git, in the starting directory.
		{"git commit -m x", []string{"/start"}},
		{"git add -A && git commit -m 'a && b'", []string{"/start"}},
		{"git checkout main", []string{"/start"}},
		{"git switch -c topic", []string{"/start"}},
		{"git merge topic", []string{"/start"}},
		{"git rebase main", []string{"/start"}},
		{"git reset --hard", []string{"/start"}},
		{"git stash", []string{"/start"}},
		{"git stash pop", []string{"/start"}},
		{"git pull --rebase", []string{"/start"}},
		{"git cherry-pick abc", []string{"/start"}},
		{"git revert abc", []string{"/start"}},
		{"git am < p.patch", []string{"/start"}},
		{"git apply p.patch", []string{"/start"}},
		{"git clean -fdx", []string{"/start"}},
		{"git restore a.go", []string{"/start"}},
		{"git rm a.go", []string{"/start"}},
		{"git mv a.go b.go", []string{"/start"}},
		{"git tag v1", []string{"/start"}},
		{"git branch -d old", []string{"/start"}},
		{"git branch -D old", []string{"/start"}},
		{"git branch -m new", []string{"/start"}},
		{"git branch --delete old", []string{"/start"}},
		// worktree add to an outside path without -f/--force/-B targets the
		// worktree path rather than the starting directory.
		{"git worktree add ../wt", []string{"/wt"}},
		{"git worktree add -b feat ../wt origin/main", []string{"/wt"}},
		{"git worktree add --detach ../wt", []string{"/wt"}},
		{"git worktree add --lock --reason wip ../wt", []string{"/wt"}},
		{"git worktree add -- ../wt", []string{"/wt"}},
		{"git worktree add sub/wt", []string{"/start/sub/wt"}},
		{"git worktree add -f ../wt", []string{"/start"}},
		{"git worktree add --force ../wt", []string{"/start"}},
		{"git worktree add -B main ../wt", []string{"/start"}},
		{"git worktree add -dB main ../wt", []string{"/start"}},
		{"git worktree add ../wt -f", []string{"/start"}},
		{"git worktree add ../wt -B main", []string{"/start"}},
		{"git worktree add $WT", []string{"/start"}},
		{"git worktree add \"$HOME/wt\"", []string{"/home/u/wt"}},
		{"git worktree add \"${HOME}/wt\"", []string{"/home/u/wt"}},
		// worktree remove charges its resolved target path rather than the
		// starting directory; unknown flags, missing/extra args, or
		// unresolvable paths fall back conservatively to the starting dir.
		{"git worktree remove ../wt", []string{"/wt"}},
		{"git worktree remove -f ../wt", []string{"/wt"}},
		{"git worktree remove -ff ../wt", []string{"/wt"}},
		{"git worktree remove --force ../wt", []string{"/wt"}},
		{"git worktree remove --no-force ../wt", []string{"/wt"}},
		{"git worktree remove -- ../wt", []string{"/wt"}},
		{"git worktree remove ../wt -f", []string{"/wt"}},
		{"git worktree remove /tmp/wt", []string{"/tmp/wt"}},
		{"git worktree remove \"$HOME/wt\"", []string{"/home/u/wt"}},
		{"git worktree remove \"${HOME}/wt\"", []string{"/home/u/wt"}},
		{"git worktree remove sub/wt", []string{"/start/sub/wt"}},
		{"git worktree remove wt", []string{"/start/wt"}},
		{"git worktree remove .", []string{"/start"}},
		{"git worktree remove", []string{"/start"}},
		{"git worktree remove -f", []string{"/start"}},
		{"git worktree remove ../wt ../wt2", []string{"/start"}},
		{"git worktree remove -- ../wt -f", []string{"/start"}},
		{"git worktree remove -x ../wt", []string{"/start"}},
		{"git worktree remove --unknown ../wt", []string{"/start"}},
		{"git worktree remove --force=yes ../wt", []string{"/start"}},
		{"git worktree remove $WT", []string{"/start"}},
		{"git worktree remove \"`echo /tmp/wt`\"", []string{"/start"}},
		{"git worktree", []string{"/start"}},
		{"git worktree move ../wt ../wt2", []string{"/start"}},
		{"git worktree lock ../wt", []string{"/start"}},
		{"git worktree unlock ../wt", []string{"/start"}},
		{"git worktree repair", []string{"/start"}},
		{"git -C /repo worktree add ../wt", []string{"/wt"}},
		{"git -C /repo worktree add sub/wt", []string{"/repo/sub/wt"}},
		{"git -C /repo worktree add -f ../wt", []string{"/repo"}},
		{"git -C /repo worktree remove ../wt", []string{"/wt"}},
		{"git -C /repo worktree remove -f ../wt", []string{"/wt"}},
		{"git -C /repo worktree remove sub/wt", []string{"/repo/sub/wt"}},
		{"git -C /repo worktree remove wt", []string{"/repo/wt"}},
		{"git -C /repo worktree remove $WT", []string{"/repo"}},
		// Global options before the subcommand.
		{"git -c user.name=x commit -m y", []string{"/start"}},
		{"git --no-pager -c a=b status", nil},
		{"/usr/bin/git commit", []string{"/start"}},
		// Prefixes.
		{"GIT_EDITOR=true git rebase --continue", []string{"/start"}},
		{"env GIT_EDITOR=true git commit", []string{"/start"}},
		{"env -u FOO git commit", []string{"/start"}},
		{"command git commit", []string{"/start"}},
		{"nohup git pull &", []string{"/start"}},
		{"time git commit", []string{"/start"}},
		// Separators.
		{"make && git commit -m x", []string{"/start"}},
		{"false || git reset --hard", []string{"/start"}},
		{"git log | head; git commit", []string{"/start"}},
		{"echo $(git commit -m x)", []string{"/start"}},
		{"(git commit -m x)", []string{"/start"}},
		{"echo hi\ngit commit -m x", []string{"/start"}},
		{"bash -c 'git commit -m x'", []string{"/start"}},
		// cd joined purely by top-level && counts only in the cd target.
		{"cd /repo && git rebase main", []string{"/repo"}},
		{"cd /repo; git status", nil},
		{"cd /repo; git rebase main", []string{"/repo", "/start"}},
		{"cd /repo\ngit rebase main", []string{"/repo", "/start"}},
		{"cd /repo || git rebase main", []string{"/repo", "/start"}},
		{"(cd /repo && git rebase main)", []string{"/repo"}},
		{"(cd /repo) && git rebase main", []string{"/repo", "/start"}},
		{"(cd /repo && git checkout x) && git commit", []string{"/repo", "/start"}},
		{"cd /repo | true && git checkout x", []string{"/repo", "/start"}},
		{"true | cd /repo && git checkout x", []string{"/repo", "/start"}},
		{"cd /repo && (git checkout x)", []string{"/repo", "/start"}},
		{"cd /repo && false || git checkout x", []string{"/repo", "/start"}},
		{"cd sub && git commit", []string{"/start/sub"}},
		{"cd ~/src/repo && git commit", []string{"/home/u/src/repo"}},
		{"cd \"$HOME/src/repo\" && git commit", []string{"/home/u/src/repo"}},
		{"cd $HOME/src/repo && git commit", []string{"/home/u/src/repo"}},
		{"cd \"$HOME\" && git commit", []string{"/home/u"}},
		{"cd \"${HOME}/src/repo\" && git commit", []string{"/home/u/src/repo"}},
		{"cd \"${HOME}\" && git commit", []string{"/home/u"}},
		{"cd \"$HOME/$SUB\" && git commit", []string{"/start"}},
		{"cd \"$HOME_OTHER/x\" && git commit", []string{"/start"}},
		{"cd && git commit", []string{"/home/u"}},
		{"cd /a && cd b && git commit", []string{"/a/b"}},
		{"cd /a; cd b && git commit", []string{"/a/b", "/start"}},
		{"cd /a; cd /b && git commit", []string{"/b"}},
		{"cd /a && cd - && git commit", []string{"/a", "/start"}},
		{"cd $REPO && git commit", []string{"/start"}},
		{"cd /outside 2>&1 && git checkout x", []string{"/outside"}},
		{"cd /scratch && git clone --shared /start /clone && cd /clone && git remote set-url origin u && git fetch && git checkout main", []string{"/clone"}},
		{"pushd /repo && git commit", []string{"/repo"}},
		{"git -C /repo reset --hard", []string{"/repo"}},
		{"git -C sub commit", []string{"/start/sub"}},
		{"git -C /repo -C sub commit", []string{"/repo/sub"}},
		{"git -C /repo log", nil},
		{"cd /a && git -C sub commit", []string{"/a/sub"}},
		{"cd /a; git -C sub commit", []string{"/a/sub", "/start/sub"}},
		{"git --work-tree=/repo checkout .", []string{"/repo"}},
		{"git --git-dir /repo/.git reset", []string{"/repo/.git"}},
		// Heredocs are skipped as data; commands after the terminator still count.
		{"cat > notes.txt <<'EOF'\ngit checkout main\nEOF\n", nil},
		{"cat > notes.txt <<'EOF'\ngit checkout main\nEOF", nil},
		{"cat > notes.txt <<EOF\ngit checkout main\nEOF\ngit switch -c x", []string{"/start"}},
		{"cat > notes.txt <<-EOF\n\tgit checkout main\n\tEOF\n", nil},
		{"cat > notes.txt <<-EOF\n\tgit checkout main\n\tEOF\ngit reset --hard", []string{"/start"}},
		{"cat > notes.txt <<\"EOF\"\ngit checkout main\nEOF\n", nil},
		{"cat > notes.txt <<\\EOF\ngit checkout main\nEOF\n", nil},
		{"cat <<< 'git checkout main'", nil},
		{"cat <<< 'hello'\ngit checkout main", []string{"/start"}},
		{"cat <<'EOF' > notes.txt && git commit -m x\ngit status\nEOF\n", []string{"/start"}},
	} {
		got := gitChangeDirs(tt.cmd, cwd, home)
		if !reflect.DeepEqual(got, tt.want) {
			t.Errorf("gitChangeDirs(%q) = %q, want %q", tt.cmd, got, tt.want)
		}
	}
}

func TestGitChangeListUnresolvedCD(t *testing.T) {
	t.Parallel()
	const cwd = "/start"
	for _, tt := range []struct {
		name string
		cmd  string
		home string
		want []gitChange
	}{
		{
			name: "variable cd target",
			cmd:  "S=/tmp/x; cd $S && git commit -m msg",
			home: "/home/u",
			want: []gitChange{{dir: "/start", sub: "commit", unresolved: unresolvedCD{cmd: "cd", target: "$S"}}},
		},
		{
			name: "pushd variable target",
			cmd:  "pushd $S && git commit -m msg",
			home: "/home/u",
			want: []gitChange{{dir: "/start", sub: "commit", unresolved: unresolvedCD{cmd: "pushd", target: "$S"}}},
		},
		{
			name: "literal $HOME target resolves",
			cmd:  `cd "$HOME/x" && git commit -m msg`,
			home: "/home/u",
			want: []gitChange{{dir: "/home/u/x", sub: "commit"}},
		},
		{
			name: "$HOME target with empty HOME is unresolved",
			cmd:  `cd "$HOME/x" && git commit -m msg`,
			home: "",
			want: []gitChange{{dir: "/start", sub: "commit", unresolved: unresolvedCD{cmd: "cd", target: "$HOME/x"}}},
		},
		{
			name: "$HOME with trailing variable is unresolved",
			cmd:  `cd "$HOME/$SUB" && git commit -m msg`,
			home: "/home/u",
			want: []gitChange{{dir: "/start", sub: "commit", unresolved: unresolvedCD{cmd: "cd", target: "$HOME/$SUB"}}},
		},
		{
			name: "cd dash is unresolved",
			cmd:  "cd - && git commit -m msg",
			home: "/home/u",
			want: []gitChange{{dir: "/start", sub: "commit", unresolved: unresolvedCD{cmd: "cd", target: "-"}}},
		},
		{
			name: "later absolute cd clears unresolved",
			cmd:  "cd $S && cd /other && git commit -m msg",
			home: "/home/u",
			want: []gitChange{{dir: "/other", sub: "commit"}},
		},
		{
			name: "explicit absolute git -C ignores unresolved cd",
			cmd:  "cd $S && git -C /other commit -m msg",
			home: "/home/u",
			want: []gitChange{{dir: "/other", sub: "commit"}},
		},
		{
			name: "literal cd with semicolon has no unresolved target",
			cmd:  "cd /outside; git commit -m msg",
			home: "/home/u",
			want: []gitChange{{dir: "/outside", sub: "commit"}, {dir: "/start", sub: "commit"}},
		},
		{
			name: "unresolved cd propagates into bash -c",
			cmd:  "cd $S && bash -c 'git commit -m msg'",
			home: "/home/u",
			want: []gitChange{{dir: "/start", sub: "commit", unresolved: unresolvedCD{cmd: "cd", target: "$S"}}},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := gitChangeList(tt.cmd, cwd, tt.home)
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("gitChangeList(%q) = %+v, want %+v", tt.cmd, got, tt.want)
			}
		})
	}
}
