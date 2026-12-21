package main

import (
	"path/filepath"
	"slices"
	"strings"
)

// gitChanging are the git subcommands that change a checkout. stash,
// tag, branch and worktree also have read-only forms; gitChanges tells
// them apart.
var gitChanging = map[string]bool{
	"checkout": true, "switch": true, "commit": true, "merge": true,
	"rebase": true, "reset": true, "stash": true, "pull": true,
	"cherry-pick": true, "revert": true, "am": true, "apply": true,
	"clean": true, "restore": true, "rm": true, "mv": true, "add": true,
	"tag": true, "branch": true, "worktree": true,
}

// gitChangeDirs returns the directories where command, a Bash tool
// command run in cwd, runs a git subcommand that changes a checkout. It
// is a conservative reading, not a shell: it splits at ; & | && || ( )
// and newlines, skips heredoc bodies, variable assignments and the env,
// command, exec, nohup and time prefixes, reads sh/bash/zsh -c scripts,
// and follows cd, pushd and git -C, --work-tree and --git-dir. A git
// command joined to a cd solely by top-level && counts only in the cd
// target; after ;, ||, |, newlines, or a subshell boundary, it counts
// in both the cd target and the directory the command started in. A cd
// it cannot resolve (a variable, cd -) leaves the directory as it was.
func gitChangeDirs(command, cwd, home string) []string {
	var out []string
	for _, c := range gitChangeList(command, cwd, home) {
		if !slices.Contains(out, c.dir) {
			out = append(out, c.dir)
		}
	}
	return out
}

// gitChange is a state-changing git command: the directory it runs in,
// its subcommand (such as switch), and any unresolved cd/pushd target
// that caused it to fall back to dir.
type gitChange struct {
	dir, sub   string
	unresolved unresolvedCD
}

// unresolvedCD records a cd or pushd whose target could not be resolved
// statically.
type unresolvedCD struct {
	cmd    string
	target string
}

// gitChangeList is gitChangeDirs with each command's subcommand, in the
// order read, without repeats.
func gitChangeList(command, cwd, home string) []gitChange {
	var out []gitChange
	add := func(c gitChange) {
		if !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	scanCommands(command, cwd, home, add)
	return out
}

// scanCommands reads each simple command of script in turn, starting in
// cwd, and reports the state-changing git commands.
func scanCommands(script, cwd, home string, add func(gitChange)) {
	dir, moved, exact := cwd, false, true
	var unres unresolvedCD
	prevSep := sepNone
	subAdd := func(curDir string, u unresolvedCD) func(gitChange) {
		if u.target == "" {
			return add
		}
		return func(c gitChange) {
			if c.unresolved.target == "" && (c.dir == curDir || c.dir == cwd) {
				c.unresolved = u
			}
			add(c)
		}
	}
	for _, cmd := range splitCommands(script) {
		words := stripPrefixes(cmd.words)
		if len(words) > 0 {
			switch name := filepath.Base(words[0]); name {
			case "cd", "pushd":
				if target, abs, bad := cdTarget(words[1:], dir, home); bad == "" {
					dir = target
					exact = prevSep != sepPipe && (abs || exact)
					if exact {
						unres = unresolvedCD{}
					}
				} else {
					exact = false
					unres = unresolvedCD{cmd: name, target: bad}
				}
				moved = true
			case "sh", "bash", "zsh":
				if i := slices.Index(words, "-c"); i > 0 && i+1 < len(words) {
					wrapped := subAdd(dir, unres)
					scanCommands(words[i+1], dir, home, wrapped)
					if moved && !exact {
						scanCommands(words[i+1], cwd, home, wrapped)
					}
				}
			case "eval":
				wrapped := subAdd(dir, unres)
				scanCommands(strings.Join(words[1:], " "), dir, home, wrapped)
				if moved && !exact {
					scanCommands(strings.Join(words[1:], " "), cwd, home, wrapped)
				}
			case "git":
				if target, sub, usedDir, ok := gitTarget(words[1:], dir, home); ok {
					var u unresolvedCD
					if usedDir {
						u = unres
					}
					add(gitChange{dir: target, sub: sub, unresolved: u})
					if moved && !exact {
						if again, _, againUsedDir, _ := gitTarget(words[1:], cwd, home); again != "" {
							var au unresolvedCD
							if againUsedDir {
								au = unres
							}
							add(gitChange{dir: again, sub: sub, unresolved: au})
						}
					}
				}
			}
		}
		if moved && cmd.sep != sepAnd {
			exact = false
		}
		prevSep = cmd.sep
	}
}

// stripPrefixes drops leading NAME=value words and the env, command,
// exec, nohup, time and builtin prefixes.
func stripPrefixes(words []string) []string {
	for len(words) > 0 {
		switch w := words[0]; {
		case isAssignment(w), plainPrefixes[w]:
			words = words[1:]
		case w == "env":
			words = skipEnvOptions(words[1:])
		default:
			return words
		}
	}
	return words
}

// plainPrefixes run the rest of the command line as a command.
var plainPrefixes = map[string]bool{"command": true, "exec": true, "nohup": true, "time": true, "builtin": true}

// skipEnvOptions drops env's options; -u, -S and -C take a value.
func skipEnvOptions(words []string) []string {
	for len(words) > 0 && strings.HasPrefix(words[0], "-") {
		if (words[0] == "-u" || words[0] == "-S" || words[0] == "-C") && len(words) > 1 {
			words = words[1:]
		}
		words = words[1:]
	}
	return words
}

func isAssignment(w string) bool {
	name, _, ok := strings.Cut(w, "=")
	if !ok || name == "" {
		return false
	}
	for i, r := range name {
		if r == '_' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || i > 0 && r >= '0' && r <= '9' {
			continue
		}
		return false
	}
	return true
}

// cdTarget is where cd args moves from dir, whether the target is
// independent of dir (absolute or home), and the raw unresolved target
// when it cannot be resolved statically (empty on success).
func cdTarget(args []string, dir, home string) (string, bool, string) {
	for len(args) > 0 && strings.HasPrefix(args[0], "-") && args[0] != "-" {
		if args[0] == "--" {
			args = args[1:]
			break
		}
		args = args[1:]
	}
	if len(args) == 0 {
		if home == "" {
			return "", false, "$HOME"
		}
		return home, true, ""
	}
	raw := args[0]
	if raw == "-" {
		return "", false, raw
	}
	target, ok := expandHome(raw, home)
	if !ok {
		return "", false, raw
	}
	return joinDir(dir, target), filepath.IsAbs(target), ""
}

// expandHome expands a leading ~, $HOME, or ${HOME} using home, and
// rejects targets that still contain shell variable or command
// substitution characters.
func expandHome(target, home string) (string, bool) {
	for _, prefix := range []string{"~", "$HOME", "${HOME}"} {
		if target == prefix {
			if home == "" {
				return "", false
			}
			return home, true
		}
		if strings.HasPrefix(target, prefix+"/") {
			if home == "" {
				return "", false
			}
			rest := target[len(prefix):]
			if strings.ContainsAny(rest, "$`") {
				return "", false
			}
			return home + rest, true
		}
	}
	if strings.ContainsAny(target, "$`") {
		return "", false
	}
	return target, true
}

// gitTarget is the directory a git command with args runs in from dir,
// its subcommand, whether the directory depended on dir, and whether it
// changes the checkout.
func gitTarget(args []string, dir, home string) (string, string, bool, bool) {
	workDir := dir
	usedDir := true
	workUsedDir := true
	for len(args) > 0 && strings.HasPrefix(args[0], "-") {
		opt, value, hasValue := strings.Cut(args[0], "=")
		switch opt {
		case "-C":
			if !hasValue {
				if len(args) < 2 {
					return "", "", false, false
				}
				value, args = args[1], args[1:]
			}
			if filepath.IsAbs(value) {
				usedDir = false
				workUsedDir = false
			}
			dir = joinDir(dir, value)
			workDir = joinDir(workDir, value)
		case "--work-tree", "--git-dir":
			if !hasValue {
				if len(args) < 2 {
					return "", "", false, false
				}
				value, args = args[1], args[1:]
			}
			if filepath.IsAbs(value) {
				usedDir = false
			}
			dir = joinDir(dir, value)
		case "-c", "--namespace", "--config-env", "--exec-path", "--super-prefix":
			if !hasValue && opt != "--exec-path" {
				args = args[1:]
			}
		}
		args = args[1:]
	}
	if len(args) == 0 {
		return "", "", false, false
	}
	sub, subArgs := args[0], args[1:]
	if sub == "worktree" && len(subArgs) > 0 {
		switch subArgs[0] {
		case "add":
			if dst, dstAbs, ok := worktreeAddTarget(subArgs[1:], workDir, home); ok {
				return dst, sub, workUsedDir && !dstAbs, true
			}
			return dir, sub, usedDir, true
		case "remove":
			if dst, dstAbs, ok := worktreeRemoveTarget(subArgs[1:], workDir, home); ok {
				return dst, sub, workUsedDir && !dstAbs, true
			}
			return dir, sub, usedDir, true
		}
	}
	if !gitChanges(sub, subArgs) {
		return "", "", false, false
	}
	return dir, sub, usedDir, true
}

// worktreeAddTarget returns the resolved destination path of a safe
// `git worktree add` (no -f, --force, or -B, and no unresolvable path),
// whether that destination was independent of dir, and true; or
// ("", false, false) when the command must still be charged to the
// repo's working directory.
func worktreeAddTarget(args []string, dir, home string) (string, bool, bool) {
	var dst string
	endOpts := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if !endOpts && arg == "--" {
			endOpts = true
			continue
		}
		if !endOpts && strings.HasPrefix(arg, "--") {
			opt, _, hasEq := strings.Cut(arg, "=")
			switch opt {
			case "--force":
				return "", false, false
			case "--reason":
				if !hasEq {
					i++
					if i >= len(args) {
						return "", false, false
					}
				}
			case "--detach", "--no-detach", "--checkout", "--no-checkout",
				"--lock", "--no-lock", "--orphan", "--no-orphan",
				"--quiet", "--no-quiet", "--track", "--no-track",
				"--guess-remote", "--no-guess-remote",
				"--relative-paths", "--no-relative-paths", "--no-force":
			default:
				return "", false, false
			}
			continue
		}
		if !endOpts && strings.HasPrefix(arg, "-") && len(arg) > 1 {
			if !parseWorktreeShortOpts(arg[1:], &i, len(args)) {
				return "", false, false
			}
			continue
		}
		if dst == "" {
			dst = arg
		}
	}
	if dst == "" {
		return "", false, false
	}
	dst, ok := expandHome(dst, home)
	if !ok {
		return "", false, false
	}
	return joinDir(dir, dst), filepath.IsAbs(dst), true
}

func parseWorktreeShortOpts(flags string, i *int, n int) bool {
	for j, r := range flags {
		switch r {
		case 'f', 'B':
			return false
		case 'b':
			if j == len(flags)-1 {
				*i++
				return *i < n
			}
			return true
		case 'd', 'q':
		default:
			return false
		}
	}
	return true
}

// worktreeRemoveTarget returns the resolved target path of a
// `git worktree remove` (standard flags -f/--force/--no-force/-- and a
// single resolvable path), whether that target was independent of dir,
// and true; or ("", false, false) when the command must still be
// charged to the repo's working directory. Unlike worktree add -f/-B,
// -f/--force here only forces removal of the target worktree and cannot
// mutate the main checkout's working tree, index, or HEAD; targets
// resolving inside a guarded checkout still require that checkout's
// lease.
func worktreeRemoveTarget(args []string, dir, home string) (string, bool, bool) {
	var dst string
	endOpts := false
	for _, arg := range args {
		if !endOpts && arg == "--" {
			endOpts = true
			continue
		}
		if !endOpts && strings.HasPrefix(arg, "--") {
			switch arg {
			case "--force", "--no-force":
			default:
				return "", false, false
			}
			continue
		}
		if !endOpts && strings.HasPrefix(arg, "-") && len(arg) > 1 {
			for _, r := range arg[1:] {
				if r != 'f' {
					return "", false, false
				}
			}
			continue
		}
		if dst != "" {
			return "", false, false
		}
		dst = arg
	}
	if dst == "" {
		return "", false, false
	}
	dst, ok := expandHome(dst, home)
	if !ok {
		return "", false, false
	}
	return joinDir(dir, dst), filepath.IsAbs(dst), true
}

// gitChanges reports whether git sub with args changes the checkout.
func gitChanges(sub string, args []string) bool {
	if !gitChanging[sub] {
		return false
	}
	switch sub {
	case "stash":
		return len(args) == 0 || (args[0] != "list" && args[0] != "show")
	case "worktree":
		return len(args) == 0 || (args[0] != "list" && args[0] != "prune")
	case "tag":
		return len(args) > 0 && args[0] != "-l" && args[0] != "--list"
	case "branch":
		return slices.ContainsFunc(args, branchChanges)
	}
	return true
}

// branchChanges reports whether a git branch argument deletes, moves,
// copies or force-sets a branch.
func branchChanges(arg string) bool {
	switch arg {
	case "--delete", "--move", "--copy", "--force":
		return true
	}
	if strings.HasPrefix(arg, "--") || !strings.HasPrefix(arg, "-") {
		return false
	}
	return strings.ContainsAny(arg[1:], "dDmMcCf")
}

func joinDir(dir, target string) string {
	if filepath.IsAbs(target) {
		return filepath.Clean(target)
	}
	return filepath.Join(dir, target)
}

type cmdSep uint8

const (
	sepNone  cmdSep = iota // end of script
	sepAnd                 // &&
	sepPipe                // | or |&
	sepOther               // ;, ||, &, (, ), `, newline
)

type splitCmd struct {
	words []string
	sep   cmdSep
}

type heredoc struct {
	delim     string
	stripTabs bool
}

// splitCommands splits script into simple commands of words and their
// following separators. Quotes group words; ; & | && || ( ) ` and
// newlines end a command, so the commands inside $(...), (...) and
// backticks are read too. Heredoc bodies (<<WORD, <<'WORD', <<-WORD)
// are skipped as data. A # starting a word comments out the rest of the
// line.
func splitCommands(script string) []splitCmd {
	sp := splitter{rs: []rune(script)}
	for sp.i = 0; sp.i < len(sp.rs); sp.i++ {
		sp.step()
	}
	sp.endCmd(sepNone)
	return sp.cmds
}

// splitter is splitCommands' state: the script, the position, and the
// commands, words, word, and pending heredocs read so far.
type splitter struct {
	rs       []rune
	i        int
	cmds     []splitCmd
	words    []string
	word     strings.Builder
	inWord   bool
	heredocs []heredoc
}

// step reads the rune at i, and for a quote, escape, heredoc or comment
// the runes it covers, leaving i on the last one read.
func (sp *splitter) step() {
	switch r := sp.rs[sp.i]; {
	case r == '\'':
		sp.quoted('\'', "")
	case r == '"':
		sp.quoted('"', "\"\\$`")
	case r == '\\':
		if sp.i+1 < len(sp.rs) {
			sp.i++
			if sp.rs[sp.i] != '\n' {
				sp.add(sp.rs[sp.i])
			}
		}
	case r == '#' && !sp.inWord:
		for sp.i < len(sp.rs) && sp.rs[sp.i] != '\n' {
			sp.i++
		}
		sp.endCmd(sepOther)
		if sp.i < len(sp.rs) && sp.rs[sp.i] == '\n' {
			sp.skipHeredocs()
		}
	case r == '<' && sp.i+1 < len(sp.rs) && sp.rs[sp.i+1] == '<':
		sp.endWord()
		if sp.i+2 < len(sp.rs) && sp.rs[sp.i+2] == '<' {
			// Here-string <<<: not a heredoc.
			sp.i += 2
		} else {
			sp.readHeredoc()
		}
	case (r == '>' || r == '<') && sp.i+1 < len(sp.rs) && sp.rs[sp.i+1] == '&':
		sp.add(r)
		sp.i++
		sp.add('&')
	case r == '&':
		switch {
		case sp.i+1 < len(sp.rs) && sp.rs[sp.i+1] == '>':
			sp.add('&')
			sp.i++
			sp.add('>')
		case sp.i+1 < len(sp.rs) && sp.rs[sp.i+1] == '&':
			sp.i++
			sp.endCmd(sepAnd)
		default:
			sp.endCmd(sepOther)
		}
	case r == '|':
		switch {
		case sp.i+1 < len(sp.rs) && sp.rs[sp.i+1] == '|':
			sp.i++
			sp.endCmd(sepOther)
		case sp.i+1 < len(sp.rs) && sp.rs[sp.i+1] == '&':
			sp.i++
			sp.endCmd(sepPipe)
		default:
			sp.endCmd(sepPipe)
		}
	case r == '\n':
		sp.endCmd(sepOther)
		sp.skipHeredocs()
	case strings.ContainsRune(";()`", r):
		sp.endCmd(sepOther)
	case r == ' ' || r == '\t' || r == '\r':
		sp.endWord()
	default:
		sp.add(r)
	}
}

func (sp *splitter) readHeredoc() {
	sp.i += 2 // past "<<"
	stripTabs := false
	if sp.i < len(sp.rs) && sp.rs[sp.i] == '-' {
		stripTabs = true
		sp.i++
	}
	for sp.i < len(sp.rs) && (sp.rs[sp.i] == ' ' || sp.rs[sp.i] == '\t') {
		sp.i++
	}
	var delim strings.Builder
	for sp.i < len(sp.rs) {
		r := sp.rs[sp.i]
		if r == '\'' {
			for sp.i++; sp.i < len(sp.rs) && sp.rs[sp.i] != '\''; sp.i++ {
				delim.WriteRune(sp.rs[sp.i])
			}
			if sp.i < len(sp.rs) {
				sp.i++
			}
			continue
		}
		if r == '"' {
			for sp.i++; sp.i < len(sp.rs) && sp.rs[sp.i] != '"'; sp.i++ {
				if sp.rs[sp.i] == '\\' && sp.i+1 < len(sp.rs) && strings.ContainsRune("\"\\$`", sp.rs[sp.i+1]) {
					sp.i++
				}
				delim.WriteRune(sp.rs[sp.i])
			}
			if sp.i < len(sp.rs) {
				sp.i++
			}
			continue
		}
		if r == '\\' && sp.i+1 < len(sp.rs) {
			sp.i++
			delim.WriteRune(sp.rs[sp.i])
			sp.i++
			continue
		}
		if strings.ContainsRune(" \t\r\n;&|()<>`", r) {
			break
		}
		delim.WriteRune(r)
		sp.i++
	}
	sp.i--
	if d := delim.String(); d != "" {
		sp.heredocs = append(sp.heredocs, heredoc{delim: d, stripTabs: stripTabs})
	}
}

func (sp *splitter) skipHeredocs() {
	for len(sp.heredocs) > 0 && sp.i < len(sp.rs) {
		hd := sp.heredocs[0]
		sp.heredocs = sp.heredocs[1:]
		for sp.i < len(sp.rs) {
			start := sp.i + 1
			if start >= len(sp.rs) {
				sp.i = len(sp.rs)
				break
			}
			end := start
			for end < len(sp.rs) && sp.rs[end] != '\n' {
				end++
			}
			line := strings.TrimSuffix(string(sp.rs[start:end]), "\r")
			if hd.stripTabs {
				line = strings.TrimLeft(line, "\t")
			}
			sp.i = end
			if line == hd.delim {
				break
			}
		}
	}
}

// quoted reads up to the closing quote; a backslash escapes the runes
// in escapes.
func (sp *splitter) quoted(quote rune, escapes string) {
	sp.inWord = true
	for sp.i++; sp.i < len(sp.rs) && sp.rs[sp.i] != quote; sp.i++ {
		if sp.rs[sp.i] == '\\' && sp.i+1 < len(sp.rs) && strings.ContainsRune(escapes, sp.rs[sp.i+1]) {
			sp.i++
		}
		sp.word.WriteRune(sp.rs[sp.i])
	}
}

func (sp *splitter) add(r rune) {
	sp.inWord = true
	sp.word.WriteRune(r)
}

func (sp *splitter) endWord() {
	if sp.inWord {
		sp.words = append(sp.words, sp.word.String())
		sp.word.Reset()
		sp.inWord = false
	}
}

func (sp *splitter) endCmd(sep cmdSep) {
	sp.endWord()
	if len(sp.words) > 0 || sep != sepNone {
		sp.cmds = append(sp.cmds, splitCmd{words: sp.words, sep: sep})
		sp.words = nil
	}
}
