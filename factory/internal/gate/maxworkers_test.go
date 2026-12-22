package gate

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	executor "github.com/jaeyeom/go-cmdexec"

	"github.com/chorong-sh/chorong/factory/internal/agentbus"
	"github.com/chorong-sh/chorong/factory/internal/config"
	"github.com/chorong-sh/chorong/factory/internal/herdr"
	"github.com/chorong-sh/chorong/factory/internal/store"
)

func TestGateMaxWorkers(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	baseInputs := func(claims []store.Claim) Inputs {
		return Inputs{
			Tabs: []herdr.Tab{
				{ID: "w1:t1", Label: "PRJ-1", AgentStatus: herdr.AgentStatusWorking},
			},
			Panes: []herdr.Pane{
				{ID: "w1:p1", TabID: "w1:t1", AgentStatus: herdr.AgentStatusWorking, Cwd: "/repo"},
			},
			GitStatus:    func(context.Context, string) (string, error) { return "", nil },
			ActiveClaims: claims,
			Now:          now,
			MaxWorkers:   3,
		}
	}
	d := config.Defaults{MaxInFlight: 5}

	res := Check(context.Background(), baseInputs([]store.Claim{
		{Source: "jira:acme", ID: "PRJ-1", State: store.Started, TabID: "w1:t1"},
		{Source: "jira:acme", ID: "PRJ-2", State: store.Started}, // subagent claim
	}), "/repo", d)
	if !res.OK {
		t.Fatalf("expected OK with 2/3 workers, got reasons: %v", res.Reasons)
	}

	res = Check(context.Background(), baseInputs([]store.Claim{
		{Source: "jira:acme", ID: "PRJ-1", State: store.Started, TabID: "w1:t1"},
		{Source: "jira:acme", ID: "PRJ-2", State: store.Started},
		{Source: "jira:acme", ID: "PRJ-3", State: store.Claimed},
	}), "/repo", d)
	if res.OK {
		t.Fatal("expected refusal with 3/3 workers")
	}
	if len(res.Reasons) != 1 || !strings.Contains(res.Reasons[0], "3 running workers (max_workers 3)") {
		t.Fatalf("reasons = %v", res.Reasons)
	}
}

func TestGateMaxWorkersScopesToTargetSource(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	d := config.Defaults{MaxInFlight: 10}
	cleanGit := func(context.Context, string) (string, error) { return "", nil }

	tests := []struct {
		name        string
		source      string
		maxWorkers  int
		tabs        []herdr.Tab
		panes       []herdr.Pane
		claims      []store.Claim
		wantOK      bool
		wantRunning int
		wantReason  string
	}{
		{
			name:       "unrelated open-tab claims do not consume target source slots",
			source:     "github:tactics",
			maxWorkers: 3,
			tabs: []herdr.Tab{
				{ID: "w0:tD", Label: "HIVEMIND-31", AgentStatus: herdr.AgentStatusWorking},
				{ID: "wR:t3X", Label: "CHORONG-175", AgentStatus: herdr.AgentStatusWorking},
				{ID: "w1:t1", Label: "tactics#907", AgentStatus: herdr.AgentStatusWorking},
			},
			panes: []herdr.Pane{
				{ID: "w0:p1", TabID: "w0:tD", AgentStatus: herdr.AgentStatusWorking, Cwd: "/repos/project-hivemind"},
				{ID: "wR:p1", TabID: "wR:t3X", AgentStatus: herdr.AgentStatusWorking, Cwd: "/repos/chorong"},
				{ID: "w1:p1", TabID: "w1:t1", AgentStatus: herdr.AgentStatusWorking, Cwd: "/repos/.tactics-worktrees/slot-1"},
			},
			claims: []store.Claim{
				{Source: "github:project-hivemind", ID: "roboco-io/project-hivemind#31", State: store.Started, TabID: "w0:tD"},
				{Source: "github:chorong", ID: "chorong-sh/chorong#175", State: store.Started, TabID: "wR:t3X"},
				{Source: "github:tactics", ID: "org/tactics#907", State: store.Started, TabID: "w1:t1"},
			},
			wantOK:      true,
			wantRunning: 1,
		},
		{
			name:       "unrelated subagent and claimed entries do not consume target source slots",
			source:     "github:tactics",
			maxWorkers: 3,
			claims: []store.Claim{
				{Source: "github:project-hivemind", ID: "roboco-io/project-hivemind#31", State: store.Started},
				{Source: "github:chorong", ID: "chorong-sh/chorong#175", State: store.Claimed},
				{Source: "github:tactics", ID: "org/tactics#907", State: store.Started},
				{Source: "github:tactics", ID: "org/tactics#908", State: store.Claimed},
			},
			wantOK:      true,
			wantRunning: 2,
		},
		{
			name:       "target source reaching max_workers still refuses",
			source:     "github:tactics",
			maxWorkers: 3,
			tabs: []herdr.Tab{
				{ID: "w0:tD", Label: "HIVEMIND-31", AgentStatus: herdr.AgentStatusWorking},
				{ID: "w1:t1", Label: "tactics#907", AgentStatus: herdr.AgentStatusWorking},
				{ID: "w1:t2", Label: "tactics#908", AgentStatus: herdr.AgentStatusIdle},
			},
			panes: []herdr.Pane{
				{ID: "w0:p1", TabID: "w0:tD", AgentStatus: herdr.AgentStatusWorking, Cwd: "/repos/project-hivemind"},
				{ID: "w1:p1", TabID: "w1:t1", AgentStatus: herdr.AgentStatusWorking, Cwd: "/repos/.tactics-worktrees/slot-1"},
				{ID: "w1:p2", TabID: "w1:t2", AgentStatus: herdr.AgentStatusIdle, Cwd: "/repos/.tactics-worktrees/slot-2"},
			},
			claims: []store.Claim{
				{Source: "github:project-hivemind", ID: "roboco-io/project-hivemind#31", State: store.Started, TabID: "w0:tD"},
				{Source: "github:tactics", ID: "org/tactics#907", State: store.Started, TabID: "w1:t1"},
				{Source: "github:tactics", ID: "org/tactics#908", State: store.Started, TabID: "w1:t2"},
				{Source: "github:tactics", ID: "org/tactics#909", State: store.Claimed},
			},
			wantOK:      false,
			wantRunning: 3,
			wantReason:  "3 running workers (max_workers 3)",
		},
		{
			name:       "handed-off target claim with closed tab does not consume slot",
			source:     "github:tactics",
			maxWorkers: 3,
			tabs: []herdr.Tab{
				{ID: "w0:tD", Label: "HIVEMIND-31", AgentStatus: herdr.AgentStatusWorking},
				{ID: "w1:t1", Label: "tactics#907", AgentStatus: herdr.AgentStatusWorking},
				{ID: "w1:t2", Label: "tactics#908", AgentStatus: herdr.AgentStatusWorking},
			},
			panes: []herdr.Pane{
				{ID: "w0:p1", TabID: "w0:tD", AgentStatus: herdr.AgentStatusWorking, Cwd: "/repos/project-hivemind"},
				{ID: "w1:p1", TabID: "w1:t1", AgentStatus: herdr.AgentStatusWorking, Cwd: "/repos/.tactics-worktrees/slot-1"},
				{ID: "w1:p2", TabID: "w1:t2", AgentStatus: herdr.AgentStatusWorking, Cwd: "/repos/.tactics-worktrees/slot-2"},
			},
			claims: []store.Claim{
				{Source: "github:project-hivemind", ID: "roboco-io/project-hivemind#31", State: store.Started, TabID: "w0:tD"},
				{Source: "github:tactics", ID: "org/tactics#907", State: store.Started, TabID: "w1:t1"},
				{Source: "github:tactics", ID: "org/tactics#908", State: store.Started, TabID: "w1:t2"},
				{Source: "github:tactics", ID: "org/tactics#906", State: store.HandedOff, TabID: "w1:t0"},
			},
			wantOK:      true,
			wantRunning: 2,
		},
		{
			name:       "untracked working tab in target checkout still counts toward max_workers",
			source:     "github:tactics",
			maxWorkers: 3,
			tabs: []herdr.Tab{
				{ID: "w1:t1", Label: "tactics#907", AgentStatus: herdr.AgentStatusWorking},
				{ID: "w1:t2", Label: "tactics#908", AgentStatus: herdr.AgentStatusWorking},
				{ID: "w1:t9", Label: "manual", AgentStatus: herdr.AgentStatusWorking},
			},
			panes: []herdr.Pane{
				{ID: "w1:p1", TabID: "w1:t1", AgentStatus: herdr.AgentStatusWorking, Cwd: "/repos/.tactics-worktrees/slot-1"},
				{ID: "w1:p2", TabID: "w1:t2", AgentStatus: herdr.AgentStatusWorking, Cwd: "/repos/.tactics-worktrees/slot-2"},
				{ID: "w1:p9", TabID: "w1:t9", AgentStatus: herdr.AgentStatusWorking, Cwd: "/repos/tactics"},
			},
			claims: []store.Claim{
				{Source: "github:tactics", ID: "org/tactics#907", State: store.Started, TabID: "w1:t1"},
				{Source: "github:tactics", ID: "org/tactics#908", State: store.Started, TabID: "w1:t2"},
			},
			wantOK:      false,
			wantRunning: 3,
			wantReason:  "3 running workers (max_workers 3)",
		},
		{
			name:       "empty source keeps unscoped claim counting across sources",
			source:     "",
			maxWorkers: 2,
			tabs: []herdr.Tab{
				{ID: "w0:tD", Label: "HIVEMIND-31", AgentStatus: herdr.AgentStatusWorking},
				{ID: "w1:t1", Label: "tactics#907", AgentStatus: herdr.AgentStatusWorking},
			},
			panes: []herdr.Pane{
				{ID: "w0:p1", TabID: "w0:tD", AgentStatus: herdr.AgentStatusWorking, Cwd: "/repos/project-hivemind"},
				{ID: "w1:p1", TabID: "w1:t1", AgentStatus: herdr.AgentStatusWorking, Cwd: "/repos/tactics"},
			},
			claims: []store.Claim{
				{Source: "github:project-hivemind", ID: "roboco-io/project-hivemind#31", State: store.Started, TabID: "w0:tD"},
				{Source: "github:tactics", ID: "org/tactics#907", State: store.Started, TabID: "w1:t1"},
			},
			wantOK:      false,
			wantRunning: 2,
			wantReason:  "2 running workers (max_workers 2)",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			res := Check(context.Background(), Inputs{
				Tabs:         tc.tabs,
				Panes:        tc.panes,
				GitStatus:    cleanGit,
				ActiveClaims: tc.claims,
				Now:          now,
				Source:       tc.source,
				MaxWorkers:   tc.maxWorkers,
			}, "/repos/tactics", d)
			if res.OK != tc.wantOK {
				t.Fatalf("OK = %t, want %t (reasons=%v)", res.OK, tc.wantOK, res.Reasons)
			}
			if res.RunningWorkers != tc.wantRunning {
				t.Fatalf("RunningWorkers = %d, want %d", res.RunningWorkers, tc.wantRunning)
			}
			if tc.wantReason != "" {
				if len(res.Reasons) != 1 || res.Reasons[0] != tc.wantReason {
					t.Fatalf("reasons = %v, want [%q]", res.Reasons, tc.wantReason)
				}
			}
		})
	}
}

func TestGitWorktreeAddAndRemove(t *testing.T) {
	t.Parallel()
	mock := executor.NewMockExecutor()
	mock.ExpectCommandWithArgs("git", "-C", "/repo", "fetch", "origin", "main").
		WillSucceed("", 0).Once().Build()
	mock.ExpectCommandWithArgs("git", "-C", "/repo", "rev-parse", "--verify", "--quiet", "refs/remotes/origin/main").
		WillSucceed("abc1234\n", 0).Once().Build()
	mock.ExpectCommandWithArgs("git", "-C", "/repo", "worktree", "add", "-b", "factory/PRJ-1", "/repo-wt/PRJ-1", "origin/main").
		WillSucceed("", 0).Once().Build()
	mock.ExpectCommandWithArgs("git", "-C", "/repo", "worktree", "remove", "/repo-wt/PRJ-1").
		WillSucceed("", 0).Once().Build()

	add := GitWorktreeAdd(mock)
	if err := add(context.Background(), "/repo", "/repo-wt/PRJ-1", "factory/PRJ-1", "main"); err != nil {
		t.Fatalf("GitWorktreeAdd: %v", err)
	}
	rm := GitWorktreeRemove(mock)
	if err := rm(context.Background(), "/repo", "/repo-wt/PRJ-1"); err != nil {
		t.Fatalf("GitWorktreeRemove: %v", err)
	}
	if err := mock.AssertExpectationsMet(); err != nil {
		t.Fatal(err)
	}
}

func TestGateWorktreeIsolation(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	d := config.Defaults{MaxInFlight: 5}
	baseInputs := func(worktree bool, branch string, gitCalls, leaseCalls *int) Inputs {
		return Inputs{
			Tabs: []herdr.Tab{
				{ID: "w1:t1", Label: "PRJ-1", AgentStatus: herdr.AgentStatusWorking},
			},
			Panes: []herdr.Pane{
				{ID: "w1:p1", TabID: "w1:t1", AgentStatus: herdr.AgentStatusWorking, Cwd: "/repo-wt/PRJ-1"},
			},
			GitStatus: func(_ context.Context, dir string) (string, error) {
				*gitCalls++
				if dir == "/repo-wt/PRJ-1" {
					return " M dirty.go\n", nil
				}
				return " M main-dirty.go\n", nil
			},
			BaseBranch: "main",
			Require:    config.GateOnBase,
			GitBranch: func(_ context.Context, dir string) (string, error) {
				*gitCalls++
				if dir == "/repo-wt/PRJ-1" {
					return "factory/PRJ-1", nil
				}
				return branch, nil
			},
			LeaseGate: config.LeaseGateAuto,
			Lease: func(context.Context, string) (agentbus.Reading, error) {
				*leaseCalls++
				return guarded(heldBy("pm/foo", "PRJ-9 other", 0)), nil
			},
			ActiveClaims: []store.Claim{
				{Source: "jira:acme", ID: "PRJ-1", State: store.Started, TabID: "w1:t1", Worktree: "/repo-wt/PRJ-1"},
			},
			Now:        now,
			MaxWorkers: 2,
			Worktree:   worktree,
		}
	}

	var gitCalls, leaseCalls int
	res := Check(context.Background(), baseInputs(true, "other", &gitCalls, &leaseCalls), "/repo", d)
	if !res.OK {
		t.Fatalf("worktree=true: expected OK despite dirty/off-base/leased main checkout, got reasons: %v", res.Reasons)
	}
	if gitCalls != 0 || leaseCalls != 0 {
		t.Fatalf("worktree=true: gitCalls=%d leaseCalls=%d, want 0, 0", gitCalls, leaseCalls)
	}
	if len(res.Notes) != 0 || len(res.CheckoutReasons) != 0 || res.HasWorkingAgent {
		t.Fatalf("worktree=true: notes=%v checkoutReasons=%v hasWorking=%t, want empty/false", res.Notes, res.CheckoutReasons, res.HasWorkingAgent)
	}

	gitCalls, leaseCalls = 0, 0
	res = Check(context.Background(), baseInputs(false, "other", &gitCalls, &leaseCalls), "/repo", d)
	if res.OK {
		t.Fatal("worktree=false: expected refusal when main checkout is dirty, off base, and leased")
	}
	if gitCalls == 0 || leaseCalls == 0 {
		t.Fatalf("worktree=false: gitCalls=%d leaseCalls=%d, want both > 0", gitCalls, leaseCalls)
	}
	wantReasons := []string{
		"/repo has uncommitted changes (1 files)",
		"/repo: expected branch main, found other",
		"/repo: lease held by pm/foo until " + localClock(leaseDeadline) + " (0 queued)",
	}
	if !slices.Equal(res.Reasons, wantReasons) {
		t.Fatalf("worktree=false reasons = %q, want %q", res.Reasons, wantReasons)
	}
}

func TestGateWorktreeSkipsMainCheckoutLeaseAndGit(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	holdFile := filepath.Join(t.TempDir(), "hold")
	if err := os.WriteFile(holdFile, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name           string
		worktree       bool
		leaseGate      string
		leaseReading   agentbus.Reading
		leaseErr       error
		dirty          bool
		branch         string
		require        string
		ahead          int
		maxWorkers     int
		maxInFlight    int
		minInterval    time.Duration
		lastStarted    time.Time
		tabs           []herdr.Tab
		panes          []herdr.Pane
		claims         []store.Claim
		holdFiles      []string
		holdTabs       []string
		wantOK         bool
		wantReasons    []string
		wantGitCalls   bool
		wantLeaseCalls bool
	}{
		{
			name:         "worktree skips auto held lease and dirty clean_against_base main checkout",
			worktree:     true,
			leaseGate:    config.LeaseGateAuto,
			leaseReading: guarded(heldBy("pm/foo", "PRJ-9", 1)),
			dirty:        true,
			branch:       "feature",
			require:      config.GateCleanAgainstBase,
			ahead:        2,
			maxWorkers:   3,
			wantOK:       true,
		},
		{
			name:       "worktree skips required missing agentbus",
			worktree:   true,
			leaseGate:  config.LeaseGateRequired,
			leaseErr:   errors.New("agentbus not installed"),
			dirty:      true,
			branch:     "other",
			require:    config.GateOnBase,
			maxWorkers: 3,
			wantOK:     true,
		},
		{
			name:         "worktree skips queue paused lease",
			worktree:     true,
			leaseGate:    config.LeaseGateQueue,
			leaseReading: guarded(agentbus.Status{State: agentbus.StatePaused, Holder: &agentbus.Holder{Handle: "user"}}),
			dirty:        true,
			maxWorkers:   3,
			wantOK:       true,
		},
		{
			name:         "worktree skips queue-required needs-adopt lease",
			worktree:     true,
			leaseGate:    config.LeaseGateQueueRequired,
			leaseReading: guarded(agentbus.Status{State: agentbus.StateNeedsAdopt}),
			dirty:        true,
			maxWorkers:   3,
			wantOK:       true,
		},
		{
			name:         "worktree still enforces max_workers",
			worktree:     true,
			leaseGate:    config.LeaseGateAuto,
			leaseReading: guarded(heldBy("pm/foo", "PRJ-9", 0)),
			dirty:        true,
			maxWorkers:   2,
			claims: []store.Claim{
				{Source: "github:tactics", ID: "org/tactics#1", State: store.Started},
				{Source: "github:tactics", ID: "org/tactics#2", State: store.Claimed},
			},
			wantOK:      false,
			wantReasons: []string{"2 running workers (max_workers 2)"},
		},
		{
			name:         "worktree still enforces max_in_flight",
			worktree:     true,
			leaseGate:    config.LeaseGateAuto,
			leaseReading: guarded(heldBy("pm/foo", "PRJ-9", 0)),
			dirty:        true,
			maxWorkers:   3,
			maxInFlight:  1,
			claims: []store.Claim{
				{Source: "github:tactics", ID: "org/tactics#1", State: store.Started},
			},
			wantOK:      false,
			wantReasons: []string{"in flight: 1 (claims 1, PRs 0, overlap 0) of max 1"},
		},
		{
			name:         "worktree still enforces hold_files and min_start_interval",
			worktree:     true,
			leaseGate:    config.LeaseGateRequired,
			leaseReading: guarded(heldBy("pm/foo", "PRJ-9", 0)),
			dirty:        true,
			maxWorkers:   3,
			minInterval:  10 * time.Minute,
			lastStarted:  now.Add(-2 * time.Minute),
			holdFiles:    []string{holdFile},
			wantOK:       false,
			wantReasons:  []string{"hold " + holdFile, "last start 2m0s ago (min 10m0s)"},
		},
		{
			name:         "worktree still enforces hold_tabs",
			worktree:     true,
			leaseGate:    config.LeaseGateAuto,
			leaseReading: guarded(heldBy("pm/foo", "PRJ-9", 0)),
			maxWorkers:   3,
			tabs:         []herdr.Tab{{ID: "w1:t9", Label: "maintenance", AgentStatus: herdr.AgentStatusIdle}},
			holdTabs:     []string{"maintenance"},
			wantOK:       false,
			wantReasons:  []string{"hold tab maintenance (w1:t9) is idle"},
		},
		{
			name:         "worktree with max_workers=1 still enforces single working agent check",
			worktree:     true,
			leaseGate:    config.LeaseGateAuto,
			leaseReading: guarded(heldBy("pm/foo", "PRJ-9", 0)),
			dirty:        true,
			maxWorkers:   1,
			tabs:         []herdr.Tab{{ID: "w1:t1", Label: "tactics#1", AgentStatus: herdr.AgentStatusWorking}},
			panes:        []herdr.Pane{{ID: "w1:p1", TabID: "w1:t1", AgentStatus: herdr.AgentStatusWorking, Cwd: "/repos/.tactics-worktrees/slot-1"}},
			wantOK:       false,
			wantReasons:  []string{"agent tactics#1 (w1:t1) is working"},
		},
		{
			name:           "non-worktree still enforces main checkout lease and dirty/branch checks",
			worktree:       false,
			leaseGate:      config.LeaseGateAuto,
			leaseReading:   guarded(heldBy("pm/foo", "PRJ-9", 1)),
			dirty:          true,
			branch:         "feature",
			require:        config.GateCleanAgainstBase,
			ahead:          2,
			maxWorkers:     3,
			wantOK:         false,
			wantGitCalls:   true,
			wantLeaseCalls: true,
			wantReasons: []string{
				"/repos/tactics has uncommitted changes (1 files)",
				"/repos/tactics: expected no commits beyond origin/main, found 2 on feature",
				"/repos/tactics: lease held by pm/foo until " + localClock(leaseDeadline) + " (1 queued)",
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var gitCalls, leaseCalls int
			in := Inputs{
				Tabs:       tc.tabs,
				Panes:      tc.panes,
				HoldFiles:  tc.holdFiles,
				HoldTabs:   tc.holdTabs,
				BaseBranch: "main",
				Require:    tc.require,
				GitStatus: func(context.Context, string) (string, error) {
					gitCalls++
					if tc.dirty {
						return " M dirty.go\n", nil
					}
					return "", nil
				},
				GitBranch: func(context.Context, string) (string, error) {
					gitCalls++
					if tc.branch != "" {
						return tc.branch, nil
					}
					return "main", nil
				},
				GitAhead: func(context.Context, string, string) (int, error) {
					gitCalls++
					return tc.ahead, nil
				},
				ActiveClaims:  tc.claims,
				LastStartedAt: tc.lastStarted,
				Now:           now,
				LeaseGate:     tc.leaseGate,
				Lease: func(context.Context, string) (agentbus.Reading, error) {
					leaseCalls++
					return tc.leaseReading, tc.leaseErr
				},
				Source:     "github:tactics",
				MaxWorkers: tc.maxWorkers,
				Worktree:   tc.worktree,
			}
			if in.Require == "" {
				in.BaseBranch = ""
			}
			d := config.Defaults{MaxInFlight: 5, MinStartInterval: tc.minInterval}
			if tc.maxInFlight > 0 {
				d.MaxInFlight = tc.maxInFlight
			}

			res := Check(context.Background(), in, "/repos/tactics", d)
			if res.OK != tc.wantOK {
				t.Fatalf("OK = %t, want %t (reasons=%q, notes=%q)", res.OK, tc.wantOK, res.Reasons, res.Notes)
			}
			if !slices.Equal(res.Reasons, tc.wantReasons) {
				t.Fatalf("reasons = %q, want %q", res.Reasons, tc.wantReasons)
			}
			if (gitCalls > 0) != tc.wantGitCalls {
				t.Fatalf("gitCalls = %d, want calls=%t", gitCalls, tc.wantGitCalls)
			}
			if (leaseCalls > 0) != tc.wantLeaseCalls {
				t.Fatalf("leaseCalls = %d, want calls=%t", leaseCalls, tc.wantLeaseCalls)
			}
			if tc.worktree && len(res.CheckoutReasons) != 0 {
				t.Fatalf("CheckoutReasons = %q, want empty for worktree=true", res.CheckoutReasons)
			}
		})
	}
}
