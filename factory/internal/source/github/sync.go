package github

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/chorong-sh/chorong/factory/internal/source"
)

// Sync returns issues updated at or after since, oldest first.
// The zero time is a full sync: $since is omitted and every open and closed
// issue in the repository is returned.
// An incremental sync (non-zero since) also fetches currently-open issues
// without a since filter so mutations that do not advance updatedAt (such as
// addBlockedBy, removeBlockedBy, and native issue fields) are still refreshed.
func (s *Source) Sync(ctx context.Context, since time.Time) ([]source.Item, error) {
	if ctx == nil {
		return nil, errors.New("github sync: expected a context, found nil")
	}
	owner, name, err := splitRepo(s.cfg.Repo)
	if err != nil {
		return nil, err
	}
	updated, err := s.syncPages(ctx, func(after string) []string {
		return syncArgs(owner, name, after, since)
	})
	if err != nil {
		return nil, err
	}
	if since.IsZero() {
		return updated, nil
	}
	open, err := s.syncPages(ctx, func(after string) []string {
		return syncOpenArgs(owner, name, after)
	})
	if err != nil {
		return nil, err
	}
	return mergeSyncItems(updated, open), nil
}

func (s *Source) syncPages(ctx context.Context, argsFor func(after string) []string) ([]source.Item, error) {
	items := []source.Item{}
	seen := map[string]struct{}{}
	after := ""
	for {
		raw, err := s.run(ctx, argsFor(after)...)
		if err != nil {
			return nil, fmt.Errorf("github sync: %w", err)
		}
		page, err := decodeIssues(raw)
		if err != nil {
			return nil, fmt.Errorf("github sync: %w", err)
		}
		if err := pageProgress(page); err != nil {
			return nil, err
		}
		mapped, err := mapNodes(&s.cfg, page.nodes)
		if err != nil {
			return nil, fmt.Errorf("github sync: %w", err)
		}
		items = append(items, mapped...)
		if page.next == "" {
			return items, nil
		}
		if _, ok := seen[page.next]; ok {
			return nil, fmt.Errorf("github sync: expected a new cursor, found %q again", page.next)
		}
		seen[page.next] = struct{}{}
		after = page.next
	}
}

func mergeSyncItems(updated, open []source.Item) []source.Item {
	if len(open) == 0 {
		return updated
	}
	merged := make([]source.Item, 0, len(updated)+len(open))
	index := make(map[string]int, len(updated)+len(open))
	for _, it := range updated {
		if idx, ok := index[it.ID]; ok {
			merged[idx] = it
			continue
		}
		index[it.ID] = len(merged)
		merged = append(merged, it)
	}
	for _, it := range open {
		if idx, ok := index[it.ID]; ok {
			// open ran after updated, so prefer open unless updated has a strictly newer timestamp.
			if !it.Updated.Before(merged[idx].Updated) {
				merged[idx] = it
			}
			continue
		}
		index[it.ID] = len(merged)
		merged = append(merged, it)
	}
	slices.SortStableFunc(merged, func(a, b source.Item) int {
		if c := a.Updated.Compare(b.Updated); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
	return merged
}

func pageProgress(page issuePage) error {
	if page.next != "" && len(page.nodes) == 0 {
		return errors.New("github sync: expected issues on a page that has another page, found none")
	}
	return nil
}

// Get reads one issue by owner/repo#number.
// A missing issue returns source.ErrNotFound.
// An id outside this source's repository is an error.
func (s *Source) Get(ctx context.Context, id string) (source.Item, error) {
	if ctx == nil {
		return source.Item{}, errors.New("github get: expected a context, found nil")
	}
	item, _, _, err := s.fetchIssueDetail(ctx, id)
	return item, err
}

// GetContent reads one issue and returns its item metadata along with its raw body text.
func (s *Source) GetContent(ctx context.Context, id string) (source.Item, string, error) {
	if ctx == nil {
		return source.Item{}, "", errors.New("github get: expected a context, found nil")
	}
	item, _, body, err := s.fetchIssueDetail(ctx, id)
	return item, body, err
}

// fetchIssue reads one issue and its GraphQL node id.
// The node id is the value Link and Unlink send as issueId or blockingIssueId.
func (s *Source) fetchIssue(ctx context.Context, id string) (source.Item, string, error) {
	item, nodeID, _, err := s.fetchIssueDetail(ctx, id)
	return item, nodeID, err
}

func (s *Source) fetchIssueDetail(ctx context.Context, id string) (source.Item, string, string, error) {
	owner, name, number, err := s.issueNumber(id)
	if err != nil {
		return source.Item{}, "", "", err
	}
	raw, err := s.run(ctx, getArgs(owner, name, number)...)
	if err != nil {
		return source.Item{}, "", "", fmt.Errorf("github get %s: %w", id, err)
	}
	node, err := decodeGetIssue(raw)
	if err != nil {
		return source.Item{}, "", "", fmt.Errorf("github get %s: %w", id, err)
	}
	item, body, err := mapNodeWithBody(&s.cfg, node)
	if err != nil {
		return source.Item{}, "", "", fmt.Errorf("github get %s: %w", id, err)
	}
	nodeID, err := issueNodeID(node)
	if err != nil {
		return source.Item{}, "", "", fmt.Errorf("github get %s: %w", id, err)
	}
	return item, nodeID, body, nil
}

func (s *Source) issueNumber(id string) (owner, name string, number int, err error) {
	owner, name, number, err = s.issueRef(id)
	if err != nil {
		if !validRepo(s.cfg.Repo) {
			return "", "", 0, err
		}
		return "", "", 0, fmt.Errorf("github get: %w", err)
	}
	return owner, name, number, nil
}

// issueRef parses id as an issue in this source's repository.
// The error is not prefixed with "github get", so writers can wrap it.
func (s *Source) issueRef(id string) (owner, name string, number int, err error) {
	owner, name, err = splitRepo(s.cfg.Repo)
	if err != nil {
		return "", "", 0, err
	}
	var repo string
	repo, number, err = source.ParseGitHubID(id)
	if err != nil {
		return "", "", 0, err //nolint:wrapcheck // internal factory error already carries context
	}
	if repo != s.cfg.Repo {
		return "", "", 0, fmt.Errorf("expected an issue in %s, found %q", s.cfg.Repo, id)
	}
	return owner, name, number, nil
}

func splitRepo(repo string) (owner, name string, err error) {
	if !validRepo(repo) {
		return "", "", fmt.Errorf("github: expected repo owner/name, found %q", repo)
	}
	owner, name, _ = strings.Cut(repo, "/")
	return owner, name, nil
}

// syncArgs builds `gh api graphql` arguments for one issues page.
// A zero since omits $since, so a full sync does not filter by date.
// A non-zero since is sent as UTC RFC3339, GitHub's DateTime shape.
func syncArgs(owner, name, after string, since time.Time) []string {
	args := []string{
		"api", "graphql",
		"-f", "query=" + syncQuery,
		"-f", "owner=" + owner,
		"-f", "name=" + name,
	}
	if after != "" {
		args = append(args, "-f", "after="+after)
	}
	if !since.IsZero() {
		args = append(args, "-f", "since="+since.UTC().Format(time.RFC3339))
	}
	return args
}

// syncOpenArgs builds `gh api graphql` arguments for one page of open issues.
func syncOpenArgs(owner, name, after string) []string {
	args := []string{
		"api", "graphql",
		"-f", "query=" + syncOpenQuery,
		"-f", "owner=" + owner,
		"-f", "name=" + name,
	}
	if after != "" {
		args = append(args, "-f", "after="+after)
	}
	return args
}

// getArgs builds `gh api graphql` arguments for repository.issue.
// number is a typed field because the variable is Int!.
func getArgs(owner, name string, number int) []string {
	return []string{
		"api", "graphql",
		"-f", "query=" + getQuery,
		"-f", "owner=" + owner,
		"-f", "name=" + name,
		"-F", "number=" + strconv.Itoa(number),
	}
}
