package tick

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/chorong-sh/chorong/factory/internal/agentbus"
	"github.com/chorong-sh/chorong/factory/internal/config"
	"github.com/chorong-sh/chorong/factory/internal/gh"
	"github.com/chorong-sh/chorong/factory/internal/herdr"
	"github.com/chorong-sh/chorong/factory/internal/source"
	"github.com/chorong-sh/chorong/factory/internal/store"
	"github.com/chorong-sh/chorong/factory/internal/verify"
)

func TestSettleFastForwardMainCheckout(t *testing.T) {
	tests := []struct {
		name      string
		status    string
		statusErr error
		branch    string
		branchErr error
		leaseGate string
		lease     func(context.Context, string) (agentbus.Reading, error)
		ffErr     error
		wantFF    bool
	}{
		{
			name:      "clean on base with lease gate off",
			branch:    "main",
			leaseGate: config.LeaseGateOff,
			wantFF:    true,
		},
		{
			name:      "clean on base with unguarded checkout",
			branch:    "main",
			leaseGate: config.LeaseGateAuto,
			lease: func(context.Context, string) (agentbus.Reading, error) {
				return agentbus.Reading{Guarded: false}, nil
			},
			wantFF: true,
		},
		{
			name:      "clean on base with free lease",
			branch:    "main",
			leaseGate: config.LeaseGateAuto,
			lease: func(context.Context, string) (agentbus.Reading, error) {
				return agentbus.Reading{Guarded: true, Status: agentbus.Status{State: agentbus.StateFree}}, nil
			},
			wantFF: true,
		},
		{
			name:      "clean on base with missing agentbus under auto",
			branch:    "main",
			leaseGate: config.LeaseGateAuto,
			lease: func(context.Context, string) (agentbus.Reading, error) {
				return agentbus.Reading{}, agentbus.ErrMissing
			},
			wantFF: true,
		},
		{
			name:      "dirty checkout skips fast-forward",
			status:    " M dirty.go\n",
			branch:    "main",
			leaseGate: config.LeaseGateOff,
			wantFF:    false,
		},
		{
			name:      "git status error skips fast-forward",
			statusErr: errors.New("git status failed"),
			branch:    "main",
			leaseGate: config.LeaseGateOff,
			wantFF:    false,
		},
		{
			name:      "non-base branch skips fast-forward",
			branch:    "feature/work",
			leaseGate: config.LeaseGateOff,
			wantFF:    false,
		},
		{
			name:      "detached HEAD skips fast-forward",
			branch:    "HEAD",
			leaseGate: config.LeaseGateOff,
			wantFF:    false,
		},
		{
			name:      "git branch error skips fast-forward",
			branchErr: errors.New("rev-parse failed"),
			leaseGate: config.LeaseGateOff,
			wantFF:    false,
		},
		{
			name:      "held lease skips fast-forward",
			branch:    "main",
			leaseGate: config.LeaseGateAuto,
			lease: func(context.Context, string) (agentbus.Reading, error) {
				return agentbus.Reading{Guarded: true, Status: agentbus.Status{State: agentbus.StateHeld}}, nil
			},
			wantFF: false,
		},
		{
			name:      "paused lease skips fast-forward",
			branch:    "main",
			leaseGate: config.LeaseGateAuto,
			lease: func(context.Context, string) (agentbus.Reading, error) {
				return agentbus.Reading{Guarded: true, Status: agentbus.Status{State: agentbus.StatePaused}}, nil
			},
			wantFF: false,
		},
		{
			name:      "releasing lease skips fast-forward",
			branch:    "main",
			leaseGate: config.LeaseGateAuto,
			lease: func(context.Context, string) (agentbus.Reading, error) {
				return agentbus.Reading{Guarded: true, Status: agentbus.Status{State: agentbus.StateReleasing}}, nil
			},
			wantFF: false,
		},
		{
			name:      "needs-adopt lease skips fast-forward",
			branch:    "main",
			leaseGate: config.LeaseGateAuto,
			lease: func(context.Context, string) (agentbus.Reading, error) {
				return agentbus.Reading{Guarded: true, Status: agentbus.Status{State: agentbus.StateNeedsAdopt}}, nil
			},
			wantFF: false,
		},
		{
			name:      "lease daemon error skips fast-forward",
			branch:    "main",
			leaseGate: config.LeaseGateAuto,
			lease: func(context.Context, string) (agentbus.Reading, error) {
				return agentbus.Reading{}, errors.New("daemon unreachable")
			},
			wantFF: false,
		},
		{
			name:      "missing agentbus under required skips fast-forward",
			branch:    "main",
			leaseGate: config.LeaseGateRequired,
			lease: func(context.Context, string) (agentbus.Reading, error) {
				return agentbus.Reading{}, agentbus.ErrMissing
			},
			wantFF: false,
		},
		{
			name:      "diverged fast-forward failure is non-fatal",
			branch:    "main",
			leaseGate: config.LeaseGateOff,
			ffErr:     errors.New("fatal: Not possible to fast-forward, aborting."),
			wantFF:    true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			env := newTickEnv(t, []source.Item{readyItem("PRJ-1", "Ship")}, true, true)
			repoDir := env.eng.Config.Sources[0].Cwd
			env.eng.Config.Sources[0].Output = config.Output{Mode: config.OutputModeMerge}
			env.eng.Config.Lease.Gate = tc.leaseGate
			env.eng.Lease = tc.lease
			env.eng.Git = func(_ context.Context, dir string) (string, error) {
				if dir != repoDir {
					return "", nil
				}
				return tc.status, tc.statusErr
			}
			env.eng.GitBranch = func(_ context.Context, dir string) (string, error) {
				if dir != repoDir {
					t.Fatalf("GitBranch dir = %q, want %q", dir, repoDir)
				}
				return tc.branch, tc.branchErr
			}
			env.eng.GitMerge = func(_ context.Context, _, _, _, _ string) (verify.LandedCommit, string, error) {
				return verify.LandedCommit{SHA: "abc1234", Subject: "[PRJ-1] Ship"}, "", nil
			}
			var ffCalls [][2]string
			env.eng.GitFastForward = func(_ context.Context, dir, base string) error {
				ffCalls = append(ffCalls, [2]string{dir, base})
				return tc.ffErr
			}
			if err := env.st.InsertClaim(ctx, store.Claim{
				Source:     "jira:acme",
				ID:         "PRJ-1",
				ClaimedAt:  env.now.Add(-time.Hour),
				UpdatedAt:  env.now.Add(-time.Hour),
				Machine:    "test-host",
				State:      store.Started,
				OutputMode: config.OutputModeMerge,
			}); err != nil {
				t.Fatal(err)
			}

			if err := env.eng.Settle(ctx, []string{"PRJ-1"}); err != nil {
				t.Fatalf("Settle() error = %v", err)
			}
			if tc.wantFF {
				if len(ffCalls) != 1 || ffCalls[0] != [2]string{repoDir, "main"} {
					t.Fatalf("GitFastForward calls = %v, want [[%s main]]", ffCalls, repoDir)
				}
			} else if len(ffCalls) != 0 {
				t.Fatalf("GitFastForward calls = %v, want none", ffCalls)
			}
		})
	}
}

func TestSettleSelfSettleFastForwardsBeforeClosingTab(t *testing.T) {
	ctx := context.Background()
	env := newTickEnv(t, []source.Item{readyItem("PRJ-1", "Ship")}, true, true)
	repoDir := env.eng.Config.Sources[0].Cwd
	wtDir := repoDir + "-wt/slot-1"
	env.eng.Config.CallerPaneID = "w1:p1"
	env.eng.Config.Lease.Gate = config.LeaseGateOff
	env.eng.Config.Sources[0].Output = config.Output{Mode: config.OutputModeMerge}
	env.herd.tabs = []herdr.Tab{{
		ID: "w1:t1", WorkspaceID: "w1", Label: "PRJ-1",
		AgentStatus: herdr.AgentStatusWorking, PaneCount: 1,
	}}
	env.herd.panes = []herdr.Pane{{
		ID: "w1:p1", TabID: "w1:t1", WorkspaceID: "w1",
		AgentStatus: herdr.AgentStatusWorking, Cwd: wtDir,
	}}
	if err := env.st.InsertClaim(ctx, store.Claim{
		Source:      "jira:acme",
		ID:          "PRJ-1",
		ClaimedAt:   env.now.Add(-time.Hour),
		UpdatedAt:   env.now.Add(-time.Hour),
		Machine:     "test-host",
		TabID:       "w1:t1",
		WorkspaceID: "w1",
		Worktree:    wtDir,
		State:       store.Started,
		OutputMode:  config.OutputModeMerge,
	}); err != nil {
		t.Fatal(err)
	}
	env.eng.GitMerge = func(_ context.Context, _, _, _, _ string) (verify.LandedCommit, string, error) {
		return verify.LandedCommit{SHA: "abc1234", Subject: "[PRJ-1] Ship"}, "", nil
	}
	env.eng.Git = func(_ context.Context, _ string) (string, error) { return "", nil }
	env.eng.GitBranch = func(_ context.Context, _ string) (string, error) { return "main", nil }

	var order []string
	env.eng.WorktreeRemove = func(_ context.Context, _, _ string) error {
		order = append(order, "worktree_remove")
		return nil
	}
	env.eng.GitFastForward = func(_ context.Context, dir, base string) error {
		if dir != repoDir || base != "main" {
			t.Fatalf("GitFastForward(%q, %q), want (%q, main)", dir, base, repoDir)
		}
		if got := env.herd.closedTabs(); len(got) != 0 {
			t.Fatalf("CloseTab called before GitFastForward: %v", got)
		}
		order = append(order, "fast_forward")
		return nil
	}
	origCloser := env.eng.Closer
	env.eng.Closer = closerFunc(func(ctx context.Context, tabID string) (string, error) {
		order = append(order, "close_tab")
		return origCloser.CloseTab(ctx, tabID)
	})

	if err := env.eng.Settle(ctx, []string{"PRJ-1"}); err != nil {
		t.Fatalf("Settle() error = %v", err)
	}
	want := []string{"worktree_remove", "fast_forward", "close_tab"}
	if !slices.Equal(order, want) {
		t.Fatalf("order = %v, want %v", order, want)
	}
}

func TestSettleFastForwardSkipsRemoteLaneAndWorkingPRTab(t *testing.T) {
	t.Run("remote lane skips local fast-forward", func(t *testing.T) {
		ctx := context.Background()
		env := newTickEnv(t, []source.Item{readyItem("PRJ-1", "Ship")}, true, true)
		env.eng.Config.Lease.Gate = config.LeaseGateOff
		env.eng.Config.Lanes = []config.Lane{{
			Name:     "mac",
			Machine:  "mac-box",
			Checkout: "/remote/repo",
			Exec:     []string{"ssh", "mac-box"},
			Output:   config.Output{Mode: config.OutputModeMerge},
		}}
		remoteHerd := &fakeHerd{}
		env.eng.Machine = func(string) (LaneMachine, error) {
			return LaneMachine{Sessions: remoteHerd, Closer: remoteHerd, Agent: remoteHerd}, nil
		}
		env.eng.RemoteGitMerge = func(config.Lane) (MergeChecker, error) {
			return func(_ context.Context, _, _, _, _ string) (verify.LandedCommit, string, error) {
				return verify.LandedCommit{SHA: "def5678", Subject: "[PRJ-1] Remote"}, "", nil
			}, nil
		}
		env.eng.GitBranch = func(context.Context, string) (string, error) { return "main", nil }
		called := false
		env.eng.GitFastForward = func(context.Context, string, string) error {
			called = true
			return nil
		}
		if err := env.st.InsertClaim(ctx, store.Claim{
			Source: "jira:acme", ID: "PRJ-1",
			ClaimedAt: env.now.Add(-time.Hour), UpdatedAt: env.now.Add(-time.Hour),
			Machine: "mac-box", Lane: "mac", State: store.Started, OutputMode: config.OutputModeMerge,
		}); err != nil {
			t.Fatal(err)
		}

		if err := env.eng.Settle(ctx, []string{"PRJ-1"}); err != nil {
			t.Fatalf("Settle() error = %v", err)
		}
		if called {
			t.Fatal("GitFastForward called for remote lane")
		}
	})

	t.Run("PR mode working tab left open skips fast-forward", func(t *testing.T) {
		ctx := context.Background()
		env := newTickEnv(t, []source.Item{readyItem("PRJ-1", "Ship")}, true, true)
		env.eng.Config.Lease.Gate = config.LeaseGateOff
		env.herd.tabs = []herdr.Tab{{
			ID: "w1:t1", WorkspaceID: "w1", Label: "PRJ-1",
			AgentStatus: herdr.AgentStatusWorking, PaneCount: 1,
		}}
		env.pulls.merged = []gh.PR{{
			Number: 1, Title: "[PRJ-1] Ship", URL: "https://github.com/acme/repo/pull/1",
			Repo: "acme/repo", Merged: true,
			CreatedAt: env.now.Add(-2 * time.Hour), MergedAt: env.now,
		}}
		env.eng.GitBranch = func(context.Context, string) (string, error) { return "main", nil }
		called := false
		env.eng.GitFastForward = func(context.Context, string, string) error {
			called = true
			return nil
		}
		if err := env.st.InsertClaim(ctx, store.Claim{
			Source: "jira:acme", ID: "PRJ-1",
			ClaimedAt: env.now.Add(-time.Hour), UpdatedAt: env.now.Add(-time.Hour),
			Machine: "test-host", TabID: "w1:t1", WorkspaceID: "w1",
			State: store.Started, OutputMode: config.OutputModePR,
		}); err != nil {
			t.Fatal(err)
		}

		if err := env.eng.Settle(ctx, nil); err != nil {
			t.Fatalf("Settle() error = %v", err)
		}
		if called {
			t.Fatal("GitFastForward called while PR-mode working tab stayed open")
		}
	})
}

func TestTickFastForwardsCleanMainCheckoutOnSettle(t *testing.T) {
	ctx := context.Background()
	env := newTickEnv(t, []source.Item{readyItem("PRJ-1", "Ship")}, true, true)
	repoDir := env.eng.Config.Sources[0].Cwd
	env.eng.Config.Lease.Gate = config.LeaseGateOff
	env.eng.Config.Sources[0].Output = config.Output{Mode: config.OutputModeMerge}
	env.eng.Git = func(context.Context, string) (string, error) { return "", nil }
	env.eng.GitBranch = func(context.Context, string) (string, error) { return "main", nil }
	env.eng.GitMerge = func(_ context.Context, _, _, _, _ string) (verify.LandedCommit, string, error) {
		return verify.LandedCommit{SHA: "abc1234", Subject: "[PRJ-1] Ship"}, "", nil
	}
	var ffCalls [][2]string
	env.eng.GitFastForward = func(_ context.Context, dir, base string) error {
		ffCalls = append(ffCalls, [2]string{dir, base})
		return nil
	}
	if err := env.st.InsertClaim(ctx, store.Claim{
		Source:     "jira:acme",
		ID:         "PRJ-1",
		ClaimedAt:  env.now.Add(-time.Hour),
		UpdatedAt:  env.now.Add(-time.Hour),
		Machine:    "test-host",
		State:      store.Started,
		Spawner:    config.SpawnerSubagent,
		OutputMode: config.OutputModeMerge,
	}); err != nil {
		t.Fatal(err)
	}

	if err := env.eng.Tick(ctx); err != nil {
		t.Fatalf("Tick() error = %v", err)
	}
	if len(ffCalls) != 1 || ffCalls[0] != [2]string{repoDir, "main"} {
		t.Fatalf("GitFastForward calls = %v, want [[%s main]]", ffCalls, repoDir)
	}
}

func TestSettleReleaseDoneClaimFastForwardsCleanMainCheckout(t *testing.T) {
	ctx := context.Background()
	done := readyItem("PRJ-1", "Already done")
	done.Done = true
	env := newTickEnv(t, []source.Item{done}, true, true)
	repoDir := env.eng.Config.Sources[0].Cwd
	env.eng.Config.Lease.Gate = config.LeaseGateOff
	env.eng.Git = func(context.Context, string) (string, error) { return "", nil }
	env.eng.GitBranch = func(context.Context, string) (string, error) { return "main", nil }
	var ffCalls [][2]string
	env.eng.GitFastForward = func(_ context.Context, dir, base string) error {
		ffCalls = append(ffCalls, [2]string{dir, base})
		return nil
	}
	if err := env.st.InsertClaim(ctx, store.Claim{
		Source:    "jira:acme",
		ID:        "PRJ-1",
		ClaimedAt: env.now.Add(-time.Hour),
		UpdatedAt: env.now.Add(-time.Hour),
		Machine:   "test-host",
		State:     store.Started,
	}); err != nil {
		t.Fatal(err)
	}

	if err := env.eng.Settle(ctx, nil); err != nil {
		t.Fatalf("Settle() error = %v", err)
	}
	if len(ffCalls) != 1 || ffCalls[0] != [2]string{repoDir, "main"} {
		t.Fatalf("GitFastForward calls = %v, want [[%s main]]", ffCalls, repoDir)
	}
}

type closerFunc func(ctx context.Context, tabID string) (string, error)

func (f closerFunc) CloseTab(ctx context.Context, tabID string) (string, error) {
	return f(ctx, tabID)
}
