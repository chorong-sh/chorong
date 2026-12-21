package github

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// DefaultBranchRulesCacheTTL is how long live branch required checks are cached.
const DefaultBranchRulesCacheTTL = 5 * time.Minute

type branchRuleCacheEntry struct {
	checks    []string
	fetchedAt time.Time
}

type branchRuleDiskEntry struct {
	Owner     string    `json:"owner"`
	Repo      string    `json:"repo"`
	Branch    string    `json:"branch"`
	Checks    []string  `json:"checks"`
	FetchedAt time.Time `json:"fetchedAt"`
}

type branchRuleJSON struct {
	Type       string `json:"type"`
	Parameters *struct {
		RequiredStatusChecks []struct {
			Context string `json:"context"`
		} `json:"required_status_checks"` //nolint:tagliatelle // GitHub API uses snake_case
	} `json:"parameters"`
}

type branchProtectionChecksJSON struct {
	Contexts []string `json:"contexts"`
	Checks   []struct {
		Context string `json:"context"`
	} `json:"checks"`
}

// SetBranchRulesCacheDir enables on-disk caching of live branch required checks
// under dir. Passing an empty string disables disk caching.
func (c *Client) SetBranchRulesCacheDir(dir string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.branchRulesCacheDir = dir
}

// SetBranchRulesCacheTTL overrides the TTL of the branch required checks cache.
func (c *Client) SetBranchRulesCacheTTL(ttl time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.branchRulesTTL = ttl
}

// SetClock overrides the clock used for cache expiration (primarily for tests).
func (c *Client) SetClock(now func() time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = now
}

func (c *Client) currentTime() time.Time {
	c.mu.Lock()
	fn := c.now
	c.mu.Unlock()
	if fn != nil {
		return fn()
	}
	return time.Now()
}

func (c *Client) branchRuleTTL() time.Duration {
	c.mu.Lock()
	ttl := c.branchRulesTTL
	c.mu.Unlock()
	if ttl > 0 {
		return ttl
	}
	return DefaultBranchRulesCacheTTL
}

// BranchRequiredChecks returns the required status check contexts from the live
// branch rulesets and/or classic branch protection for owner/repo branch.
// Successful lookups are cached in memory and, when configured, on disk for the
// configured TTL (default 5 minutes). Errors are not cached.
func (c *Client) BranchRequiredChecks(owner, repo, branch string) ([]string, error) {
	if owner == "" || repo == "" || branch == "" {
		return nil, fmt.Errorf("branch required checks: owner, repo, and branch are required")
	}
	now := c.currentTime()
	ttl := c.branchRuleTTL()
	key := branchRuleCacheKey(owner, repo, branch)

	if checks, ok := c.getCachedBranchChecks(key, owner, repo, branch, now, ttl); ok {
		return checks, nil
	}

	checks, err := c.fetchBranchRequiredChecks(owner, repo, branch)
	if err != nil {
		return nil, err
	}
	c.putCachedBranchChecks(key, owner, repo, branch, checks, now)
	return slices.Clone(checks), nil
}

func branchRuleCacheKey(owner, repo, branch string) string {
	return strings.ToLower(owner+"/"+repo) + "\x00" + branch
}

func branchRuleDiskPath(dir, key string) string {
	sum := sha256.Sum256([]byte(key))
	return filepath.Join(dir, hex.EncodeToString(sum[:])+".json")
}

func (c *Client) getCachedBranchChecks(key, owner, repo, branch string, now time.Time, ttl time.Duration) ([]string, bool) {
	c.mu.Lock()
	entry, ok := c.branchRules[key]
	cacheDir := c.branchRulesCacheDir
	c.mu.Unlock()

	if ok && isFresh(now, entry.fetchedAt, ttl) {
		return slices.Clone(entry.checks), true
	}
	if cacheDir == "" {
		return nil, false
	}
	diskEntry, ok := readBranchRuleDiskCache(branchRuleDiskPath(cacheDir, key), owner, repo, branch, now, ttl)
	if !ok {
		return nil, false
	}
	c.mu.Lock()
	if c.branchRules == nil {
		c.branchRules = make(map[string]branchRuleCacheEntry)
	}
	c.branchRules[key] = branchRuleCacheEntry{
		checks:    slices.Clone(diskEntry.Checks),
		fetchedAt: diskEntry.FetchedAt,
	}
	c.mu.Unlock()
	return slices.Clone(diskEntry.Checks), true
}

func (c *Client) putCachedBranchChecks(key, owner, repo, branch string, checks []string, now time.Time) {
	c.mu.Lock()
	if c.branchRules == nil {
		c.branchRules = make(map[string]branchRuleCacheEntry)
	}
	c.branchRules[key] = branchRuleCacheEntry{
		checks:    slices.Clone(checks),
		fetchedAt: now,
	}
	cacheDir := c.branchRulesCacheDir
	c.mu.Unlock()

	if cacheDir == "" {
		return
	}
	entry := branchRuleDiskEntry{
		Owner:     owner,
		Repo:      repo,
		Branch:    branch,
		Checks:    slices.Clone(checks),
		FetchedAt: now.UTC(),
	}
	if err := writeBranchRuleDiskCache(branchRuleDiskPath(cacheDir, key), entry); err != nil {
		slog.Debug("failed to write branch rule cache", "owner", owner, "repo", repo, "branch", branch, "error", err)
	}
}

func isFresh(now, fetchedAt time.Time, ttl time.Duration) bool {
	if fetchedAt.IsZero() || ttl <= 0 {
		return false
	}
	age := now.Sub(fetchedAt)
	return age >= 0 && age < ttl
}

func readBranchRuleDiskCache(path, owner, repo, branch string, now time.Time, ttl time.Duration) (branchRuleDiskEntry, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return branchRuleDiskEntry{}, false
	}
	var entry branchRuleDiskEntry
	if err := json.Unmarshal(data, &entry); err != nil {
		_ = os.Remove(path)
		return branchRuleDiskEntry{}, false
	}
	if !strings.EqualFold(entry.Owner, owner) || !strings.EqualFold(entry.Repo, repo) || entry.Branch != branch {
		return branchRuleDiskEntry{}, false
	}
	if !isFresh(now, entry.FetchedAt, ttl) {
		_ = os.Remove(path)
		return branchRuleDiskEntry{}, false
	}
	return entry, true
}

func writeBranchRuleDiskCache(path string, entry branchRuleDiskEntry) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create branch rule cache dir: %w", err)
	}
	data, err := json.Marshal(entry)
	if err != nil {
		return fmt.Errorf("encode branch rule cache entry: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return fmt.Errorf("create temp branch rule cache file: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write branch rule cache file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close branch rule cache file: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("rename branch rule cache file: %w", err)
	}
	cleanup = false
	return nil
}

func (c *Client) fetchBranchRequiredChecks(owner, repo, branch string) ([]string, error) {
	escaped := url.PathEscape(branch)
	rulesetChecks, rulesetNotFound, rulesetErr := c.branchRulesetRequiredChecks(owner, repo, escaped)
	protChecks, protNotFound, protErr := c.branchProtectionRequiredChecks(owner, repo, escaped)

	rulesetOK := rulesetErr == nil
	protOK := protErr == nil

	switch {
	case rulesetOK && (protOK || protNotFound):
		return mergeUniqueStrings(rulesetChecks, protChecks), nil
	case rulesetOK && len(rulesetChecks) > 0:
		slog.Debug("classic branch protection unreadable; using live rulesets",
			"owner", owner, "repo", repo, "branch", branch, "error", protErr)
		return mergeUniqueStrings(rulesetChecks), nil
	case protOK && (len(protChecks) > 0 || rulesetNotFound):
		if rulesetErr != nil {
			slog.Debug("branch rulesets unreadable; using classic branch protection",
				"owner", owner, "repo", repo, "branch", branch, "error", rulesetErr)
		}
		return mergeUniqueStrings(protChecks), nil
	default:
		if rulesetErr != nil && protErr != nil {
			return nil, fmt.Errorf("read live branch rules for %s/%s (%s): %w", owner, repo, branch, errors.Join(rulesetErr, protErr))
		}
		if rulesetErr != nil {
			return nil, fmt.Errorf("read live branch rules for %s/%s (%s): %w", owner, repo, branch, rulesetErr)
		}
		return nil, fmt.Errorf("read live branch rules for %s/%s (%s): %w", owner, repo, branch, protErr)
	}
}

func (c *Client) branchRulesetRequiredChecks(owner, repo, escapedBranch string) ([]string, bool, error) {
	path := fmt.Sprintf("repos/%s/%s/rules/branches/%s?per_page=100", owner, repo, escapedBranch)
	out, err := c.runGHJSON("api", path)
	if err != nil {
		return nil, isHTTPNotFound(out, err), fmt.Errorf("get branch rulesets: %w", err)
	}
	var rules []branchRuleJSON
	if err := out.decode(&rules); err != nil {
		return nil, false, fmt.Errorf("parse branch rulesets: %w", err)
	}
	var checks []string
	for _, rule := range rules {
		if rule.Type != "required_status_checks" || rule.Parameters == nil {
			continue
		}
		for _, check := range rule.Parameters.RequiredStatusChecks {
			if name := strings.TrimSpace(check.Context); name != "" {
				checks = append(checks, name)
			}
		}
	}
	return mergeUniqueStrings(checks), false, nil
}

func (c *Client) branchProtectionRequiredChecks(owner, repo, escapedBranch string) ([]string, bool, error) {
	path := fmt.Sprintf("repos/%s/%s/branches/%s/protection/required_status_checks", owner, repo, escapedBranch)
	out, err := c.runGHJSON("api", path)
	if err != nil {
		return nil, isHTTPNotFound(out, err), fmt.Errorf("get branch protection required status checks: %w", err)
	}
	var resp branchProtectionChecksJSON
	if err := out.decode(&resp); err != nil {
		return nil, false, fmt.Errorf("parse branch protection required status checks: %w", err)
	}
	var checks []string
	for _, item := range resp.Checks {
		if name := strings.TrimSpace(item.Context); name != "" {
			checks = append(checks, name)
		}
	}
	for _, ctx := range resp.Contexts {
		if name := strings.TrimSpace(ctx); name != "" {
			checks = append(checks, name)
		}
	}
	return mergeUniqueStrings(checks), false, nil
}

func isHTTPNotFound(out ghJSONOutput, err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error() + "\n" + out.stderr + "\n" + out.stdout)
	return strings.Contains(msg, "http 404") ||
		strings.Contains(msg, "404 not found") ||
		strings.Contains(msg, `"status":"404"`) ||
		strings.Contains(msg, "branch not protected") ||
		strings.Contains(msg, "required status checks not enabled")
}

func mergeUniqueStrings(groups ...[]string) []string {
	seen := make(map[string]struct{})
	var out []string
	for _, group := range groups {
		for _, item := range group {
			if item == "" {
				continue
			}
			if _, ok := seen[item]; ok {
				continue
			}
			seen[item] = struct{}{}
			out = append(out, item)
		}
	}
	return out
}
