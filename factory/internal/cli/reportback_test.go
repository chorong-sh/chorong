package cli

import (
	"path/filepath"
	"strings"
	"testing"

	executor "github.com/jaeyeom/go-cmdexec"

	"github.com/chorong-sh/chorong/factory/internal/source/fake"
)

func TestStartReportBack(t *testing.T) {
	tests := []struct {
		name     string
		whoami   func(*executor.MockExecutor)
		want     string
		wantWarn string
	}{
		{
			name: "registered agentbus name",
			whoami: func(m *executor.MockExecutor) {
				m.ExpectCommandWithArgs("agentbus", "whoami").WillSucceed("pm/coord\n", 0).Once().Build()
			},
			want: `prompt   Do PRJ-1, then agentbus send pm/coord "<message>"…`,
		},
		{
			name: "no agentbus",
			whoami: func(m *executor.MockExecutor) {
				m.ExpectCommand("agentbus").WillError(&executor.ExecutableNotFoundError{Command: "agentbus"}).Once().Build()
			},
			want: `prompt   Do PRJ-1, then herdr agent prompt coord-pane "<message>"…`,
		},
		{
			name: "whoami fails warns and falls back",
			whoami: func(m *executor.MockExecutor) {
				m.ExpectCommandWithArgs("agentbus", "whoami").WillFail("no identity\n", 1).Once().Build()
			},
			want:     `prompt   Do PRJ-1, then herdr agent prompt coord-pane "<message>"…`,
			wantWarn: "caller agentbus name not read",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfgPath, cwd := writeStartConfig(t, "", "Do {id}, then {report_back}")
			dbPath := filepath.Join(t.TempDir(), "factory.db")
			seedStartItem(t, dbPath, "Fix it", true)
			useSources(t, map[string]*fake.Source{"acme": startFake()})
			mock := startMock(t, rankWorkspaces, emptyTabs, false, cwd)
			tc.whoami(mock)
			stdout, stderr, code := runCmd(t, "start", "PRJ-1", "--caller", "coord-pane", "--config", cfgPath, "--db", dbPath)
			if code != ExitOK {
				t.Fatalf("exit = %d, stderr = %q", code, stderr)
			}
			if tc.wantWarn == "" && stderr != "" {
				t.Fatalf("stderr = %q, want empty", stderr)
			}
			if tc.wantWarn != "" && !strings.Contains(stderr, tc.wantWarn) {
				t.Fatalf("stderr = %q, want %q", stderr, tc.wantWarn)
			}
			if !strings.Contains(stdout, tc.want+"\n") {
				t.Fatalf("stdout =\n%s\nwant line %q", stdout, tc.want)
			}
			if err := mock.AssertExpectationsMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestStartCallerBusConfigAndFlag(t *testing.T) {
	tests := []struct {
		name     string
		defaults string
		flag     string
		want     string
	}{
		{
			name:     "config caller_bus skips whoami without warning",
			defaults: "[defaults]\ncaller_bus = \"pm/coord\"\n",
			want:     `prompt   bus=pm/coord Do PRJ-1, then agentbus send pm/coord "<message>"…`,
		},
		{
			name:     "flag overrides config caller_bus",
			defaults: "[defaults]\ncaller_bus = \"from-config\"\n",
			flag:     "from-flag",
			want:     `prompt   bus=from-flag Do PRJ-1, then agentbus send from-flag "<message>"…`,
		},
		{
			name: "flag without config skips whoami",
			flag: "from-flag",
			want: `prompt   bus=from-flag Do PRJ-1, then agentbus send from-flag "<message>"…`,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			clearPaneID(t)
			cfgPath, cwd := writeStartConfig(t, tc.defaults, "bus={caller_bus} Do {id}, then {report_back}")
			dbPath := filepath.Join(t.TempDir(), "factory.db")
			seedStartItem(t, dbPath, "Fix it", true)
			useSources(t, map[string]*fake.Source{"acme": startFake()})
			// startMock fails any unexpected command (including agentbus whoami).
			mock := startMock(t, rankWorkspaces, emptyTabs, false, cwd)
			args := []string{"start", "PRJ-1", "--config", cfgPath, "--db", dbPath}
			if tc.flag != "" {
				args = append(args, "--caller-bus", tc.flag)
			}
			stdout, stderr, code := runCmd(t, args...)
			if code != ExitOK || stderr != "" {
				t.Fatalf("exit = %d, stderr = %q, stdout = %s", code, stderr, stdout)
			}
			if !strings.Contains(stdout, tc.want+"\n") {
				t.Fatalf("stdout =\n%s\nwant line %q", stdout, tc.want)
			}
			for _, call := range mock.Executions() {
				if call.Command == "agentbus" {
					t.Fatalf("ran agentbus %v when caller_bus was set", call.Args)
				}
			}
			if err := mock.AssertExpectationsMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestTickCallerBusConfigAndFlag(t *testing.T) {
	tests := []struct {
		name     string
		defaults string
		flag     string
		whoami   func(*executor.MockExecutor)
		want     string
	}{
		{
			name:     "config caller_bus skips whoami without warning",
			defaults: "[defaults]\ncaller_bus = \"pm/coord\"\n",
			want:     `prompt   Do PRJ-1, then agentbus send pm/coord "<message>"…`,
		},
		{
			name:     "flag overrides config caller_bus",
			defaults: "[defaults]\ncaller_bus = \"from-config\"\n",
			flag:     "from-flag",
			want:     `prompt   Do PRJ-1, then agentbus send from-flag "<message>"…`,
		},
		{
			name: "unset keeps whoami behavior",
			whoami: func(m *executor.MockExecutor) {
				m.ExpectCommandWithArgs("agentbus", "whoami").WillSucceed("from-whoami\n", 0).Once().Build()
			},
			want: `prompt   Do PRJ-1, then agentbus send from-whoami "<message>"…`,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			clearPaneID(t)
			cfgPath, cwd := writeStartConfig(t, tc.defaults, "Do {id}, then {report_back}")
			dbPath := filepath.Join(t.TempDir(), "factory.db")
			useSources(t, map[string]*fake.Source{"acme": startFake()})
			mock := tickMock(t, emptyTabs, false, cwd)
			if tc.whoami != nil {
				tc.whoami(mock)
			}
			args := []string{"tick", "--config", cfgPath, "--db", dbPath}
			if tc.flag != "" {
				args = append(args, "--caller-bus", tc.flag)
			}
			stdout, stderr, code := runCmd(t, args...)
			if code != ExitOK || stderr != "" {
				t.Fatalf("exit = %d, stderr = %q, stdout = %s", code, stderr, stdout)
			}
			if !strings.Contains(stdout, tc.want+"\n") {
				t.Fatalf("stdout =\n%s\nwant line %q", stdout, tc.want)
			}
			if tc.whoami == nil {
				for _, call := range mock.Executions() {
					if call.Command == "agentbus" {
						t.Fatalf("ran agentbus %v when caller_bus was set", call.Args)
					}
				}
			}
			if err := mock.AssertExpectationsMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestEmptyCallerBusFlag(t *testing.T) {
	cfgPath, _ := writeStartConfig(t, "", "Do {id}, then {report_back}")
	tests := []struct {
		name string
		args []string
		want string
	}{
		{name: "start empty", args: []string{"start", "PRJ-1", "--caller-bus", "", "--config", cfgPath}, want: "start: expected a non-empty caller-bus, found empty"},
		{name: "start spaces", args: []string{"start", "PRJ-1", "--caller-bus", "   ", "--config", cfgPath}, want: "start: expected a non-empty caller-bus, found empty"},
		{name: "tick empty", args: []string{"tick", "--caller-bus", "", "--config", cfgPath}, want: "tick: expected a non-empty caller-bus, found empty"},
		{name: "tick spaces", args: []string{"tick", "--caller-bus", " \t ", "--config", cfgPath}, want: "tick: expected a non-empty caller-bus, found empty"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			stdout, stderr, code := runCmd(t, tc.args...)
			if code != ExitUsage || stdout != "" || strings.HasPrefix(stderr, "factory:") || !strings.Contains(stderr, tc.want) {
				t.Fatalf("exit = %d, stdout = %q, stderr = %q", code, stdout, stderr)
			}
		})
	}
}

func TestEmptyCallerBusConfigRejected(t *testing.T) {
	for _, tc := range []struct {
		name  string
		value string
		cmd   []string
	}{
		{name: "start empty", value: `""`, cmd: []string{"start", "PRJ-1"}},
		{name: "tick whitespace", value: `"   "`, cmd: []string{"tick"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfgPath, _ := writeStartConfig(t, "[defaults]\ncaller_bus = "+tc.value+"\n", "Do {id}, then {report_back}")
			args := append(tc.cmd, "--config", cfgPath)
			stdout, stderr, code := runCmd(t, args...)
			if code != ExitError || stdout != "" || !strings.Contains(stderr, `defaults field "caller_bus"`) {
				t.Fatalf("exit = %d, stdout = %q, stderr = %q", code, stdout, stderr)
			}
		})
	}
}

func TestStartNoCallerBusPlaceholderSkipsWhoami(t *testing.T) {
	cfgPath, cwd := writeStartConfig(t, "", "Do {id} for {caller}")
	dbPath := filepath.Join(t.TempDir(), "factory.db")
	seedStartItem(t, dbPath, "Fix it", true)
	useSources(t, map[string]*fake.Source{"acme": startFake()})
	mock := startMock(t, rankWorkspaces, emptyTabs, false, cwd)
	if _, stderr, code := runCmd(t, "start", "PRJ-1", "--caller", "c", "--config", cfgPath, "--db", dbPath); code != ExitOK {
		t.Fatalf("exit = %d, stderr = %q", code, stderr)
	}
	for _, call := range mock.Executions() {
		if call.Command == "agentbus" {
			t.Fatalf("ran agentbus %v without {caller_bus} or {report_back}", call.Args)
		}
	}
}

func TestStartLaneCallerBusFlagOverridesConfig(t *testing.T) {
	clearPaneID(t)
	linux := t.TempDir()
	lanes := `[defaults]
caller_bus = "from-config"

[[lane]]
name = "linux"
checkout = ` + `"` + linux + `"` + `
max_workers = 2

[lanes]
default = ["linux"]
`
	cfgPath, _ := writeStartConfig(t, lanes, "Do {id}, then {report_back}")
	dbPath := filepath.Join(t.TempDir(), "factory.db")
	seedStartItem(t, dbPath, "Fix it", true)
	useSources(t, map[string]*fake.Source{"acme": startFake()})
	mock := laneMock(t)
	expectSnapshot(mock)
	expectLinuxLane(mock, linux)
	stdout, stderr, code := runCmd(t, "start", "PRJ-1", "--caller-bus", "from-flag", "--config", cfgPath, "--db", dbPath)
	if code != ExitOK || stderr != "" {
		t.Fatalf("exit = %d, stderr = %q, stdout = %s", code, stderr, stdout)
	}
	want := `prompt   Do PRJ-1, then agentbus send from-flag "<message>"…`
	if !strings.Contains(stdout, want+"\n") {
		t.Fatalf("stdout =\n%s\nwant line %q", stdout, want)
	}
	for _, call := range mock.Executions() {
		if call.Command == "agentbus" {
			t.Fatalf("ran agentbus %v when --caller-bus was set", call.Args)
		}
	}
	if err := mock.AssertExpectationsMet(); err != nil {
		t.Fatal(err)
	}
}
