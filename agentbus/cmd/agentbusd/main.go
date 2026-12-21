// Command agentbusd is the local agentbus daemon.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"

	"github.com/chorong-sh/chorong/agentbus/internal/daemonrun"
	"github.com/chorong-sh/chorong/pkg/version"
	"golang.org/x/sys/unix"
)

const usage = `Usage: agentbusd [--ssh-agent-socket <path>]

agentbusd is the local agentbus daemon. agentbus starts it on demand, and
'agentbus install' runs it under launchd or a systemd user unit.

Flags:
  --ssh-agent-socket <path>  SSH agent socket for remote ssh/herdr calls
                             (overrides ssh_agent_socket)
  --version                  Print version and exit.
  -h, --help                 Print this help.

Environment:
  XDG_RUNTIME_DIR              socket directory. Required on Linux
                               ($XDG_RUNTIME_DIR/agentbus/daemon.sock, and
                               $XDG_RUNTIME_DIR/agentbus/hub.sock for
                               forwarded callers). On macOS, when unset,
                               ~/Library/Caches/agentbus/run is used instead
  XDG_STATE_HOME               state directory parent (default: $HOME/.local/state)
  XDG_CONFIG_HOME              config directory parent (default: $HOME/.config)
  HOME                         required when XDG_STATE_HOME or XDG_CONFIG_HOME is unset
  AGENTBUS_LOG_RETENTION_DAYS  daily log files to keep (default: 30)
  AGENTBUS_INLINE_BYTES        largest body pasted in full (default: 4096)

Config file ($XDG_CONFIG_HOME/agentbus/config.toml, optional):
  machines = ["linux2"]   saved herdr machines whose agents search lists;
                          herdr:<machine>/<session>/<pane> handles reach
                          any saved machine
  remote_timeout = "5s"   bound on each call to another machine (default: 5s)
  list_liveness_max_age = "15s"
                          how old list's cached liveness may get before a
                          list refreshes it in the background (default: 15s)
  hub = "me@hub"          this machine uses the daemon on this ssh target,
                          so agentbusd refuses to start (AGENTBUS_HUB
                          overrides it)
  ssh_identity_agent = "~/.ssh/agent.sock"
                          optional ssh IdentityAgent for hub-mode ssh;
                          "~/" expands when the config is loaded
  ssh_agent_socket = "~/.ssh/agent.sock"
                          SSH agent socket for the daemon's remote ssh
                          calls; when unset, tries ~/.ssh/agent.sock,
                          gpg-agent, then inherited SSH_AUTH_SOCK
  lease_check_interval = "2m"
                          how often a holder past its lease bid is looked
                          at, and how far one still working is extended
                          (default: 2m)
  lease_checkin_repeat = "15m"
                          least time between check-ins to a holder that
                          keeps working (default: 15m)
  lease_idle_grace = "5m" how long a checked-in holder may stay idle and
                          silent, with a waiter queued, before takeover
                          (default: 5m)
  lease_takeover = "log"  "on" carries out takeovers; "log" only logs a
                          lease_would_take_over event, once per holder,
                          and keeps check-ins, auto-extend and adopt.
                          Missing or any other value is "log", with a
                          warning for an invalid one (default: log)
  lease_notify = ["ops/coord"]
                          bus names (or handles) sent a message on a
                          would-take-over or real takeover (default: none)
  lease_notify_repeat = "1h"
                          least time between repeat lease_notify alerts
                          for the same holder and reason (default: 1h)
  wake_timeout = "60s"    how long a hibernated agent relaunched on
                          delivery or by 'agentbus wake' has to become idle
                          or done in its pane (default: 60s)
  wake_model = "sonnet"   model a woken Claude Code agent resumes on
                          ("keep" keeps the original)
  wake_model_by_name = {"ops/*" = "keep"}
                          per-name/handle/glob overrides for wake_model
  restart_launch = {"team-a/*" = ["--settings", "~/.config/agents/team-a.json"]}
                          per-name/prefix launch flags for 'agentbus restart --fresh'
  restart_prompt = "read your brief and handoff note, then agentbus register <name>"
                          start prompt for 'agentbus restart --fresh'
  hibernate_policy = "off"
                          "on" hibernates idle agents on this machine while
                          its available memory is low; "dry-run" only logs
                          policy_would_hibernate (default: off)
  hibernate_below = "1.5GiB"
                          available memory under which the policy acts;
                          required for the policy to run
  hibernate_target = "3GiB"
                          available memory at which it stops (default:
                          hibernate_below)
  hibernate_min_idle = "30m"
                          least time an agent must have been idle (default: 30m)
  hibernate_interval = "1m"
                          how often the available memory is read (default: 1m)
  hibernate_exempt = ["ops/*"]
                          names, handles, or globs never hibernated
  dialogs_parallel = 8    concurrent pane reads in 'agentbus dialogs' (default: 8)
  dialogs_read_timeout = "3s"
                          per-pane read timeout in 'agentbus dialogs' (default: 3s)
  dialog_relay_after = "2m"
                          a dialog open this long emits a dialog_waiting
                          notification via [[notify]] / decide. Answer in the
                          original pane ("0s" turns it off; default: 2m)
  services = {"ops/bot" = {unit = "bot.service", when = "runs bot"}}
                          send-only systemd user units (Linux only); use
                          units = ["a.service", "b.service"] for multiple units

At start agentbusd prints the effective lease_takeover=<mode> to stderr
and records it in the event log's start event. It also prints the
effective hibernate_policy=<mode> and its thresholds. Sending SIGHUP (or
running 'agentbus reload-config') re-reads and validates config.toml and
applies live settings atomically without a restart.

When [[notify]] is not configured and decide is on PATH, a checkout that needs
'agentbus lease adopt' after a takeover, a queued 'agentbus lease pause' that
is granted, and lost outward jobs go to the user's decide inbox (decide ask
--owner agentbus). Configure [[notify]] entries in config.toml (kind = "decide",
"agentbus", "command", "stderr", "file", or "none") to customize delivery.

Jobs config ($XDG_CONFIG_HOME/agentbus/jobs.json, optional): per-kind
behavior of 'agentbus jobs' and the heartbeat timeout. See the jobs doc.
A lost outward job that its kind's reconcile hook cannot settle goes to
the decide inbox the same way. While the decide status resource "jobs" is
busy (decide status set --resource jobs busy), no job is claimed.
The daemon publishes the jobs status view as one decide status agent row
per machine, jobs@<machine>, when it changes and at most once per
status.interval in jobs.json (default 1m).

Jobs policy (jobs_policy in config.toml, default
$XDG_CONFIG_HOME/agentbus/jobs-policy.json): the user's gate per job kind,
auto, ask, or off. A job of an ask kind waits gated until the user approves
it in the decide inbox. A missing policy, or one that is not the user's own
or that others can write, asks for every kind. See the jobs doc.

Example:
  agentbusd
`

func main() {
	os.Exit(run(os.Args[1:], os.Environ(), os.Stdout, os.Stderr))
}

func run(args, env []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("agentbusd", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {}
	var sshAgentFlag string
	var showVersion bool
	fs.StringVar(&sshAgentFlag, "ssh-agent-socket", "", "SSH agent socket for remote ssh calls")
	fs.BoolVar(&showVersion, "version", false, "Print version and exit")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stdout, usage)
			return 0
		}
		fmt.Fprintln(stderr, "run 'agentbusd --help' for usage")
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "agentbusd: unexpected argument %q\nrun 'agentbusd --help' for usage\n", fs.Arg(0))
		return 2
	}
	if showVersion {
		fmt.Fprintln(stdout, version.Format("agentbusd"))
		return 0
	}
	ctx, stop := signal.NotifyContext(context.Background(), unix.SIGINT, unix.SIGTERM)
	defer stop()
	return daemonrun.Run(ctx, daemonrun.Options{
		Prefix:         "agentbusd",
		SSHAgentSocket: sshAgentFlag,
	}, env, stderr)
}
