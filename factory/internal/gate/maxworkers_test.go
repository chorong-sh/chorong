package gate

import (
	"context"
	"strings"
	"testing"
	"time"

	executor "github.com/jaeyeom/go-cmdexec"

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
	baseInputs := func(branch string) Inputs {
		return Inputs{
			Tabs: []herdr.Tab{
				{ID: "w1:t1", Label: "PRJ-1", AgentStatus: herdr.AgentStatusWorking},
			},
			Panes: []herdr.Pane{
				{ID: "w1:p1", TabID: "w1:t1", AgentStatus: herdr.AgentStatusWorking, Cwd: "/repo-wt/PRJ-1"},
			},
			GitStatus: func(_ context.Context, dir string) (string, error) {
				if dir == "/repo-wt/PRJ-1" {
					return " M dirty.go\n", nil
				}
				return "", nil
			},
			BaseBranch: "main",
			Require:    config.GateOnBase,
			GitBranch: func(_ context.Context, dir string) (string, error) {
				if dir == "/repo-wt/PRJ-1" {
					return "factory/PRJ-1", nil
				}
				return branch, nil
			},
			ActiveClaims: []store.Claim{
				{Source: "jira:acme", ID: "PRJ-1", State: store.Started, TabID: "w1:t1", Worktree: "/repo-wt/PRJ-1"},
			},
			Now:        now,
			MaxWorkers: 2,
			Worktree:   true,
		}
	}

	res := Check(context.Background(), baseInputs("main"), "/repo", d)
	if !res.OK {
		t.Fatalf("expected OK with dirty isolated worktree, got reasons: %v", res.Reasons)
	}

	res = Check(context.Background(), baseInputs("other"), "/repo", d)
	if res.OK {
		t.Fatal("expected refusal when main checkout is not on base branch")
	}
	if len(res.Reasons) != 1 || !strings.Contains(res.Reasons[0], "/repo: expected branch main, found other") {
		t.Fatalf("reasons = %v", res.Reasons)
	}
}
