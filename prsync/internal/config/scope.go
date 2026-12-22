package config

import (
	"fmt"
	"path"
	"slices"
	"strings"
	"unicode"
)

// LocalMachine names the local herdr server in tab_machine.
const LocalMachine = "local"

// JobTeamCover is the skip_jobs name of the team-cover suggestions.
const JobTeamCover = "team-cover"

// Jobs are the machine-wide steps skip_jobs may name. They are not tied
// to one PR's tab, so a second watcher would run them again.
var Jobs = []string{JobTeamCover}

// IncludeUntabbed reports whether a PR with no tab on any machine belongs
// to this run. untabbed wins; otherwise only the local run (or an
// unscoped run) includes them.
func (c Config) IncludeUntabbed() bool {
	switch c.Untabbed {
	case "include":
		return true
	case "exclude":
		return false
	}
	return c.TabMachine == "" || c.TabMachine == LocalMachine
}

// GateMachine is the other machine whose checkout the gate checks: the
// run's tab_machine when it is not local. Empty means the local gate.
func (c Config) GateMachine() string {
	if c.TabMachine == LocalMachine {
		return ""
	}
	return c.TabMachine
}

// Skips reports whether skip_jobs names job.
func (c Config) Skips(job string) bool {
	return slices.Contains(c.SkipJobs, job)
}

func validateScope(c Config) error {
	if c.TabMachine != "" && c.TabMachine != LocalMachine && !slices.Contains(c.Machines, c.TabMachine) {
		want := LocalMachine
		if len(c.Machines) > 0 {
			want += " or one of machines (" + strings.Join(c.Machines, ", ") + ")"
		}
		return &KeyError{Key: "tab_machine", Reason: fmt.Sprintf("unknown machine %q; want %s", c.TabMachine, want)}
	}
	for m := range c.MachineCheckouts {
		if !slices.Contains(c.Machines, m) {
			return &KeyError{Key: "machine_checkouts", Reason: fmt.Sprintf("unknown machine %q; list it in machines", m)}
		}
	}
	for m := range c.MachineRepoCheckouts {
		if !slices.Contains(c.Machines, m) {
			return &KeyError{Key: "machine_checkouts", Reason: fmt.Sprintf("unknown machine %q; list it in machines", m)}
		}
	}
	switch c.Untabbed {
	case "", "include", "exclude":
	default:
		return &KeyError{Key: "untabbed", Reason: fmt.Sprintf("invalid value %q; want include or exclude", c.Untabbed)}
	}
	for _, job := range c.SkipJobs {
		if !slices.Contains(Jobs, job) {
			return &KeyError{Key: "skip_jobs", Reason: fmt.Sprintf("unknown job %q; want one of %s", job, strings.Join(Jobs, ", "))}
		}
	}
	if err := validateJobs(c); err != nil {
		return err
	}
	return validateOpenTabs(c)
}

// ParseJobs splits a comma- or space-separated skip_jobs list, dropping
// duplicates. Names are checked by Validate.
func ParseJobs(val string) []string {
	fields := strings.FieldsFunc(val, func(r rune) bool { return r == ',' || unicode.IsSpace(r) })
	var out []string
	for _, job := range fields {
		if !slices.Contains(out, job) {
			out = append(out, job)
		}
	}
	return out
}

// HasMachineCheckout reports whether machine has a default or per-repo
// checkout configured in machine_checkouts (or open_tabs_cwd per-repo).
func (c Config) HasMachineCheckout(machine string) bool {
	if machine == "" {
		return false
	}
	return c.MachineCheckouts[machine] != "" || len(c.MachineRepoCheckouts[machine]) > 0 || len(c.OpenTabsRepoCwd[machine]) > 0
}

// RepoCheckout returns an explicit per-repository checkout path configured
// for (machine, repo). Empty machine means LocalMachine.
func (c Config) RepoCheckout(machine, repo string) (string, bool) {
	if repo == "" {
		return "", false
	}
	m := machineKey(machine)
	if m != LocalMachine {
		if dir := c.MachineRepoCheckouts[m][repo]; dir != "" {
			return dir, true
		}
	}
	if dir := c.OpenTabsRepoCwd[m][repo]; dir != "" {
		return dir, true
	}
	return "", false
}

// applyMachineCheckouts reads comma- or space-separated machine=path and
// machine:owner/repo=path entries. Each path is absolute, on that machine.
func applyMachineCheckouts(cfg *Config, val string) error {
	out := make(map[string]string)
	var byRepo map[string]map[string]string
	for _, entry := range strings.FieldsFunc(val, func(r rune) bool { return r == ',' || unicode.IsSpace(r) }) {
		lhs, dir, ok := strings.Cut(entry, "=")
		if !ok || lhs == "" || dir == "" {
			return &KeyError{Key: "machine_checkouts", Reason: fmt.Sprintf("invalid entry %q; want machine=/path/to/checkout or machine:owner/repo=/path/to/checkout", entry)}
		}
		machine, repo, hasRepo := strings.Cut(lhs, ":")
		switch {
		case machine == "":
			return &KeyError{Key: "machine_checkouts", Reason: fmt.Sprintf("invalid entry %q; missing machine name", entry)}
		case machine == LocalMachine:
			return &KeyError{Key: "machine_checkouts", Reason: `"local" uses the local checkout; list only other machines`}
		case hasRepo && !repoPattern.MatchString(repo):
			return &KeyError{Key: "machine_checkouts", Reason: fmt.Sprintf("invalid repo %q in %q; want owner/repo", repo, entry)}
		case !path.IsAbs(dir):
			return &KeyError{Key: "machine_checkouts", Reason: fmt.Sprintf("checkout %q for %s is not an absolute path", dir, lhs)}
		}
		cleanDir := path.Clean(dir)
		if hasRepo {
			if byRepo == nil {
				byRepo = make(map[string]map[string]string)
			}
			if byRepo[machine] == nil {
				byRepo[machine] = make(map[string]string)
			}
			byRepo[machine][repo] = cleanDir
		} else {
			out[machine] = cleanDir
		}
	}
	cfg.MachineCheckouts = out
	cfg.MachineRepoCheckouts = byRepo
	return nil
}

func applyScopeKey(cfg *Config, key, val string) {
	switch key {
	case "tab_machine":
		cfg.TabMachine = val
	case "untabbed":
		cfg.Untabbed = val
	case "skip_jobs":
		cfg.SkipJobs = ParseJobs(val)
	}
}
