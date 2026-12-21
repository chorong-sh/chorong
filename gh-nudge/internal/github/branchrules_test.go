package github

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestBranchRequiredChecksFromRuleset(t *testing.T) {
	exec := &routeExec{
		route: map[string]string{
			"repos/acme/widgets/rules/branches/main?per_page=100": `[
				{"type": "pull_request", "parameters": {"required_approving_review_count": 1}},
				{"type": "required_status_checks", "parameters": {
					"required_status_checks": [
						{"context": "ci/build", "integration_id": 15368},
						{"context": "lint"}
					]
				}},
				{"type": "required_status_checks", "parameters": {
					"required_status_checks": [
						{"context": "lint"},
						{"context": "security"}
					]
				}}
			]`,
		},
		fail: map[string]error{
			"repos/acme/widgets/branches/main/protection/required_status_checks": errors.New("gh: Branch not protected (HTTP 404)"),
		},
	}
	client := NewClientWithExecutor(exec)

	got, err := client.BranchRequiredChecks("acme", "widgets", "main")
	if err != nil {
		t.Fatalf("BranchRequiredChecks() error = %v", err)
	}
	want := []string{"ci/build", "lint", "security"}
	if !slices.Equal(got, want) {
		t.Errorf("BranchRequiredChecks() = %v, want %v", got, want)
	}
}

func TestBranchRequiredChecksFromRulesetIgnoresProtection403(t *testing.T) {
	exec := &routeExec{
		route: map[string]string{
			"repos/acme/widgets/rules/branches/main?per_page=100": `[
				{"type": "required_status_checks", "parameters": {
					"required_status_checks": [{"context": "ci"}]
				}}
			]`,
		},
		fail: map[string]error{
			"repos/acme/widgets/branches/main/protection/required_status_checks": errors.New("gh: Must have admin rights to Repository. (HTTP 403)"),
		},
	}
	client := NewClientWithExecutor(exec)

	got, err := client.BranchRequiredChecks("acme", "widgets", "main")
	if err != nil {
		t.Fatalf("BranchRequiredChecks() error = %v", err)
	}
	if !slices.Equal(got, []string{"ci"}) {
		t.Errorf("BranchRequiredChecks() = %v, want [ci]", got)
	}
}

func TestBranchRequiredChecksFromClassicBranchProtection(t *testing.T) {
	exec := &routeExec{
		route: map[string]string{
			"repos/acme/widgets/rules/branches/main?per_page=100": `[]`,
			"repos/acme/widgets/branches/main/protection/required_status_checks": `{
				"strict": true,
				"contexts": ["ci", "legacy-status"],
				"checks": [
					{"context": "ci", "app_id": 15368},
					{"context": "bazel-test", "app_id": 15368}
				]
			}`,
		},
	}
	client := NewClientWithExecutor(exec)

	got, err := client.BranchRequiredChecks("acme", "widgets", "main")
	if err != nil {
		t.Fatalf("BranchRequiredChecks() error = %v", err)
	}
	want := []string{"ci", "bazel-test", "legacy-status"}
	if !slices.Equal(got, want) {
		t.Errorf("BranchRequiredChecks() = %v, want %v", got, want)
	}
}

func TestBranchRequiredChecksCombinesRulesetAndProtection(t *testing.T) {
	exec := &routeExec{
		route: map[string]string{
			"repos/acme/widgets/rules/branches/release%2Fv1?per_page=100": `[
				{"type": "required_status_checks", "parameters": {
					"required_status_checks": [{"context": "ci"}, {"context": "ruleset-check"}]
				}}
			]`,
			"repos/acme/widgets/branches/release%2Fv1/protection/required_status_checks": `{
				"contexts": ["ci", "protection-check"]
			}`,
		},
	}
	client := NewClientWithExecutor(exec)

	got, err := client.BranchRequiredChecks("acme", "widgets", "release/v1")
	if err != nil {
		t.Fatalf("BranchRequiredChecks() error = %v", err)
	}
	want := []string{"ci", "ruleset-check", "protection-check"}
	if !slices.Equal(got, want) {
		t.Errorf("BranchRequiredChecks() = %v, want %v", got, want)
	}
}

func TestBranchRequiredChecksEmptyLiveRule(t *testing.T) {
	exec := &routeExec{
		route: map[string]string{
			"repos/acme/widgets/rules/branches/main?per_page=100": `[]`,
		},
		fail: map[string]error{
			"repos/acme/widgets/branches/main/protection/required_status_checks": errors.New("gh: Branch not protected (HTTP 404)"),
		},
	}
	client := NewClientWithExecutor(exec)

	got, err := client.BranchRequiredChecks("acme", "widgets", "main")
	if err != nil {
		t.Fatalf("BranchRequiredChecks() error = %v", err)
	}
	if len(got) != 0 {
		t.Errorf("BranchRequiredChecks() = %v, want empty", got)
	}
}

func TestBranchRequiredChecksErrorsWhenUnreadable(t *testing.T) {
	tests := []struct {
		name  string
		route map[string]string
		fail  map[string]error
	}{
		{
			name: "both fail with 403",
			fail: map[string]error{
				"repos/acme/widgets/rules/branches/main?per_page=100":                errors.New("HTTP 403"),
				"repos/acme/widgets/branches/main/protection/required_status_checks": errors.New("HTTP 403"),
			},
		},
		{
			name: "empty ruleset and protection 403",
			route: map[string]string{
				"repos/acme/widgets/rules/branches/main?per_page=100": `[]`,
			},
			fail: map[string]error{
				"repos/acme/widgets/branches/main/protection/required_status_checks": errors.New("HTTP 403"),
			},
		},
		{
			name: "ruleset fails and protection 404",
			fail: map[string]error{
				"repos/acme/widgets/rules/branches/main?per_page=100":                errors.New("HTTP 500"),
				"repos/acme/widgets/branches/main/protection/required_status_checks": errors.New("HTTP 404"),
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			exec := &routeExec{route: tc.route, fail: tc.fail}
			client := NewClientWithExecutor(exec)
			if _, err := client.BranchRequiredChecks("acme", "widgets", "main"); err == nil {
				t.Fatal("BranchRequiredChecks() error = nil, want error")
			}
			// Errors must not be cached: a second call invokes the API again.
			callsAfterFirst := len(exec.calls)
			if _, err := client.BranchRequiredChecks("acme", "widgets", "main"); err == nil {
				t.Fatal("second BranchRequiredChecks() error = nil, want error")
			}
			if len(exec.calls) <= callsAfterFirst {
				t.Errorf("calls = %d, want > %d (errors should not be cached)", len(exec.calls), callsAfterFirst)
			}
		})
	}
}

func TestBranchRequiredChecksMemoryCacheAndExpiry(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	exec := &routeExec{
		route: map[string]string{
			"repos/acme/widgets/rules/branches/main?per_page=100": `[
				{"type": "required_status_checks", "parameters": {
					"required_status_checks": [{"context": "ci"}]
				}}
			]`,
		},
		fail: map[string]error{
			"repos/acme/widgets/branches/main/protection/required_status_checks": errors.New("HTTP 404"),
		},
	}
	client := NewClientWithExecutor(exec)
	client.SetClock(func() time.Time { return now })
	client.SetBranchRulesCacheTTL(3 * time.Minute)

	first, err := client.BranchRequiredChecks("acme", "widgets", "main")
	if err != nil {
		t.Fatalf("first call error = %v", err)
	}
	if !slices.Equal(first, []string{"ci"}) {
		t.Fatalf("first = %v, want [ci]", first)
	}
	callsAfterFirst := len(exec.calls)

	// Mutating the returned slice must not corrupt the cache.
	first[0] = "mutated"

	now = now.Add(2 * time.Minute)
	second, err := client.BranchRequiredChecks("acme", "widgets", "main")
	if err != nil {
		t.Fatalf("second call error = %v", err)
	}
	if !slices.Equal(second, []string{"ci"}) {
		t.Fatalf("second = %v, want [ci]", second)
	}
	if len(exec.calls) != callsAfterFirst {
		t.Errorf("cache miss within TTL: calls = %d, want %d", len(exec.calls), callsAfterFirst)
	}

	// Update live rule and advance past TTL: cache expires and re-fetches.
	exec.route["repos/acme/widgets/rules/branches/main?per_page=100"] = `[
		{"type": "required_status_checks", "parameters": {
			"required_status_checks": [{"context": "ci"}, {"context": "lint"}]
		}}
	]`
	now = now.Add(2 * time.Minute) // 4m total > 3m TTL
	third, err := client.BranchRequiredChecks("acme", "widgets", "main")
	if err != nil {
		t.Fatalf("third call error = %v", err)
	}
	if !slices.Equal(third, []string{"ci", "lint"}) {
		t.Errorf("third = %v, want [ci lint]", third)
	}
	if len(exec.calls) <= callsAfterFirst {
		t.Errorf("cache did not expire after TTL: calls = %d", len(exec.calls))
	}
}

func TestBranchRequiredChecksDiskCacheAcrossClients(t *testing.T) {
	cacheDir := t.TempDir()
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	exec1 := &routeExec{
		route: map[string]string{
			"repos/acme/widgets/rules/branches/main?per_page=100": `[
				{"type": "required_status_checks", "parameters": {
					"required_status_checks": [{"context": "ci"}, {"context": "lint"}]
				}}
			]`,
		},
		fail: map[string]error{
			"repos/acme/widgets/branches/main/protection/required_status_checks": errors.New("HTTP 404"),
		},
	}
	client1 := NewClientWithExecutor(exec1)
	client1.SetBranchRulesCacheDir(cacheDir)
	client1.SetBranchRulesCacheTTL(5 * time.Minute)
	client1.SetClock(func() time.Time { return now })

	got1, err := client1.BranchRequiredChecks("acme", "widgets", "main")
	if err != nil {
		t.Fatalf("client1 error = %v", err)
	}
	if !slices.Equal(got1, []string{"ci", "lint"}) {
		t.Fatalf("client1 = %v, want [ci lint]", got1)
	}

	// Second client with empty memory cache and failing executor hits disk cache within TTL.
	now = now.Add(2 * time.Minute)
	exec2 := &routeExec{}
	client2 := NewClientWithExecutor(exec2)
	client2.SetBranchRulesCacheDir(cacheDir)
	client2.SetBranchRulesCacheTTL(5 * time.Minute)
	client2.SetClock(func() time.Time { return now })

	got2, err := client2.BranchRequiredChecks("acme", "widgets", "main")
	if err != nil {
		t.Fatalf("client2 error = %v", err)
	}
	if !slices.Equal(got2, []string{"ci", "lint"}) {
		t.Fatalf("client2 = %v, want [ci lint]", got2)
	}
	if len(exec2.calls) != 0 {
		t.Errorf("client2 made %d API calls on disk cache hit, want 0", len(exec2.calls))
	}

	// Corrupt disk cache file is ignored and replaced by a fresh fetch.
	entries, err := os.ReadDir(cacheDir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("cacheDir entries = %v, err = %v", entries, err)
	}
	cacheFile := filepath.Join(cacheDir, entries[0].Name())
	if err := os.WriteFile(cacheFile, []byte("{corrupt"), 0o600); err != nil {
		t.Fatalf("corrupt cache file: %v", err)
	}
	exec3 := &routeExec{
		route: map[string]string{
			"repos/acme/widgets/rules/branches/main?per_page=100": `[
				{"type": "required_status_checks", "parameters": {
					"required_status_checks": [{"context": "fresh"}]
				}}
			]`,
		},
		fail: map[string]error{
			"repos/acme/widgets/branches/main/protection/required_status_checks": errors.New("HTTP 404"),
		},
	}
	client3 := NewClientWithExecutor(exec3)
	client3.SetBranchRulesCacheDir(cacheDir)
	client3.SetBranchRulesCacheTTL(5 * time.Minute)
	client3.SetClock(func() time.Time { return now })

	got3, err := client3.BranchRequiredChecks("acme", "widgets", "main")
	if err != nil {
		t.Fatalf("client3 error = %v", err)
	}
	if !slices.Equal(got3, []string{"fresh"}) {
		t.Errorf("client3 = %v, want [fresh]", got3)
	}
	if len(exec3.calls) == 0 || !strings.Contains(exec3.calls[0], "rules/branches/main") {
		t.Errorf("client3 calls = %v, want live fetch", exec3.calls)
	}
}
