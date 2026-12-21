package gate

import (
	"errors"
	"fmt"
	"reflect"
	"testing"

	"github.com/chorong-sh/chorong/factory/internal/config"
	"github.com/chorong-sh/chorong/factory/internal/gh"
	"github.com/chorong-sh/chorong/factory/internal/store"
)

func assertFlight(t *testing.T, got, want Flight) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("flight = %+v, want %+v", got, want)
	}
}

func TestCountInFlightDedupes(t *testing.T) {
	pattern := func(source string) (string, error) {
		if source != "jira:acme" {
			return "", errors.New("unexpected source " + source)
		}
		return `\[{id}\]`, nil
	}
	claims := []store.Claim{
		{
			Source: "jira:acme", ID: "PRJ-1",
			PRs: []store.ClaimPR{{
				Repo: "acme/widgets", Number: 1, URL: "https://github.com/acme/widgets/pull/1",
			}},
		},
		{
			Source: "jira:acme", ID: "PRJ-2",
			PRs: []store.ClaimPR{{
				Repo: "acme/widgets", Number: 20, URL: "https://github.com/acme/widgets/pull/20",
				Head: "feature/PRJ-2",
			}},
		},
		{Source: "jira:acme", ID: "PRJ-3"},
	}
	prs := []gh.PR{
		{Repo: "acme/widgets", Number: 1, URL: "https://github.com/acme/widgets/pull/1", Title: "unrelated", Head: "other"},
		{Repo: "acme/widgets", Number: 8, URL: "https://github.com/acme/widgets/pull/8", Title: "nope", Head: "feature/PRJ-2"},
		{Repo: "acme/widgets", Number: 3, URL: "https://github.com/acme/widgets/pull/3", Title: "fix [PRJ-3] yes", Head: "random"},
		{Repo: "acme/widgets", Number: 4, URL: "https://github.com/acme/widgets/pull/4", Title: "elsewhere", Head: "wip"},
		{Repo: "acme/widgets", Number: 5, URL: "https://github.com/acme/widgets/pull/5", Title: "also", Head: "wip-2"},
	}
	got, err := countInFlight(claims, prs, pattern, flightOptions{})
	if err != nil {
		t.Fatal(err)
	}
	want := Flight{InFlight: 5, Claims: 3, OpenPRs: 5, Overlap: 3}
	assertFlight(t, got, want)

	claims = append(claims, store.Claim{Source: "jira:acme", ID: "PRJ-4"})
	got, err = countInFlight(claims, prs, pattern, flightOptions{})
	if err != nil {
		t.Fatal(err)
	}
	want = Flight{InFlight: 6, Claims: 4, OpenPRs: 5, Overlap: 3}
	assertFlight(t, got, want)
}

func TestCountInFlightCustomTitlePattern(t *testing.T) {
	claims := []store.Claim{{Source: "jira:acme", ID: "PRJ-9"}}
	prs := []gh.PR{{
		Repo: "acme/widgets", Number: 9, URL: "https://github.com/acme/widgets/pull/9",
		Title: "ID:PRJ-9 now", Head: "other",
	}}
	bracket, err := countInFlight(claims, prs, func(string) (string, error) { return `\[{id}\]`, nil }, flightOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if bracket.Overlap != 0 || bracket.InFlight != 2 {
		t.Fatalf("default pattern = %+v", bracket)
	}
	custom, err := countInFlight(claims, prs, func(string) (string, error) { return `ID:{id}`, nil }, flightOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if custom.Overlap != 1 || custom.InFlight != 1 {
		t.Fatalf("custom pattern = %+v", custom)
	}
}

func TestCountInFlightHeadContainsID(t *testing.T) {
	claims := []store.Claim{{Source: "jira:acme", ID: "PRJ-7"}}
	prs := []gh.PR{{
		Repo: "acme/widgets", Number: 7, URL: "https://github.com/acme/widgets/pull/7",
		Title: "no key", Head: "feature/PRJ-7-fix",
	}}
	got, err := countInFlight(claims, prs, func(string) (string, error) { return `\[{id}\]`, nil }, flightOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got.Overlap != 1 || got.InFlight != 1 {
		t.Fatalf("count = %+v", got)
	}
}

func TestCountInFlightURLBeatsTitle(t *testing.T) {
	claims := []store.Claim{{
		Source: "jira:acme", ID: "PRJ-1",
		PRs: []store.ClaimPR{{
			Repo: "acme/widgets", Number: 1, URL: "https://github.com/acme/widgets/pull/1",
		}},
	}}
	prs := []gh.PR{
		{Repo: "acme/widgets", Number: 1, URL: "https://github.com/acme/widgets/pull/1", Title: "other", Head: "a"},
		{Repo: "acme/widgets", Number: 2, URL: "https://github.com/acme/widgets/pull/2", Title: "fix [PRJ-1] too", Head: "b"},
	}
	got, err := countInFlight(claims, prs, func(string) (string, error) { return `\[{id}\]`, nil }, flightOptions{})
	if err != nil {
		t.Fatal(err)
	}
	want := Flight{InFlight: 2, Claims: 1, OpenPRs: 2, Overlap: 1}
	assertFlight(t, got, want)
}

func TestCountInFlightGitHubEmptyPattern(t *testing.T) {
	cfg := &config.Config{
		Sources: []config.Source{{Kind: "github", Name: "widgets", PRTitlePattern: ""}},
	}
	unrelated := gh.PR{Repo: "acme/other", Number: 99, URL: "https://github.com/acme/other/pull/99", Title: "other", Head: "other"}

	t.Run("unrelated open PRs succeed", func(t *testing.T) {
		claims := []store.Claim{{Source: "github:widgets", ID: "acme/widgets#1"}}
		got, err := countInFlight(claims, []gh.PR{unrelated}, cfg.PRTitlePattern, flightOptions{})
		if err != nil {
			t.Fatalf("countInFlight() error = %v", err)
		}
		want := Flight{InFlight: 2, Claims: 1, OpenPRs: 1, Overlap: 0}
		assertFlight(t, got, want)
	})

	t.Run("dedupes via ClosingIssues and head substring", func(t *testing.T) {
		claims := []store.Claim{
			{Source: "github:widgets", ID: "acme/widgets#1"},
			{Source: "github:widgets", ID: "acme/widgets#2"},
		}
		prs := []gh.PR{
			{Repo: "acme/widgets", Number: 10, URL: "https://github.com/acme/widgets/pull/10", Title: "fix", Head: "topic-a", ClosingIssues: []string{"acme/widgets#1"}},
			{Repo: "acme/widgets", Number: 11, URL: "https://github.com/acme/widgets/pull/11", Title: "fix", Head: "wip/acme/widgets#2"},
			unrelated,
		}
		got, err := countInFlight(claims, prs, cfg.PRTitlePattern, flightOptions{})
		if err != nil {
			t.Fatalf("countInFlight() error = %v", err)
		}
		want := Flight{InFlight: 3, Claims: 2, OpenPRs: 3, Overlap: 2}
		assertFlight(t, got, want)
	})

	t.Run("explicit pr_title_pattern matches title", func(t *testing.T) {
		explicitCfg := &config.Config{
			Sources: []config.Source{{Kind: "github", Name: "widgets", PRTitlePattern: `\[{id}\]`}},
		}
		claims := []store.Claim{{Source: "github:widgets", ID: "acme/widgets#3"}}
		prs := []gh.PR{
			{Repo: "acme/widgets", Number: 12, URL: "https://github.com/acme/widgets/pull/12", Title: "fix [acme/widgets#3]", Head: "topic-b"},
		}
		got, err := countInFlight(claims, prs, explicitCfg.PRTitlePattern, flightOptions{})
		if err != nil {
			t.Fatalf("countInFlight() error = %v", err)
		}
		want := Flight{InFlight: 1, Claims: 1, OpenPRs: 1, Overlap: 1}
		assertFlight(t, got, want)
	})
}

func TestCountInFlightUnconfiguredSources(t *testing.T) {
	cfg := &config.Config{
		Sources: []config.Source{{Kind: "github", Name: "agentic-factory", PRTitlePattern: ""}},
	}
	claims := []store.Claim{
		{Source: "github:shared-githooks", ID: "jaeyeom/shared-githooks#9"},
		{Source: "jira:other", ID: "OTH-7"},
		{Source: "jira:missing-unopened", ID: "OTH-8"},
	}
	prs := []gh.PR{
		{Repo: "jaeyeom/shared-githooks", Number: 1, URL: "https://github.com/jaeyeom/shared-githooks/pull/1", Title: "hook fix", Head: "fix", ClosingIssues: []string{"jaeyeom/shared-githooks#9"}},
		{Repo: "jaeyeom/other", Number: 2, URL: "https://github.com/jaeyeom/other/pull/2", Title: "ship [OTH-7]", Head: "oth-7"},
		{Repo: "jaeyeom/agentic-factory", Number: 3, URL: "https://github.com/jaeyeom/agentic-factory/pull/3", Title: "unrelated", Head: "main"},
	}
	got, err := countInFlight(claims, prs, cfg.PRTitlePattern, flightOptions{})
	if err != nil {
		t.Fatalf("countInFlight() error = %v", err)
	}
	want := Flight{InFlight: 4, Claims: 3, OpenPRs: 3, Overlap: 2}
	assertFlight(t, got, want)

	// Non-not-found errors from pattern still fail.
	_, err = countInFlight(claims[:1], prs, func(s string) (string, error) {
		return "", fmt.Errorf("source %s: boom", s)
	}, flightOptions{})
	if err == nil {
		t.Fatal("countInFlight() error = nil, want error for non-ErrSourceNotFound")
	}
}

func TestCountInFlightExcludesClaimsWithPR(t *testing.T) {
	pattern := func(string) (string, error) { return `\[{id}\]`, nil }
	claims := []store.Claim{
		{
			Source: "jira:acme", ID: "PRJ-1", State: store.HandedOff,
			PRs: []store.ClaimPR{{
				Repo: "acme/widgets", Number: 1, URL: "https://github.com/acme/widgets/pull/1",
			}},
		},
		{Source: "jira:acme", ID: "PRJ-2", State: store.Started}, // matched by title below
		{
			Source: "jira:acme", ID: "PRJ-3", State: store.HandedOff,
			PRs: []store.ClaimPR{{
				Repo: "acme/widgets", Number: 30, URL: "https://github.com/acme/widgets/pull/30",
			}}, // recorded PR not in open list
		},
		{Source: "jira:acme", ID: "PRJ-4", State: store.Started}, // no PR
	}
	prs := []gh.PR{
		{Repo: "acme/widgets", Number: 1, URL: "https://github.com/acme/widgets/pull/1", Title: "one", Head: "p1"},
		{Repo: "acme/widgets", Number: 2, URL: "https://github.com/acme/widgets/pull/2", Title: "fix [PRJ-2]", Head: "p2"},
		{Repo: "acme/widgets", Number: 9, URL: "https://github.com/acme/widgets/pull/9", Title: "unmatched", Head: "other"},
	}

	gotDefault, err := countInFlight(claims, prs, pattern, flightOptions{})
	if err != nil {
		t.Fatal(err)
	}
	wantDefault := Flight{InFlight: 5, Claims: 4, OpenPRs: 3, Overlap: 2, ExcludedClaims: 0}
	assertFlight(t, gotDefault, wantDefault)

	gotExcluded, err := countInFlight(claims, prs, pattern, flightOptions{excludeWithPR: true})
	if err != nil {
		t.Fatal(err)
	}
	// Intended behavior: a claim+matching-PR pair is deduplicated to 1 work item
	// via Overlap and then excluded from InFlight (0 toward max_in_flight), so
	// PRJ-1, PRJ-2, and PRJ-3 are excluded (3 claims) and only PRJ-4 + unmatched
	// PR #9 remain in flight (2).
	wantExcluded := Flight{InFlight: 2, Claims: 4, OpenPRs: 3, Overlap: 2, ExcludedClaims: 3}
	assertFlight(t, gotExcluded, wantExcluded)

	// Single claim + matching open PR pair counts as 0 under cap_excludes_claims_with_pr
	// so handed-off work with an open PR does not consume max_in_flight.
	pair, err := countInFlight(claims[:1], prs[:1], pattern, flightOptions{excludeWithPR: true})
	if err != nil {
		t.Fatal(err)
	}
	assertFlight(t, pair, Flight{InFlight: 0, Claims: 1, OpenPRs: 1, Overlap: 1, ExcludedClaims: 1})
}

func TestCountInFlightExcludesDoneClaims(t *testing.T) {
	pattern := func(string) (string, error) { return `\[{id}\]`, nil }
	doneSet := map[string]bool{
		"jira:acme/PRJ-1": true, // done, no open PR -> excluded
		"jira:acme/PRJ-2": true, // done, matches open PR -> still counted
		"jira:acme/PRJ-3": true, // done, recorded merged PR not in open PRs -> excluded
	}
	itemDone := func(src, id string) bool { return doneSet[src+"/"+id] }

	claims := []store.Claim{
		{Source: "jira:acme", ID: "PRJ-1", State: store.Started},
		{Source: "jira:acme", ID: "PRJ-2", State: store.HandedOff},
		{
			Source: "jira:acme", ID: "PRJ-3", State: store.HandedOff,
			PRs: []store.ClaimPR{{
				Repo: "acme/widgets", Number: 30, URL: "https://github.com/acme/widgets/pull/30",
			}},
		},
		{Source: "jira:acme", ID: "PRJ-4", State: store.Started}, // not done, no PR -> counted
		{Source: "jira:acme", ID: "PRJ-5", State: store.Started}, // not done, open PR -> counted
	}
	prs := []gh.PR{
		{Repo: "acme/widgets", Number: 2, URL: "https://github.com/acme/widgets/pull/2", Title: "fix [PRJ-2]", Head: "p2"},
		{Repo: "acme/widgets", Number: 5, URL: "https://github.com/acme/widgets/pull/5", Title: "fix [PRJ-5]", Head: "p5"},
		{Repo: "acme/widgets", Number: 9, URL: "https://github.com/acme/widgets/pull/9", Title: "unmatched", Head: "other"},
	}

	t.Run("option off keeps today's count", func(t *testing.T) {
		got, err := countInFlight(claims, prs, pattern, flightOptions{itemDone: itemDone})
		if err != nil {
			t.Fatal(err)
		}
		assertFlight(t, got, Flight{InFlight: 6, Claims: 5, OpenPRs: 3, Overlap: 2})
	})

	t.Run("option on excludes done claims without open PR and keeps done claims with open PR", func(t *testing.T) {
		got, err := countInFlight(claims, prs, pattern, flightOptions{excludeDone: true, itemDone: itemDone})
		if err != nil {
			t.Fatal(err)
		}
		// Excluded done: PRJ-1 and PRJ-3 (2).
		// Counted: PRJ-2 (done + open PR #2), PRJ-4 (not done), PRJ-5 (not done + open PR #5), PR #9 (unmatched) = 4.
		assertFlight(t, got, Flight{
			InFlight:           4,
			Claims:             5,
			OpenPRs:            3,
			Overlap:            2,
			ExcludedDoneClaims: []string{"PRJ-1", "PRJ-3"},
		})
	})

	t.Run("done claim matching open PR by recorded URL or head branch stays counted", func(t *testing.T) {
		doneByURLAndHead := []store.Claim{
			{
				Source: "jira:acme", ID: "PRJ-10", State: store.HandedOff,
				PRs: []store.ClaimPR{{Repo: "acme/widgets", Number: 10, URL: "https://github.com/acme/widgets/pull/10"}},
			},
			{
				Source: "jira:acme", ID: "PRJ-11", State: store.HandedOff,
				PRs: []store.ClaimPR{{Repo: "acme/widgets", Number: 99, URL: "https://github.com/acme/widgets/pull/99", Head: "feat/prj-11"}},
			},
		}
		openPRs := []gh.PR{
			{Repo: "acme/widgets", Number: 10, URL: "https://github.com/acme/widgets/pull/10", Title: "no id", Head: "a"},
			{Repo: "acme/widgets", Number: 11, URL: "https://github.com/acme/widgets/pull/11", Title: "no id", Head: "feat/prj-11"},
		}
		got, err := countInFlight(doneByURLAndHead, openPRs, pattern, flightOptions{
			excludeDone: true,
			itemDone:    func(string, string) bool { return true },
		})
		if err != nil {
			t.Fatal(err)
		}
		assertFlight(t, got, Flight{InFlight: 2, Claims: 2, OpenPRs: 2, Overlap: 2})
	})

	t.Run("both options enabled do not double subtract a done claim with a recorded merged PR", func(t *testing.T) {
		got, err := countInFlight(claims, prs, pattern, flightOptions{
			excludeWithPR: true,
			excludeDone:   true,
			itemDone:      itemDone,
		})
		if err != nil {
			t.Fatal(err)
		}
		// PRJ-1 and PRJ-3 -> ExcludedDoneClaims (2); PRJ-3 is NOT also counted in ExcludedClaims.
		// PRJ-2 and PRJ-5 -> ExcludedClaims (2) because they match open PRs.
		// PRJ-4 + unmatched PR #9 remain in flight (2).
		assertFlight(t, got, Flight{
			InFlight:           2,
			Claims:             5,
			OpenPRs:            3,
			Overlap:            2,
			ExcludedClaims:     2,
			ExcludedDoneClaims: []string{"PRJ-1", "PRJ-3"},
		})
	})

	t.Run("nil itemDone with excludeDone returns error", func(t *testing.T) {
		_, err := countInFlight(claims[:1], nil, pattern, flightOptions{excludeDone: true})
		if err == nil {
			t.Fatal("countInFlight() error = nil, want error for nil itemDone")
		}
	})
}

func TestInFlightLine(t *testing.T) {
	tests := []struct {
		name  string
		f     Flight
		limit int
		want  string
	}{
		{
			name:  "below limit",
			f:     Flight{InFlight: 2, Claims: 2},
			limit: 3,
			want:  "",
		},
		{
			name:  "plain",
			f:     Flight{InFlight: 3, Claims: 2, OpenPRs: 2, Overlap: 1},
			limit: 3,
			want:  "in flight: 3 (claims 2, PRs 2, overlap 1) of max 3",
		},
		{
			name:  "excluded PR claims",
			f:     Flight{InFlight: 1, Claims: 2, OpenPRs: 1, Overlap: 1, ExcludedClaims: 1},
			limit: 1,
			want:  "in flight: 1 (claims 2, PRs 1, overlap 1, excluded 1) of max 1",
		},
		{
			name:  "excluded done claims",
			f:     Flight{InFlight: 41, Claims: 53, OpenPRs: 38, Overlap: 31, ExcludedDoneClaims: make([]string, 19)},
			limit: 40,
			want:  "in flight: 41 (claims 53, PRs 38, overlap 31, excluded done 19) of max 40",
		},
		{
			name:  "both excluded and excluded done",
			f:     Flight{InFlight: 2, Claims: 5, OpenPRs: 3, Overlap: 2, ExcludedClaims: 2, ExcludedDoneClaims: []string{"PRJ-1", "PRJ-3"}},
			limit: 2,
			want:  "in flight: 2 (claims 5, PRs 3, overlap 2, excluded 2, excluded done 2) of max 2",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := inFlightLine(tc.f, tc.limit); got != tc.want {
				t.Fatalf("inFlightLine() = %q, want %q", got, tc.want)
			}
		})
	}
}
