package gate

import (
	"errors"
	"fmt"
	"strings"

	"github.com/chorong-sh/chorong/factory/internal/config"
	"github.com/chorong-sh/chorong/factory/internal/gh"
	"github.com/chorong-sh/chorong/factory/internal/store"
)

// Flight is the in-flight count after a claim and its pull request count once.
type Flight struct {
	// InFlight is the non-excluded union of active claims and open pull
	// requests: (Claims - ExcludedClaims - len(ExcludedDoneClaims)) + (OpenPRs - Overlap).
	InFlight int
	// Claims is the number of active claims.
	Claims int
	// OpenPRs is the number of open pull requests.
	OpenPRs int
	// Overlap is how many open pull requests are the same work as a claim.
	Overlap int
	// ExcludedClaims is how many active claims were excluded from InFlight
	// by cap_excludes_claims_with_pr.
	ExcludedClaims int
	// ExcludedDoneClaims holds the IDs of active claims excluded from InFlight
	// by cap_excludes_done_claims (done in the local mirror with no open PR).
	ExcludedDoneClaims []string
}

type flightOptions struct {
	excludeWithPR bool
	excludeDone   bool
	itemDone      func(source, id string) bool
}

// countInFlight unions active claims with open pull requests.
// A claim matches a pull request by recorded URL, then recorded head branch,
// then the item id in the title or the head branch name.
//
// When opts.excludeWithPR is true, claims that match an open pull request or
// have a recorded pull request are excluded from InFlight and counted in
// ExcludedClaims. Because Overlap first deduplicates a claim+matching-PR pair
// to one unit of work, subtracting ExcludedClaims intentionally makes that pair
// count as 0 toward max_in_flight so handed-off work with an open PR does not
// consume the cap while claims without a PR and unmatched open PRs stay bounded.
//
// When opts.excludeDone is true, active claims whose local mirror item is done
// and that match no open pull request are excluded from InFlight and recorded
// in ExcludedDoneClaims. A done claim that still matches an open pull request
// is not excluded by opts.excludeDone. When both options are enabled, each
// claim is excluded at most once (with ExcludedDoneClaims taking precedence for
// done claims without an open PR that also carry a recorded merged/closed PR).
// pattern is called only when the title rule is needed.
func countInFlight(claims []store.Claim, prs []gh.PR, pattern func(string) (string, error), opts flightOptions) (Flight, error) {
	used := make([]bool, len(prs))
	overlap := 0
	excluded := 0
	var excludedDone []string
	for _, claim := range claims {
		idxs, err := matchClaim(claim, prs, pattern)
		if err != nil {
			return Flight{}, err
		}
		for _, idx := range idxs {
			if used[idx] {
				continue
			}
			used[idx] = true
			overlap++
		}
		if opts.excludeDone && len(idxs) == 0 {
			if opts.itemDone == nil {
				return Flight{}, errors.New("in flight: expected an item-done function, found nil")
			}
			if opts.itemDone(claim.Source, claim.ID) {
				excludedDone = append(excludedDone, claim.ID)
				continue
			}
		}
		if opts.excludeWithPR && (len(idxs) > 0 || len(claim.PRs) > 0) {
			excluded++
		}
	}
	return Flight{
		InFlight:           len(claims) + len(prs) - overlap - excluded - len(excludedDone),
		Claims:             len(claims),
		OpenPRs:            len(prs),
		Overlap:            overlap,
		ExcludedClaims:     excluded,
		ExcludedDoneClaims: excludedDone,
	}, nil
}

func matchClaim(claim store.Claim, prs []gh.PR, pattern func(string) (string, error)) ([]int, error) {
	if len(prs) == 0 {
		return nil, nil
	}
	pat := ""
	if needsTitlePattern(claim, prs) {
		if pattern == nil {
			return nil, errors.New("in flight: expected a pr_title_pattern function, found nil")
		}
		got, err := pattern(claim.Source)
		if err != nil {
			if !errors.Is(err, config.ErrSourceNotFound) {
				return nil, err
			}
			pat = fallbackPRTitlePattern(claim)
		} else {
			pat = got
		}
	}
	found, err := gh.Matches(prs, claim.ID, claim.PRs, pat)
	if err != nil {
		return nil, err //nolint:wrapcheck // internal factory error already carries context
	}
	return indexesOf(prs, found), nil
}

func fallbackPRTitlePattern(claim store.Claim) string {
	if strings.HasPrefix(claim.Source, "github:") || strings.Contains(claim.ID, "#") {
		return ""
	}
	return config.DefaultPRTitlePattern
}

func needsTitlePattern(claim store.Claim, prs []gh.PR) bool {
	if claim.ID == "" {
		return false
	}
	if len(ghMatch(prs, claim, "")) > 0 {
		return false
	}
	return true
}

func ghMatch(prs []gh.PR, claim store.Claim, pattern string) []gh.PR {
	found, err := gh.Matches(prs, "", claim.PRs, pattern)
	if err != nil || len(found) == 0 {
		return nil
	}
	return found
}

func indexesOf(all, found []gh.PR) []int {
	used := make([]bool, len(all))
	var out []int
	for _, pr := range found {
		for i := range all {
			if used[i] || !samePull(all[i], pr) {
				continue
			}
			used[i] = true
			out = append(out, i)
			break
		}
	}
	return out
}

func samePull(a, b gh.PR) bool {
	if a.Repo != "" && a.Number > 0 && a.Repo == b.Repo && a.Number == b.Number {
		return true
	}
	return a.URL != "" && a.URL == b.URL
}

func inFlightLine(f Flight, limit int) string {
	if f.InFlight < limit {
		return ""
	}
	parts := []string{
		fmt.Sprintf("claims %d", f.Claims),
		fmt.Sprintf("PRs %d", f.OpenPRs),
		fmt.Sprintf("overlap %d", f.Overlap),
	}
	if f.ExcludedClaims > 0 {
		parts = append(parts, fmt.Sprintf("excluded %d", f.ExcludedClaims))
	}
	if len(f.ExcludedDoneClaims) > 0 {
		parts = append(parts, fmt.Sprintf("excluded done %d", len(f.ExcludedDoneClaims)))
	}
	return fmt.Sprintf("in flight: %d (%s) of max %d", f.InFlight, strings.Join(parts, ", "), limit)
}
