package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/chorong-sh/chorong/pkg/notify"
	pkgservice "github.com/chorong-sh/chorong/pkg/service"
)

func TestParse(t *testing.T) {
	got, err := Parse(`# saved herdr machines to search and deliver to
machines = ["linux2", "m3"]  # labels or ids
remote_timeout = "3s"
`)
	if err != nil {
		t.Fatal(err)
	}
	want := Config{Machines: []string{"linux2", "m3"}, RemoteTimeout: 3 * time.Second}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Parse = %+v, want %+v", got, want)
	}
}

func TestParseHub(t *testing.T) {
	got, err := Parse(`hub = "me@hub"   # ssh target that runs agentbus
machine = "linux2"
hub_socket = "/run/user/1000/agentbus/hub.sock"  # on the hub
`)
	if err != nil {
		t.Fatal(err)
	}
	if got.Hub != "me@hub" || got.Machine != "linux2" || got.HubSocket != "/run/user/1000/agentbus/hub.sock" {
		t.Fatalf("Parse = %+v", got)
	}
}

func TestParseIdentityAgent(t *testing.T) {
	got, err := Parse("ssh_identity_agent = \"~/.ssh/agent.sock\"\n")
	if err != nil || got.SSHIdentityAgent != "~/.ssh/agent.sock" {
		t.Fatalf("Parse tilde = %q, %v", got.SSHIdentityAgent, err)
	}
	got, err = Parse("ssh_identity_agent = \"/Users/me/.ssh/agent.sock\"\n")
	if err != nil || got.SSHIdentityAgent != "/Users/me/.ssh/agent.sock" {
		t.Fatalf("Parse absolute = %q, %v", got.SSHIdentityAgent, err)
	}
}

func TestParseSSHAgentSocket(t *testing.T) {
	got, err := Parse("ssh_agent_socket = \"~/.ssh/agent.sock\"\n")
	if err != nil || got.SSHAgentSocket != "~/.ssh/agent.sock" {
		t.Fatalf("Parse tilde = %q, %v", got.SSHAgentSocket, err)
	}
	got, err = Parse("ssh_agent_socket = \"/run/user/1000/gnupg/S.gpg-agent.ssh\"\n")
	if err != nil || got.SSHAgentSocket != "/run/user/1000/gnupg/S.gpg-agent.ssh" {
		t.Fatalf("Parse absolute = %q, %v", got.SSHAgentSocket, err)
	}
	if _, err := Parse("ssh_agent_socket = \"rel/agent.sock\"\n"); err == nil {
		t.Fatal("relative ssh_agent_socket was accepted")
	}
}

func TestParseHerdrPath(t *testing.T) {
	got, err := Parse("herdr_path = \"~/.local/bin/herdr\"\n")
	if err != nil || got.HerdrPath != "~/.local/bin/herdr" {
		t.Fatalf("Parse tilde = %q, %v", got.HerdrPath, err)
	}
	got, err = Parse("herdr_path = \"/opt/herdr\"\n")
	if err != nil || got.HerdrPath != "/opt/herdr" {
		t.Fatalf("Parse absolute = %q, %v", got.HerdrPath, err)
	}
	if _, err := Parse("herdr_path = \"herdr\"\n"); err == nil {
		t.Fatal("relative herdr_path was accepted")
	}
}

func TestLoadExpandsHerdrPath(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".config", "agentbus")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte("herdr_path = \"~/.local/bin/herdr\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := Load([]string{"HOME=" + home})
	want := filepath.Join(home, ".local", "bin", "herdr")
	if err != nil || got.HerdrPath != want {
		t.Fatalf("Load = %q, %v; want %q", got.HerdrPath, err, want)
	}
}

func TestParseAndLoadJobsPolicy(t *testing.T) {
	if _, err := Parse("jobs_policy = \"policy.json\"\n"); err == nil {
		t.Fatal("relative jobs_policy was accepted")
	}
	home := t.TempDir()
	dir := filepath.Join(home, ".config", "agentbus")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte("jobs_policy = \"~/private/jobs-policy.json\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := Load([]string{"HOME=" + home})
	want := filepath.Join(home, "private", "jobs-policy.json")
	if err != nil || got.JobsPolicy != want {
		t.Fatalf("Load = %q, %v; want %q", got.JobsPolicy, err, want)
	}
}

func TestParseLeaseCheckouts(t *testing.T) {
	got, err := Parse(`lease_checkouts = ["/home/u/src/repo", "/home/u/src/other/"]  # guarded
`)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"/home/u/src/repo", "/home/u/src/other"}
	if !reflect.DeepEqual(got.LeaseCheckouts, want) {
		t.Fatalf("LeaseCheckouts = %q, want %q", got.LeaseCheckouts, want)
	}
}

func TestParseLeaseIgnoreProcs(t *testing.T) {
	got, err := Parse(`lease_ignore_procs = ["zsh", "claude", "tmux"]  # adopt ignores these
`)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"zsh", "claude", "tmux"}; !reflect.DeepEqual(got.LeaseIgnoreProcs, want) {
		t.Fatalf("LeaseIgnoreProcs = %q, want %q", got.LeaseIgnoreProcs, want)
	}
	if got, err := Parse("lease_ignore_procs = []\n"); err != nil || got.LeaseIgnoreProcs == nil || len(got.LeaseIgnoreProcs) != 0 {
		t.Fatalf("empty list = %#v, %v", got.LeaseIgnoreProcs, err)
	}
	if got, _ := Parse(""); got.LeaseIgnoreProcs != nil {
		t.Fatalf("unset = %#v, want nil (the default)", got.LeaseIgnoreProcs)
	}
}

func TestParseLeaseTimers(t *testing.T) {
	got, err := Parse(`lease_check_interval = "1m"   # how often
lease_checkin_repeat = "10m"
lease_idle_grace = "3m"
`)
	if err != nil {
		t.Fatal(err)
	}
	if got.LeaseCheckInterval != time.Minute || got.LeaseCheckinRepeat != 10*time.Minute || got.LeaseIdleGrace != 3*time.Minute {
		t.Fatalf("Parse = %+v", got)
	}
}

func TestParseScrolledPane(t *testing.T) {
	for _, tt := range []struct {
		in   string
		hold bool
		warn bool
	}{
		{"", false, false},
		{"scrolled_pane = \"unfocused\"  # the default\n", false, false},
		{"scrolled_pane = \"hold\"\n", true, false},
		{"scrolled_pane = \"focused\"\n", false, true},
		{"scrolled_pane = \"HOLD\"\n", false, true},
		{"scrolled_pane = hold\n", false, true},
	} {
		got, err := Parse(tt.in)
		if err != nil {
			t.Fatalf("Parse(%q) = %v; an invalid scrolled_pane must not fail the load", tt.in, err)
		}
		if hold := got.HoldScrolledPanes(); hold != tt.hold {
			t.Errorf("Parse(%q).HoldScrolledPanes() = %v, want %v", tt.in, hold, tt.hold)
		}
		if tt.warn != (len(got.Warnings) == 1) {
			t.Errorf("Parse(%q) warnings = %q, want warning %v", tt.in, got.Warnings, tt.warn)
		}
		if tt.warn && (!strings.Contains(got.Warnings[0], "scrolled_pane") || !strings.Contains(got.Warnings[0], `"unfocused"`)) {
			t.Errorf("Parse(%q) warning = %q, want it to name the key and the fallback", tt.in, got.Warnings[0])
		}
	}
}

func TestParseLeaseTakeover(t *testing.T) {
	for _, tt := range []struct {
		in, want string
		warn     bool
	}{
		{"", "log", false},
		{"lease_takeover = \"log\"  # stage one\n", "log", false},
		{"lease_takeover = \"on\"\n", "on", false},
		{"lease_takeover = \"maybe\"\n", "log", true},
		{"lease_takeover = \"ON\"\n", "log", true},
		{"lease_takeover = on\n", "log", true},
	} {
		got, err := Parse(tt.in)
		if err != nil {
			t.Fatalf("Parse(%q) = %v; an invalid lease_takeover must not fail the load", tt.in, err)
		}
		if mode := got.TakeoverMode(); mode != tt.want {
			t.Errorf("Parse(%q).TakeoverMode() = %q, want %q", tt.in, mode, tt.want)
		}
		if tt.warn != (len(got.Warnings) == 1) {
			t.Errorf("Parse(%q) warnings = %q, want warning %v", tt.in, got.Warnings, tt.warn)
		}
		if tt.warn && (!strings.Contains(got.Warnings[0], "lease_takeover") || !strings.Contains(got.Warnings[0], `"log"`)) {
			t.Errorf("Parse(%q) warning = %q, want it to name the key and the fallback", tt.in, got.Warnings[0])
		}
	}
	got, _ := Parse("lease_takeover = \"maybe\"\n")
	if !strings.Contains(got.Warnings[0], "maybe") {
		t.Errorf("warning = %q, want it to name the value", got.Warnings[0])
	}
}

func TestParseLeaseNotify(t *testing.T) {
	got, err := Parse("lease_notify = [\"ops/coord\", \"ops/watcher\"]  # alert these\nlease_notify_repeat = \"30m\"\n")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"ops/coord", "ops/watcher"}; !reflect.DeepEqual(got.LeaseNotify, want) {
		t.Fatalf("LeaseNotify = %q, want %q", got.LeaseNotify, want)
	}
	if got.LeaseNotifyRepeat != 30*time.Minute {
		t.Fatalf("LeaseNotifyRepeat = %v, want 30m", got.LeaseNotifyRepeat)
	}
	empty, err := Parse("lease_notify = []\n")
	if err != nil || len(empty.LeaseNotify) != 0 {
		t.Fatalf("empty lease_notify = %+v, %v", empty.LeaseNotify, err)
	}
	if _, err := Parse("lease_notify = \"ops/coord\"\n"); err == nil || !strings.Contains(err.Error(), "lease_notify must be a list") {
		t.Fatalf("not a list: %v", err)
	}
	if _, err := Parse("lease_notify_repeat = \"0s\"\n"); err == nil || !strings.Contains(err.Error(), "lease_notify_repeat must be a positive duration") {
		t.Fatalf("zero repeat: %v", err)
	}
}

func TestParseEmpty(t *testing.T) {
	got, err := Parse("\n# nothing\n")
	if err != nil || !reflect.DeepEqual(got, Config{}) {
		t.Fatalf("Parse = %+v, %v", got, err)
	}
	got, err = Parse("machines = []\n")
	if err != nil || len(got.Machines) != 0 {
		t.Fatalf("Parse empty list = %+v, %v", got, err)
	}
}

func TestParseHibernateExempt(t *testing.T) {
	got, err := Parse(`hibernate_exempt = ["ops/*", "herdr:local/s1/w1:p1"]  # never hibernate these
`)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"ops/*", "herdr:local/s1/w1:p1"}; !reflect.DeepEqual(got.HibernateExempt, want) {
		t.Fatalf("HibernateExempt = %q, want %q", got.HibernateExempt, want)
	}
	if _, err := Parse("hibernate_exempt = \"ops\"\n"); err == nil || !strings.Contains(err.Error(), "hibernate_exempt must be a list") {
		t.Fatalf("not a list: %v", err)
	}
}

func TestParseGoneAfter(t *testing.T) {
	got, err := Parse("gone_after = \"2h\"\n")
	if err != nil || got.GoneAfter == nil || *got.GoneAfter != 2*time.Hour {
		t.Fatalf("Parse = %+v, %v", got, err)
	}
	zero, err := Parse("gone_after = \"0s\"\n")
	if err != nil || zero.GoneAfter == nil || *zero.GoneAfter != 0 {
		t.Fatalf("zero = %+v, %v", zero, err)
	}
	unset, err := Parse("machines = [\"linux2\"]\n")
	if err != nil || unset.GoneAfter != nil {
		t.Fatalf("unset = %+v, %v", unset, err)
	}
	if _, err := Parse("gone_after = \"-1s\"\n"); err == nil || !strings.Contains(err.Error(), `gone_after must be a duration of at least 0s, such as "1h"`) {
		t.Fatalf("negative: %v", err)
	}
}

func TestParseDialogRelayAfter(t *testing.T) {
	got, err := Parse("dialog_relay_after = \"5m\"\n")
	if err != nil || got.DialogRelayAfter == nil || *got.DialogRelayAfter != 5*time.Minute {
		t.Fatalf("Parse = %+v, %v", got, err)
	}
	off, err := Parse("dialog_relay_after = \"0s\"\n")
	if err != nil || off.DialogRelayAfter == nil || *off.DialogRelayAfter != 0 {
		t.Fatalf("zero = %+v, %v", off, err)
	}
	unset, err := Parse("machines = [\"linux2\"]\n")
	if err != nil || unset.DialogRelayAfter != nil {
		t.Fatalf("unset = %+v, %v", unset, err)
	}
	if _, err := Parse("dialog_relay_after = \"-1s\"\n"); err == nil || !strings.Contains(err.Error(), `dialog_relay_after must be a duration of at least 0s`) {
		t.Fatalf("negative: %v", err)
	}
	if _, err := Parse("dialog_relay_after = \"soon\"\n"); err == nil || !strings.Contains(err.Error(), `dialog_relay_after must be a duration of at least 0s, such as "2m"`) {
		t.Fatalf("garbage: %v", err)
	}
}

func TestParseHoldNoticeAfter(t *testing.T) {
	got, err := Parse("hold_notice_after = \"10m\"\n")
	if err != nil || got.HoldNoticeAfter == nil || *got.HoldNoticeAfter != 10*time.Minute {
		t.Fatalf("Parse = %+v, %v", got, err)
	}
	disabled, err := Parse("hold_notice_after = \"0s\"\n")
	if err != nil || disabled.HoldNoticeAfter == nil || *disabled.HoldNoticeAfter != 0 {
		t.Fatalf("zero = %+v, %v", disabled, err)
	}
	unset, err := Parse("machines = [\"linux2\"]\n")
	if err != nil || unset.HoldNoticeAfter != nil {
		t.Fatalf("unset = %+v, %v", unset, err)
	}
	if _, err := Parse("hold_notice_after = \"-1s\"\n"); err == nil || !strings.Contains(err.Error(), `hold_notice_after must be a duration of at least 0s`) {
		t.Fatalf("negative: %v", err)
	}
	if _, err := Parse("hold_notice_after = \"soon\"\n"); err == nil || !strings.Contains(err.Error(), `hold_notice_after must be a duration of at least 0s, such as "10m"`) {
		t.Fatalf("garbage: %v", err)
	}
}

func TestParseDeliveryVerifyAndPlaceholderKeys(t *testing.T) {
	got, err := Parse("verify_delivery_within = \"45s\"\nstale_composer_after = \"15m\"\nauth_error_patterns = [\"Login expired\"]\ncomposer_placeholders = [\"Once fixed, resend your message\"]\n")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if got.VerifyDeliveryWithin == nil || *got.VerifyDeliveryWithin != 45*time.Second {
		t.Fatalf("VerifyDeliveryWithin = %v", got.VerifyDeliveryWithin)
	}
	if got.StaleComposerAfter == nil || *got.StaleComposerAfter != 15*time.Minute {
		t.Fatalf("StaleComposerAfter = %v", got.StaleComposerAfter)
	}
	if len(got.AuthErrorPatterns) != 1 || got.AuthErrorPatterns[0] != "Login expired" {
		t.Fatalf("AuthErrorPatterns = %v", got.AuthErrorPatterns)
	}
	if len(got.ComposerPlaceholders) != 1 || got.ComposerPlaceholders[0] != "Once fixed, resend your message" {
		t.Fatalf("ComposerPlaceholders = %v", got.ComposerPlaceholders)
	}
	zero, err := Parse("verify_delivery_within = \"0s\"\nstale_composer_after = \"0s\"\n")
	if err != nil {
		t.Fatalf("Parse zero: %v", err)
	}
	if zero.VerifyDeliveryWithin == nil || *zero.VerifyDeliveryWithin != 0 {
		t.Fatalf("zero VerifyDeliveryWithin = %v", zero.VerifyDeliveryWithin)
	}
	if zero.StaleComposerAfter == nil || *zero.StaleComposerAfter != 0 {
		t.Fatalf("zero StaleComposerAfter = %v", zero.StaleComposerAfter)
	}
}

func TestParseWakeTimeout(t *testing.T) {
	got, err := Parse("wake_timeout = \"90s\"  # slow machine\n")
	if err != nil || got.WakeTimeout != 90*time.Second {
		t.Fatalf("Parse = %+v, %v", got, err)
	}
	if _, err := Parse("wake_timeout = \"0s\"\n"); err == nil || !strings.Contains(err.Error(), "wake_timeout must be a positive duration") {
		t.Fatalf("zero: %v", err)
	}
}

func TestParseWakeModel(t *testing.T) {
	got, err := Parse("wake_model = \"sonnet\"  # cheaper\n")
	if err != nil || got.WakeModel != "sonnet" {
		t.Fatalf("Parse = %+v, %v", got, err)
	}
	for _, bad := range []string{
		"wake_model = \"\"\n",
		"wake_model = \"-bad\"\n",
		"wake_model = \"--dangerously-skip-permissions\"\n",
		"wake_model = sonnet\n",
	} {
		if _, err := Parse(bad); err == nil {
			t.Fatalf("Parse(%q) succeeded, want error", bad)
		}
	}
}

func TestParseWakeModelByNameInlineAndSection(t *testing.T) {
	got, err := Parse(`wake_model = "sonnet"
wake_model_by_name = {"ops/*" = "keep", "routine/*" = "haiku"} # order kept
`)
	if err != nil {
		t.Fatal(err)
	}
	want := []WakeModelRule{
		{Pattern: "ops/*", Model: "keep"},
		{Pattern: "routine/*", Model: "haiku"},
	}
	if got.WakeModel != "sonnet" || !reflect.DeepEqual(got.WakeModelByName, want) {
		t.Fatalf("got = %+v, want %+v", got, want)
	}

	gotSec, err := Parse(`wake_model = "sonnet"
[wake_model_by_name]
"ops/*" = "keep"
routine = "haiku"
`)
	if err != nil {
		t.Fatal(err)
	}
	wantSec := []WakeModelRule{
		{Pattern: "ops/*", Model: "keep"},
		{Pattern: "routine", Model: "haiku"},
	}
	if !reflect.DeepEqual(gotSec.WakeModelByName, wantSec) {
		t.Fatalf("gotSec = %+v, want %+v", gotSec.WakeModelByName, wantSec)
	}

	for _, bad := range []string{
		`wake_model_by_name = {"ops/*" = ""}`,
		`wake_model_by_name = {"ops/*" = "-bad"}`,
		`wake_model_by_name = {"" = "sonnet"}`,
		`wake_model_by_name = ["ops/*"]`,
		"[wake_model_by_name]\n\"ops/*\" = \"-bad\"\n",
		"[other]\na = \"b\"\n",
	} {
		if _, err := Parse(bad); err == nil {
			t.Fatalf("Parse(%q) succeeded, want error", bad)
		}
	}
}

func TestParseRestartLaunchAndPrompt(t *testing.T) {
	got, err := Parse(`restart_launch = { "team-a/*" = ["--settings", "~/.config/agents/team-a.json"], "x/y" = ["--permission-mode", "plan"] } # comment
restart_prompt = "read handoff, then register <name>"
`)
	if err != nil {
		t.Fatal(err)
	}
	want := []RestartLaunchRule{
		{Pattern: "team-a/*", Flags: []string{"--settings", "~/.config/agents/team-a.json"}},
		{Pattern: "x/y", Flags: []string{"--permission-mode", "plan"}},
	}
	if !reflect.DeepEqual(got.RestartLaunch, want) {
		t.Fatalf("RestartLaunch = %+v, want %+v", got.RestartLaunch, want)
	}
	if got.RestartPrompt != "read handoff, then register <name>" {
		t.Fatalf("RestartPrompt = %q", got.RestartPrompt)
	}

	gotSec, err := Parse(`[restart_launch]
"team-a/*" = ["--settings", "~/.config/agents/team-a.json"]
bot = []
`)
	if err != nil {
		t.Fatal(err)
	}
	wantSec := []RestartLaunchRule{
		{Pattern: "team-a/*", Flags: []string{"--settings", "~/.config/agents/team-a.json"}},
		{Pattern: "bot", Flags: []string{}},
	}
	if !reflect.DeepEqual(gotSec.RestartLaunch, wantSec) {
		t.Fatalf("gotSec.RestartLaunch = %+v, want %+v", gotSec.RestartLaunch, wantSec)
	}

	for _, bad := range []string{
		`restart_launch = ["--settings"]`,
		`restart_launch = { "" = ["--a"] }`,
		`restart_launch = { "a/*" = "--a" }`,
		`restart_launch = { "a/*" = [""] }`,
		"restart_launch = {}\n[restart_launch]\na = [\"--x\"]\n",
		`restart_prompt = ""`,
		`restart_prompt = "   "`,
		`restart_prompt = unquoted`,
	} {
		if _, err := Parse(bad); err == nil {
			t.Fatalf("Parse(%q) succeeded, want error", bad)
		}
	}
}

func TestParseListLivenessMaxAge(t *testing.T) {
	got, err := Parse("list_liveness_max_age = \"30s\"\n")
	if err != nil || got.ListLivenessMaxAge != 30*time.Second {
		t.Fatalf("Parse = %+v, %v", got, err)
	}
	if _, err := Parse("list_liveness_max_age = \"soon\"\n"); err == nil || !strings.Contains(err.Error(), "list_liveness_max_age must be a positive duration, such as \"15s\"") {
		t.Fatalf("bad value: %v", err)
	}
}

const gib = 1 << 30

func TestParseHibernatePolicy(t *testing.T) {
	got, err := Parse(`hibernate_policy = "dry-run"  # only log
hibernate_below = "1.5GiB"
hibernate_target = "3 GiB"
hibernate_min_idle = "45m"
hibernate_interval = "30s"
`)
	if err != nil {
		t.Fatal(err)
	}
	want := Policy{Mode: "dry-run", Below: 3 * gib / 2, Target: 3 * gib, MinIdle: 45 * time.Minute, Interval: 30 * time.Second}
	if p := got.Policy(); p != want || len(got.Warnings) != 0 {
		t.Fatalf("Policy() = %+v, warnings %q; want %+v", p, got.Warnings, want)
	}
}

func TestPolicyDefaults(t *testing.T) {
	got, err := Parse("")
	if err != nil {
		t.Fatal(err)
	}
	if p := got.Policy(); p != (Policy{Mode: "off", MinIdle: 30 * time.Minute, Interval: time.Minute}) {
		t.Fatalf("no keys: Policy() = %+v", p)
	}
	got, err = Parse("hibernate_policy = \"on\"\nhibernate_below = \"512MiB\"\n")
	if err != nil {
		t.Fatal(err)
	}
	if p := got.Policy(); p.Mode != "on" || p.Below != 512<<20 || p.Target != 512<<20 {
		t.Fatalf("no target: Policy() = %+v, want the target at hibernate_below", p)
	}
}

func TestPolicyIsOffWhenMisconfigured(t *testing.T) {
	for _, in := range []string{
		"hibernate_policy = \"yes\"\nhibernate_below = \"1GiB\"\n",
		"hibernate_policy = \"on\"\n",
	} {
		got, err := Parse(in)
		if err != nil {
			t.Fatal(err)
		}
		if p := got.Policy(); p.Mode != "off" || len(got.Warnings) != 1 {
			t.Errorf("Parse(%q): Policy() = %+v, warnings %q; want off with a warning", in, p, got.Warnings)
		}
	}
}

func TestParseSize(t *testing.T) {
	for _, tt := range []struct {
		in   string
		want int64
	}{
		{"1.5GiB", 3 * gib / 2},
		{"3GiB", 3 * gib},
		{"512 MiB", 512 << 20},
		{"64KiB", 64 << 10},
		{"1TiB", 1 << 40},
		{"2048", 2048},
		{"100B", 100},
		{"1gib", gib},
	} {
		if got, err := parseSize(tt.in); err != nil || got != tt.want {
			t.Errorf("parseSize(%q) = %d, %v; want %d", tt.in, got, err, tt.want)
		}
	}
	for _, in := range []string{"", "GiB", "1.5", "-1GiB", "0GiB", "1GB", "1.5.2GiB", "lots"} {
		if got, err := parseSize(in); err == nil {
			t.Errorf("parseSize(%q) = %d, want an error", in, got)
		}
	}
}

func TestParseErrors(t *testing.T) {
	for _, tt := range []struct{ in, want string }{
		{"colour = \"red\"\n", "line 1: unknown key colour"},
		{"machines = linux2\n", "line 1: machines must be a list of strings"},
		{"machines = [\"local\"]\n", "line 1: machines must not list local"},
		{"machines = [\"\"]\n", "line 1: machines must be a list of strings"},
		{"\nremote_timeout = \"soon\"\n", "line 2: remote_timeout must be a positive duration"},
		{"remote_timeout = 5\n", "line 1: remote_timeout must be a positive duration"},
		{"machines\n", "line 1: want key = value"},
		{"hub = \"\"\n", "line 1: hub must be a non-empty string"},
		{"hub = \"-oProxyCommand=x\"\n", "line 1: hub must not start with -"},
		{"machine = \"local\"\n", "line 1: machine must name this machine, not local"},
		{"machine = \"a/b\"\n", "line 1: machine must not contain /"},
		{"hub_socket = \"\"\n", "line 1: hub_socket must be a non-empty string"},
		{"hub_socket = \"run/hub.sock\"\n", "line 1: hub_socket must be an absolute path"},
		{"hub_socket = \"/run/a:b.sock\"\n", "line 1: hub_socket must not contain a colon"},
		{"ssh_identity_agent = \"rel/agent.sock\"\n", "ssh_identity_agent must be an absolute path"},
		{"ssh_identity_agent = \"~\"\n", "ssh_identity_agent must be an absolute path"},
		{"ssh_identity_agent = \"\"\n", "ssh_identity_agent must be a non-empty string"},
		{"lease_check_interval = \"0s\"\n", "line 1: lease_check_interval must be a positive duration"},
		{"lease_checkin_repeat = \"often\"\n", "line 1: lease_checkin_repeat must be a positive duration"},
		{"lease_idle_grace = 5\n", "line 1: lease_idle_grace must be a positive duration"},
		{"lease_checkouts = \"/a\"\n", "line 1: lease_checkouts must be a list of absolute paths"},
		{"lease_checkouts = [\"src/repo\"]\n", "line 1: lease_checkouts must be a list of absolute paths"},
		{"lease_ignore_procs = \"zsh\"\n", "line 1: lease_ignore_procs must be a list of program names"},
		{"lease_ignore_procs = [\"/bin/zsh\"]\n", "line 1: lease_ignore_procs must be a list of program names"},
		{"hibernate_below = \"lots\"\n", "line 1: hibernate_below must be a size"},
		{"hibernate_target = 3\n", "line 1: hibernate_target must be a size"},
		{"hibernate_min_idle = \"0s\"\n", "line 1: hibernate_min_idle must be a positive duration"},
		{"hibernate_interval = \"often\"\n", "line 1: hibernate_interval must be a positive duration"},
		{"hibernate_below = \"2GiB\"\nhibernate_target = \"1GiB\"\n", "hibernate_target must be at least hibernate_below"},
	} {
		_, err := Parse(tt.in)
		if err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("Parse(%q) = %v, want %q", tt.in, err, tt.want)
		}
	}
}

func TestLoad(t *testing.T) {
	home := t.TempDir()
	env := []string{"HOME=" + home}
	got, err := Load(env)
	if err != nil || !reflect.DeepEqual(got, Config{}) {
		t.Fatalf("Load with no file = %+v, %v", got, err)
	}
	dir := filepath.Join(home, ".config", "agentbus")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte("machines = [\"m2\"]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err = Load(env)
	if err != nil || !reflect.DeepEqual(got.Machines, []string{"m2"}) {
		t.Fatalf("Load = %+v, %v", got, err)
	}

	xdg := t.TempDir()
	path, err := Path([]string{"HOME=" + home, "XDG_CONFIG_HOME=" + xdg})
	if err != nil || path != filepath.Join(xdg, "agentbus", "config.toml") {
		t.Fatalf("Path = %q, %v", path, err)
	}
}

func TestLoadExpandsSSHIdentityAgent(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".config", "agentbus")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(path, []byte("ssh_identity_agent = \"~/.ssh/agent.sock\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := Load([]string{"HOME=" + home})
	want := filepath.Join(home, ".ssh", "agent.sock")
	if err != nil || got.SSHIdentityAgent != want {
		t.Fatalf("Load = %q, %v; want %q", got.SSHIdentityAgent, err, want)
	}
	if err := os.WriteFile(path, []byte("ssh_identity_agent = \"/var/run/agent.sock\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err = Load([]string{"HOME=" + home})
	if err != nil || got.SSHIdentityAgent != "/var/run/agent.sock" {
		t.Fatalf("Load absolute = %q, %v", got.SSHIdentityAgent, err)
	}
	xdg := t.TempDir()
	if err := os.MkdirAll(filepath.Join(xdg, "agentbus"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(xdg, "agentbus", "config.toml"), []byte("ssh_identity_agent = \"~/.ssh/agent.sock\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load([]string{"XDG_CONFIG_HOME=" + xdg}); err == nil || !strings.Contains(err.Error(), "HOME is not set") {
		t.Fatalf("Load without HOME = %v", err)
	}
}

func TestLoadExpandsSSHAgentSocket(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".config", "agentbus")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(path, []byte("ssh_agent_socket = \"~/.ssh/agent.sock\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := Load([]string{"HOME=" + home})
	want := filepath.Join(home, ".ssh", "agent.sock")
	if err != nil || got.SSHAgentSocket != want {
		t.Fatalf("Load = %q, %v; want %q", got.SSHAgentSocket, err, want)
	}
}

func TestParseHibernateWarnWithin(t *testing.T) {
	got, err := Parse("hibernate_warn_within = \"2m\"\n")
	if err != nil || got.HibernateWarnWithin == nil || *got.HibernateWarnWithin != 2*time.Minute {
		t.Fatalf("got %v, %v", got.HibernateWarnWithin, err)
	}
	off, err := Parse("hibernate_warn_within = \"0s\"\n")
	if err != nil || off.HibernateWarnWithin == nil || *off.HibernateWarnWithin != 0 {
		t.Fatalf("zero = %v, %v", off.HibernateWarnWithin, err)
	}
}

func TestParseDialogRules(t *testing.T) {
	t.Run("list with literal and escaped regex", func(t *testing.T) {
		got, err := Parse(`dialog_rules = ['Do you trust.*\? \[y/N\]', "Paste code: \\d+"]` + "\n")
		if err != nil {
			t.Fatal(err)
		}
		want := []DialogRule{
			{Name: `Do you trust.*\? \[y/N\]`, Pattern: `Do you trust.*\? \[y/N\]`},
			{Name: `Paste code: \d+`, Pattern: `Paste code: \d+`},
		}
		if !reflect.DeepEqual(got.DialogRules, want) {
			t.Fatalf("DialogRules = %+v, want %+v", got.DialogRules, want)
		}
	})

	t.Run("inline table", func(t *testing.T) {
		got, err := Parse(`dialog_rules = {"trust" = '\[y/N\]', "oauth" = "Paste code"}` + "\n")
		if err != nil {
			t.Fatal(err)
		}
		want := []DialogRule{
			{Name: "trust", Pattern: `\[y/N\]`},
			{Name: "oauth", Pattern: "Paste code"},
		}
		if !reflect.DeepEqual(got.DialogRules, want) {
			t.Fatalf("DialogRules = %+v, want %+v", got.DialogRules, want)
		}
	})

	t.Run("section", func(t *testing.T) {
		got, err := Parse("[dialog_rules]\ntrust = 'Do you trust'\noauth = \"Enter token:\"\n")
		if err != nil {
			t.Fatal(err)
		}
		want := []DialogRule{
			{Name: "trust", Pattern: "Do you trust"},
			{Name: "oauth", Pattern: "Enter token:"},
		}
		if !reflect.DeepEqual(got.DialogRules, want) {
			t.Fatalf("DialogRules = %+v, want %+v", got.DialogRules, want)
		}
	})

	t.Run("invalid regex fails loud", func(t *testing.T) {
		for _, text := range []string{
			`dialog_rules = ["[unclosed"]` + "\n",
			`dialog_rules = {"bad" = "(unclosed"}` + "\n",
			"[dialog_rules]\nbad = \"[unclosed\"\n",
			`dialog_rules = [""]` + "\n",
		} {
			if _, err := Parse(text); err == nil {
				t.Errorf("Parse(%q) succeeded, want regex validation error", text)
			}
		}
	})
}

func TestParseExpectReplySenders(t *testing.T) {
	got, err := Parse(`expect_reply_senders = ["ops/reviewer", "ask/*"]` + "\n")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"ops/reviewer", "ask/*"}
	if !reflect.DeepEqual(got.ExpectReplySenders, want) {
		t.Fatalf("ExpectReplySenders = %v, want %v", got.ExpectReplySenders, want)
	}
}

func TestParseServiceBackend(t *testing.T) {
	for _, tt := range []struct {
		in   string
		want string
	}{
		{"", ""},
		{`service_backend = "auto"`, pkgservice.BackendAuto},
		{`service_backend = "launchd"`, pkgservice.BackendLaunchd},
		{`service_backend = "SYSTEMD"`, pkgservice.BackendSystemd},
		{"[service]\nbackend = \"launchd\"\n", pkgservice.BackendLaunchd},
		{"[service]\nbackend = \"systemd\"\n", pkgservice.BackendSystemd},
	} {
		got, err := Parse(tt.in)
		if err != nil {
			t.Fatalf("Parse(%q) unexpected error: %v", tt.in, err)
		}
		if got.Service.Backend != tt.want {
			t.Errorf("Parse(%q).Service.Backend = %q, want %q", tt.in, got.Service.Backend, tt.want)
		}
	}

	for _, bad := range []string{
		`service_backend = ""`,
		`service_backend = "cron"`,
		`service_backend = "upstart"`,
		"[service]\nbackend = \"cron\"\n",
		"[service]\nunknown = \"x\"\n",
		"service_backend = \"launchd\"\n[service]\nbackend = \"systemd\"\n",
		"[service]\nbackend = \"launchd\"\n[service]\nbackend = \"systemd\"\n",
	} {
		if _, err := Parse(bad); err == nil {
			t.Errorf("Parse(%q) succeeded, want error", bad)
		}
	}
}

func TestParseAndLoadNotify(t *testing.T) {
	unset, err := Parse(`machines = ["linux2"]`)
	if err != nil {
		t.Fatal(err)
	}
	if unset.Notify != nil {
		t.Fatalf("unset Notify = %#v, want nil", unset.Notify)
	}

	empty, err := Parse("notify = []\n")
	if err != nil {
		t.Fatal(err)
	}
	if empty.Notify == nil || len(empty.Notify) != 0 {
		t.Fatalf("empty Notify = %#v, want non-nil empty slice", empty.Notify)
	}

	got, err := Parse(`machines = ["linux2"]

[[notify]]
kind = "file"
path = "~/logs/agentbus-notify.jsonl"
format = "jsonl"
events = ["needs_adopt", "job_reconcile"]
min_severity = "warn"
timeout = "5s"

[[notify]]
kind = "command"
argv = ["~/bin/notify-hook", "--flag"]

[[notify]]
kind = "decide"
bin = "~/bin/decide"
owner = "agentbus"
`)
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if len(got.Notify) != 3 {
		t.Fatalf("len(Notify) = %d, want 3", len(got.Notify))
	}
	if got.Notify[0].Kind != notify.KindFile || got.Notify[0].Format != notify.FormatJSONL || got.Notify[0].MinSeverity != notify.SeverityWarn || got.Notify[0].Timeout.Duration() != 5*time.Second {
		t.Fatalf("Notify[0] = %+v", got.Notify[0])
	}
	if got.Notify[1].Kind != notify.KindCommand || !reflect.DeepEqual(got.Notify[1].Argv, []string{"~/bin/notify-hook", "--flag"}) {
		t.Fatalf("Notify[1] = %+v", got.Notify[1])
	}

	home := t.TempDir()
	cfgDir := filepath.Join(home, ".config", "agentbus")
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	raw := `[[notify]]
kind = "file"
path = "~/logs/agentbus-notify.jsonl"
[[notify]]
kind = "command"
argv = ["~/bin/notify-hook", "--flag"]
[[notify]]
kind = "decide"
bin = "~/bin/decide"
`
	if err := os.WriteFile(filepath.Join(cfgDir, "config.toml"), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load([]string{"HOME=" + home})
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if loaded.Notify[0].Path != filepath.Join(home, "logs", "agentbus-notify.jsonl") {
		t.Errorf("Notify[0].Path = %q", loaded.Notify[0].Path)
	}
	if loaded.Notify[1].Argv[0] != filepath.Join(home, "bin", "notify-hook") {
		t.Errorf("Notify[1].Argv[0] = %q", loaded.Notify[1].Argv[0])
	}
	if loaded.Notify[2].Bin != filepath.Join(home, "bin", "decide") {
		t.Errorf("Notify[2].Bin = %q", loaded.Notify[2].Bin)
	}

	for _, bad := range []string{
		"[[notify]]\nkind = \"slack\"\n",
		"[[notify]]\nkind = \"file\"\n",
		"[[notify]]\nkind = \"agentbus\"\n",
		"[[notify]]\nkind = \"stderr\"\nunknown_field = \"x\"\n",
		"[[notify]]\nkind = \"stderr\"\ntimeout = \"-1s\"\n",
		"[[other]]\nkind = \"stderr\"\n",
	} {
		if _, err := Parse(bad); err == nil {
			t.Errorf("Parse(%q) succeeded, want error", bad)
		}
	}
}

func TestParseServices(t *testing.T) {
	t.Run("inline single unit and multi units", func(t *testing.T) {
		got, err := Parse(`services = { "ops/bot" = { unit = "bot.service", when = "runs periodic checks" }, "ops/sync" = { units = ["a.service", "b.service"], when = "syncs repos" } }`)
		if err != nil {
			t.Fatalf("Parse() error = %v", err)
		}
		want := []ServiceConfig{
			{Name: "ops/bot", Units: []string{"bot.service"}, When: "runs periodic checks"},
			{Name: "ops/sync", Units: []string{"a.service", "b.service"}, When: "syncs repos"},
		}
		if !reflect.DeepEqual(got.Services, want) {
			t.Fatalf("Services = %#v, want %#v", got.Services, want)
		}
	})

	t.Run("table sections", func(t *testing.T) {
		got, err := Parse(`[services."ops/bot"]
unit = "bot.service"
when = "runs bot"

[services."ops/sync"]
units = ["a.service", "b.service"]
when = "syncs"
`)
		if err != nil {
			t.Fatalf("Parse() error = %v", err)
		}
		want := []ServiceConfig{
			{Name: "ops/bot", Units: []string{"bot.service"}, When: "runs bot"},
			{Name: "ops/sync", Units: []string{"a.service", "b.service"}, When: "syncs"},
		}
		if !reflect.DeepEqual(got.Services, want) {
			t.Fatalf("Services = %#v, want %#v", got.Services, want)
		}
	})

	t.Run("services table with inline entries", func(t *testing.T) {
		got, err := Parse(`[services]
"ops/bot" = { unit = "bot.service", when = "runs bot" }
`)
		if err != nil {
			t.Fatalf("Parse() error = %v", err)
		}
		want := []ServiceConfig{
			{Name: "ops/bot", Units: []string{"bot.service"}, When: "runs bot"},
		}
		if !reflect.DeepEqual(got.Services, want) {
			t.Fatalf("Services = %#v, want %#v", got.Services, want)
		}
	})

	t.Run("empty services table", func(t *testing.T) {
		got, err := Parse(`services = {}`)
		if err != nil {
			t.Fatalf("Parse() error = %v", err)
		}
		if len(got.Services) != 0 {
			t.Fatalf("Services = %#v, want empty", got.Services)
		}
	})

	t.Run("template unit", func(t *testing.T) {
		got, err := Parse(`services = { "ops/worker" = { unit = "worker@main.service", when = "worker" } }`)
		if err != nil {
			t.Fatalf("Parse() error = %v", err)
		}
		if len(got.Services) != 1 || !reflect.DeepEqual(got.Services[0].Units, []string{"worker@main.service"}) {
			t.Fatalf("Services = %#v", got.Services)
		}
	})

	for _, bad := range []struct {
		name string
		raw  string
	}{
		{"missing unit and units", `services = { "ops/bot" = { when = "bot" } }`},
		{"both unit and units", `services = { "ops/bot" = { unit = "a.service", units = ["b.service"], when = "bot" } }`},
		{"empty units list", `services = { "ops/bot" = { units = [], when = "bot" } }`},
		{"non-service unit", `services = { "ops/bot" = { unit = "bot.timer", when = "bot" } }`},
		{"unit with slash", `services = { "ops/bot" = { unit = "app.slice/bot.service", when = "bot" } }`},
		{"bare .service", `services = { "ops/bot" = { unit = ".service", when = "bot" } }`},
		{"invalid bus name colon", `services = { "service:local/bot.service" = { unit = "bot.service" } }`},
		{"reserved human name", `services = { "human/bot" = { unit = "bot.service" } }`},
		{"leading slash name", `services = { "/bot" = { unit = "bot.service" } }`},
		{"duplicate unit in entry", `services = { "ops/bot" = { units = ["a.service", "a.service"] } }`},
		{"duplicate unit across entries", `services = { "ops/a" = { unit = "shared.service" }, "ops/b" = { unit = "shared.service" } }`},
		{"unknown field", `services = { "ops/bot" = { unit = "bot.service", extra = "x" } }`},
		{"duplicate services key", "services = { \"ops/a\" = { unit = \"a.service\" } }\nservices = { \"ops/b\" = { unit = \"b.service\" } }\n"},
		{"inline and section combined", "services = { \"ops/a\" = { unit = \"a.service\" } }\n[services.\"ops/b\"]\nunit = \"b.service\"\n"},
	} {
		t.Run("bad/"+bad.name, func(t *testing.T) {
			if _, err := Parse(bad.raw); err == nil {
				t.Errorf("Parse(%q) succeeded, want error", bad.raw)
			}
		})
	}
}

func TestParseDialogsSettings(t *testing.T) {
	got, err := Parse(`dialogs_parallel = 16 # workers
dialogs_read_timeout = "4s" # per-pane read timeout
`)
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if got.DialogsParallel != 16 {
		t.Fatalf("DialogsParallel = %d, want 16", got.DialogsParallel)
	}
	if got.DialogsReadTimeout != 4*time.Second {
		t.Fatalf("DialogsReadTimeout = %v, want 4s", got.DialogsReadTimeout)
	}

	for _, bad := range []struct {
		name string
		raw  string
	}{
		{"zero parallel", "dialogs_parallel = 0\n"},
		{"negative parallel", "dialogs_parallel = -2\n"},
		{"quoted parallel", `dialogs_parallel = "8"` + "\n"},
		{"non-int parallel", "dialogs_parallel = abc\n"},
		{"trailing garbage parallel", "dialogs_parallel = 8 extra\n"},
		{"zero read timeout", `dialogs_read_timeout = "0s"` + "\n"},
		{"negative read timeout", `dialogs_read_timeout = "-1s"` + "\n"},
		{"bad read timeout", `dialogs_read_timeout = "nope"` + "\n"},
	} {
		t.Run("bad/"+bad.name, func(t *testing.T) {
			if _, err := Parse(bad.raw); err == nil {
				t.Errorf("Parse(%q) succeeded, want error", bad.raw)
			}
		})
	}
}

func TestParseAndLoadTransports(t *testing.T) {
	t.Run("section and disabled_transports", func(t *testing.T) {
		got, err := Parse(`disabled_transports = ["herdr"]

[transports]
paseo = ["/usr/local/bin/agentbus-paseo-plugin", "--socket", "/tmp/paseo.sock"]
tmux-1 = ["~/bin/tmux-plugin"]
`)
		if err != nil {
			t.Fatalf("Parse() error = %v", err)
		}
		if !reflect.DeepEqual(got.DisabledTransports, []string{"herdr"}) {
			t.Fatalf("DisabledTransports = %#v, want [herdr]", got.DisabledTransports)
		}
		if !got.IsTransportDisabled("herdr") || got.IsTransportDisabled("paseo") {
			t.Fatalf("IsTransportDisabled mismatch: %#v", got.DisabledTransports)
		}
		want := map[string][]string{
			"paseo":  {"/usr/local/bin/agentbus-paseo-plugin", "--socket", "/tmp/paseo.sock"},
			"tmux-1": {"~/bin/tmux-plugin"},
		}
		if !reflect.DeepEqual(got.Transports, want) {
			t.Fatalf("Transports = %#v, want %#v", got.Transports, want)
		}
	})

	t.Run("inline transports table", func(t *testing.T) {
		got, err := Parse(`transports = { paseo = ["/usr/local/bin/agentbus-paseo-plugin"] }
`)
		if err != nil {
			t.Fatalf("Parse() error = %v", err)
		}
		want := map[string][]string{
			"paseo": {"/usr/local/bin/agentbus-paseo-plugin"},
		}
		if !reflect.DeepEqual(got.Transports, want) {
			t.Fatalf("Transports = %#v, want %#v", got.Transports, want)
		}
	})

	t.Run("empty disabled_transports", func(t *testing.T) {
		got, err := Parse("disabled_transports = []\n")
		if err != nil {
			t.Fatalf("Parse() error = %v", err)
		}
		if len(got.DisabledTransports) != 0 {
			t.Fatalf("DisabledTransports = %#v, want empty", got.DisabledTransports)
		}
	})

	t.Run("tilde expansion on Load", func(t *testing.T) {
		home := t.TempDir()
		dir := filepath.Join(home, ".config", "agentbus")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		raw := `[transports]
paseo = ["~/bin/agentbus-paseo", "--flag"]
`
		if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := Load([]string{"HOME=" + home})
		if err != nil {
			t.Fatalf("Load() error = %v", err)
		}
		want := []string{filepath.Join(home, "bin", "agentbus-paseo"), "--flag"}
		if !reflect.DeepEqual(got.Transports["paseo"], want) {
			t.Fatalf("Transports[paseo] = %#v, want %#v", got.Transports["paseo"], want)
		}
	})

	t.Run("tilde without HOME fails Load", func(t *testing.T) {
		xdg := t.TempDir()
		dir := filepath.Join(xdg, "agentbus")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte("[transports]\npaseo = [\"~/bin/plugin\"]\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load([]string{"XDG_CONFIG_HOME=" + xdg}); err == nil {
			t.Fatal("Load() succeeded without HOME for ~/ plugin path")
		}
	})

	for _, bad := range []struct {
		name string
		raw  string
	}{
		{"uppercase scheme", "[transports]\nPaseo = [\"/bin/paseo\"]\n"},
		{"leading hyphen scheme", "[transports]\n\"-paseo\" = [\"/bin/paseo\"]\n"},
		{"underscore scheme", "[transports]\nmy_bus = [\"/bin/paseo\"]\n"},
		{"reserved herdr", "[transports]\nherdr = [\"/bin/herdr\"]\n"},
		{"reserved anon", "[transports]\nanon = [\"/bin/anon\"]\n"},
		{"reserved service", "[transports]\nservice = [\"/bin/svc\"]\n"},
		{"reserved human", "[transports]\nhuman = [\"/bin/human\"]\n"},
		{"empty argv", "[transports]\npaseo = []\n"},
		{"blank argv0", "[transports]\npaseo = [\"   \"]\n"},
		{"non-array value", "[transports]\npaseo = \"/bin/paseo\"\n"},
		{"duplicate transports sections", "[transports]\npaseo = [\"/bin/a\"]\n[transports]\ntmux = [\"/bin/b\"]\n"},
		{"inline and section transports", "transports = { paseo = [\"/bin/a\"] }\n[transports]\ntmux = [\"/bin/b\"]\n"},
		{"unknown disabled transport", "disabled_transports = [\"paseo\"]\n"},
		{"duplicate disabled_transports", "disabled_transports = [\"herdr\"]\ndisabled_transports = []\n"},
	} {
		t.Run("bad/"+bad.name, func(t *testing.T) {
			if _, err := Parse(bad.raw); err == nil {
				t.Errorf("Parse(%q) succeeded, want error", bad.raw)
			}
		})
	}
}
