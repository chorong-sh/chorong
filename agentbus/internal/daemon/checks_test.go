package daemon

import (
	"context"
	"fmt"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chorong-sh/chorong/agentbus/internal/adapter"
	"github.com/chorong-sh/chorong/agentbus/internal/adapter/fake"
	"github.com/chorong-sh/chorong/agentbus/internal/config"
	"github.com/chorong-sh/chorong/agentbus/internal/registry"
)

func TestServerDialogsBuiltinConfiguredAndMachineFilter(t *testing.T) {
	const (
		localPerm   = "herdr:local/s1/w1:p1"
		localIdle   = "herdr:local/s1/w1:p2"
		remoteCust  = "herdr:m2/s1/w2:p1"
		claudeRule  = "──────────────────────────────"
		idleScreen  = "Earlier text: Do you want to proceed?\n" + claudeRule + "\n❯ \n" + claudeRule + "\n"
		permScreen  = "⏺ Bash(ls)\nDo you want to proceed?\n❯ 1. Yes\n"
		trustScreen = "Do you trust the files in this folder? [y/N]\n"
	)
	ad := &fake.Adapter{
		AdapterName: "herdr",
		InventoryAgents: []adapter.Agent{
			{Handle: localPerm, PaneID: "w1:p1", Kind: "claude", Status: "blocked"},
			{Handle: localIdle, PaneID: "w1:p2", Kind: "claude", Status: "idle"},
			{Handle: remoteCust, PaneID: "w2:p1", Kind: "codex", Status: "idle"},
		},
		PaneHandles: map[string]string{"w1:p1": localPerm, "w1:p2": localIdle, "w2:p1": remoteCust},
		Reach:       map[string]adapter.State{localPerm: adapter.StateBlocked, localIdle: adapter.StateIdle, remoteCust: adapter.StateIdle},
		PaneScreens: map[string]string{
			localPerm:  permScreen,
			localIdle:  idleScreen,
			remoteCust: trustScreen,
		},
	}
	reg, err := registry.Open(t.TempDir(), []adapter.Adapter{ad}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reg.Register(t.Context(), []string{"HERDR_PANE_ID=w1:p1"}, "ops/perm", "testing"); err != nil {
		t.Fatal(err)
	}
	srv := &server{
		ctx:      t.Context(),
		reg:      reg,
		adapters: []adapter.Adapter{ad},
		live:     newLivePointer(&liveSnapshot{dialogRules: []config.DialogRule{{Name: "trust", Pattern: `Do you trust.*\? \[y/N\]`}}}),
	}

	resp := srv.dialogs(Request{Op: "dialogs"})
	if !resp.OK {
		t.Fatalf("dialogs failed: %s", resp.Error)
	}
	if len(resp.Dialogs) != 2 {
		t.Fatalf("Dialogs = %+v, want 2", resp.Dialogs)
	}
	if resp.Dialogs[0].Pane != "w1:p1" || resp.Dialogs[0].Name != "ops/perm" || resp.Dialogs[0].Machine != "local" || resp.Dialogs[0].Rule != "permission prompt" {
		t.Fatalf("Dialogs[0] = %+v", resp.Dialogs[0])
	}
	if resp.Dialogs[1].Pane != "w2:p1" || resp.Dialogs[1].Name != "" || resp.Dialogs[1].Machine != "m2" || resp.Dialogs[1].Rule != "trust" {
		t.Fatalf("Dialogs[1] = %+v", resp.Dialogs[1])
	}
	if resp.DialogsResult == nil || resp.DialogsResult.AgentsRead != 3 || resp.DialogsResult.Partial || len(resp.DialogsResult.Unread) != 0 {
		t.Fatalf("DialogsResult = %+v, want AgentsRead=3 Partial=false Unread=empty", resp.DialogsResult)
	}

	m2 := srv.dialogs(Request{Op: "dialogs", Machine: "m2"})
	if !m2.OK || len(m2.Dialogs) != 1 || m2.Dialogs[0].Pane != "w2:p1" {
		t.Fatalf("Machine=m2 = %+v", m2)
	}
	if m2.DialogsResult == nil || m2.DialogsResult.AgentsRead != 1 {
		t.Fatalf("Machine=m2 DialogsResult = %+v, want AgentsRead=1", m2.DialogsResult)
	}
}

func TestServerDialogsConcurrentBoundedPool(t *testing.T) {
	t.Parallel()
	const (
		numAgents = 50
		parallel  = 25
	)
	agents := make([]adapter.Agent, 0, numAgents)
	for i := range numAgents {
		pane := fmt.Sprintf("w1:p%02d", i)
		handle := "herdr:local/s1/" + pane
		agents = append(agents, adapter.Agent{
			Handle: handle,
			PaneID: pane,
			Kind:   "claude",
			Status: "idle",
		})
	}
	var active, peak atomic.Int32
	ad := &fake.Adapter{
		AdapterName:     "herdr",
		InventoryAgents: agents,
		ReadScreenFunc: func(ctx context.Context, _ string) (string, error) {
			cur := active.Add(1)
			defer active.Add(-1)
			for {
				prev := peak.Load()
				if cur <= prev || peak.CompareAndSwap(prev, cur) {
					break
				}
			}
			timer := time.NewTimer(time.Second)
			defer timer.Stop()
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-timer.C:
				return "❯ \n", nil
			}
		},
	}
	reg, err := registry.Open(t.TempDir(), []adapter.Adapter{ad}, nil)
	if err != nil {
		t.Fatal(err)
	}
	srv := &server{
		ctx:      t.Context(),
		reg:      reg,
		adapters: []adapter.Adapter{ad},
		live: newLivePointer(&liveSnapshot{
			dialogsParallel:    parallel,
			dialogsReadTimeout: 3 * time.Second,
		}),
	}

	start := time.Now()
	resp := srv.dialogs(Request{Op: "dialogs", Timeout: "5s"})
	elapsed := time.Since(start)
	if !resp.OK {
		t.Fatalf("dialogs failed: %s", resp.Error)
	}
	if resp.DialogsResult == nil {
		t.Fatal("DialogsResult is nil")
	}
	if resp.DialogsResult.Partial {
		t.Fatalf("Partial = true, want false (elapsed %v)", elapsed)
	}
	if resp.DialogsResult.AgentsRead != numAgents {
		t.Fatalf("AgentsRead = %d, want %d", resp.DialogsResult.AgentsRead, numAgents)
	}
	if len(resp.DialogsResult.Unread) != 0 {
		t.Fatalf("Unread = %v, want empty", resp.DialogsResult.Unread)
	}
	if elapsed >= 5*time.Second {
		t.Fatalf("elapsed = %v, want < 5s", elapsed)
	}
	gotPeak := peak.Load()
	if gotPeak < 2 || gotPeak > parallel {
		t.Fatalf("peak concurrency = %d, want in [2, %d]", gotPeak, parallel)
	}
	if resp.DialogsResult.ScanMS <= 0 {
		t.Fatalf("ScanMS = %d, want > 0", resp.DialogsResult.ScanMS)
	}
}

func TestServerDialogsReadTimeoutUnreadAndOthersReported(t *testing.T) {
	t.Parallel()
	const (
		hungHandle   = "herdr:m2/s1/w1:p1"
		dialogHandle = "herdr:local/s1/w1:p2"
		idleHandle   = "herdr:local/s1/w1:p3"
		permScreen   = "⏺ Bash(ls)\nDo you want to proceed?\n❯ 1. Yes\n"
	)
	ad := &fake.Adapter{
		AdapterName: "herdr",
		InventoryAgents: []adapter.Agent{
			{Handle: hungHandle, PaneID: "w1:p1", Kind: "claude", Status: "working"},
			{Handle: dialogHandle, PaneID: "w1:p2", Kind: "claude", Status: "blocked"},
			{Handle: idleHandle, PaneID: "w1:p3", Kind: "claude", Status: "idle"},
		},
		ReadScreenFunc: func(ctx context.Context, handle string) (string, error) {
			if handle == hungHandle {
				<-ctx.Done()
				return "", ctx.Err()
			}
			if handle == dialogHandle {
				return permScreen, nil
			}
			return "❯ \n", nil
		},
	}
	reg, err := registry.Open(t.TempDir(), []adapter.Adapter{ad}, nil)
	if err != nil {
		t.Fatal(err)
	}
	srv := &server{
		ctx:      t.Context(),
		reg:      reg,
		adapters: []adapter.Adapter{ad},
		live: newLivePointer(&liveSnapshot{
			dialogsParallel:    4,
			dialogsReadTimeout: 80 * time.Millisecond,
		}),
	}

	resp := srv.dialogs(Request{Op: "dialogs", Timeout: "2s"})
	if !resp.OK {
		t.Fatalf("dialogs failed: %s", resp.Error)
	}
	if resp.DialogsResult == nil {
		t.Fatal("DialogsResult is nil")
	}
	if resp.DialogsResult.Partial {
		t.Fatalf("Partial = true, want false")
	}
	if !slices.Equal(resp.DialogsResult.Unread, []string{hungHandle}) {
		t.Fatalf("Unread = %v, want [%s]", resp.DialogsResult.Unread, hungHandle)
	}
	if resp.DialogsResult.AgentsRead != 2 {
		t.Fatalf("AgentsRead = %d, want 2", resp.DialogsResult.AgentsRead)
	}
	if len(resp.Dialogs) != 1 || resp.Dialogs[0].Handle != dialogHandle {
		t.Fatalf("Dialogs = %+v, want dialog on %s", resp.Dialogs, dialogHandle)
	}
}

func TestServerDialogsOverallTimeoutPartial(t *testing.T) {
	t.Parallel()
	const (
		fastDialog = "herdr:local/s1/w1:p1"
		slowPane   = "herdr:local/s1/w1:p2"
		permScreen = "⏺ Bash(ls)\nDo you want to proceed?\n❯ 1. Yes\n"
	)
	fastDone := make(chan struct{})
	ad := &fake.Adapter{
		AdapterName: "herdr",
		InventoryAgents: []adapter.Agent{
			{Handle: fastDialog, PaneID: "w1:p1", Kind: "claude", Status: "blocked"},
			{Handle: slowPane, PaneID: "w1:p2", Kind: "claude", Status: "working"},
		},
		ReadScreenFunc: func(ctx context.Context, handle string) (string, error) {
			if handle == fastDialog {
				defer close(fastDone)
				return permScreen, nil
			}
			<-fastDone
			<-ctx.Done()
			return "", ctx.Err()
		},
	}
	reg, err := registry.Open(t.TempDir(), []adapter.Adapter{ad}, nil)
	if err != nil {
		t.Fatal(err)
	}
	srv := &server{
		ctx:      t.Context(),
		reg:      reg,
		adapters: []adapter.Adapter{ad},
		live: newLivePointer(&liveSnapshot{
			dialogsParallel:    2,
			dialogsReadTimeout: 5 * time.Second,
		}),
	}

	resp := srv.dialogs(Request{Op: "dialogs", Timeout: "120ms"})
	if !resp.OK {
		t.Fatalf("dialogs failed: %s", resp.Error)
	}
	if resp.DialogsResult == nil || !resp.DialogsResult.Partial {
		t.Fatalf("DialogsResult = %+v, want Partial=true", resp.DialogsResult)
	}
	if resp.DialogsResult.AgentsRead != 1 {
		t.Fatalf("AgentsRead = %d, want 1", resp.DialogsResult.AgentsRead)
	}
	if len(resp.Dialogs) != 1 || resp.Dialogs[0].Handle != fastDialog {
		t.Fatalf("Dialogs = %+v, want partial result containing %s", resp.Dialogs, fastDialog)
	}
}

func TestServerDialogsSortedOrderUnderConcurrency(t *testing.T) {
	t.Parallel()
	const permScreen = "⏺ Bash(ls)\nDo you want to proceed?\n❯ 1. Yes\n"
	// Deliberately unsorted inventory with reverse completion delays so later
	// sorted entries finish first.
	agents := []adapter.Agent{
		{Handle: "herdr:m2/s1/w2:p2", PaneID: "w2:p2", Kind: "claude", Status: "blocked"},
		{Handle: "herdr:local/s1/w1:p2", PaneID: "w1:p2", Kind: "claude", Status: "blocked"},
		{Handle: "herdr:m2/s1/w1:p1", PaneID: "w1:p1", Kind: "claude", Status: "blocked"},
		{Handle: "herdr:local/s1/w1:p1", PaneID: "w1:p1", Kind: "claude", Status: "blocked"},
	}
	delays := map[string]time.Duration{
		"herdr:local/s1/w1:p1": 45 * time.Millisecond,
		"herdr:local/s1/w1:p2": 30 * time.Millisecond,
		"herdr:m2/s1/w1:p1":    15 * time.Millisecond,
		"herdr:m2/s1/w2:p2":    0,
	}
	ad := &fake.Adapter{
		AdapterName:     "herdr",
		InventoryAgents: agents,
		ReadScreenFunc: func(ctx context.Context, handle string) (string, error) {
			if d := delays[handle]; d > 0 {
				timer := time.NewTimer(d)
				defer timer.Stop()
				select {
				case <-ctx.Done():
					return "", ctx.Err()
				case <-timer.C:
				}
			}
			return permScreen, nil
		},
	}
	reg, err := registry.Open(t.TempDir(), []adapter.Adapter{ad}, nil)
	if err != nil {
		t.Fatal(err)
	}
	srv := &server{
		ctx:      t.Context(),
		reg:      reg,
		adapters: []adapter.Adapter{ad},
		live:     newLivePointer(&liveSnapshot{dialogsParallel: 4}),
	}

	resp := srv.dialogs(Request{Op: "dialogs"})
	if !resp.OK {
		t.Fatalf("dialogs failed: %s", resp.Error)
	}
	want := []string{
		"herdr:local/s1/w1:p1",
		"herdr:local/s1/w1:p2",
		"herdr:m2/s1/w1:p1",
		"herdr:m2/s1/w2:p2",
	}
	got := make([]string, len(resp.Dialogs))
	for i, d := range resp.Dialogs {
		got[i] = d.Handle
	}
	if !slices.Equal(got, want) {
		t.Fatalf("order = %v, want %v", got, want)
	}
}
