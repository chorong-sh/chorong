package daemonrun

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/chorong-sh/chorong/agentbus/internal/config"
	"github.com/chorong-sh/chorong/agentbus/internal/daemon"
	"github.com/chorong-sh/chorong/agentbus/internal/lease"
	"github.com/chorong-sh/chorong/pkg/notify"
)

// decideTimeout bounds one decide call, which runs on the lease watcher.
const decideTimeout = 10 * time.Second

// decideArgv puts a lease note in the user's decide inbox. `decide send`
// only writes to an agent recipient's pane, so the note is a relay item
// the user answers or archives. Only a needs-adopt note offers the adopt
// options; other notes, such as a granted pause, are free text.
func decideArgv(decide, text string) []string {
	class := "note"
	if strings.Contains(text, lease.NeedsAdoptMark) {
		class = "decision"
	}
	argv := []string{decide, "ask", longLinesFlag, "--class", class, "--owner", "agentbus", "--kind", "relay"}
	if strings.Contains(text, lease.NeedsAdoptMark) {
		argv = append(argv,
			"--option", "adopt:I will run agentbus lease adopt",
			"--option", "later:Leave it for the next claim",
			"--rec", "adopt")
	}
	return append(argv, text)
}

type osNotifyRunner struct{}

func (osNotifyRunner) LookPath(file string) (string, error) {
	return exec.LookPath(file)
}

func (osNotifyRunner) Run(ctx context.Context, argv []string, _ []byte) ([]byte, []byte, error) {
	// argv[0] is decide from PATH; the note is its own argument, not a
	// shell string.
	// nosemgrep: go.lang.security.audit.dangerous-exec-command.dangerous-exec-command
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...) //nolint:gosec // G204: see above
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stdout.Bytes(), stderr.Bytes(), err
}

type funcNotifyRunner struct {
	lookPath func(string) (string, error)
	run      func(ctx context.Context, argv []string) error
}

func (r funcNotifyRunner) LookPath(file string) (string, error) {
	return r.lookPath(file)
}

func (r funcNotifyRunner) Run(ctx context.Context, argv []string, _ []byte) ([]byte, []byte, error) {
	return nil, nil, r.run(ctx, argv)
}

// agentbusDecideNotifier delivers agentbus lease and job notes through
// `decide ask`, retaining needs-adopt decision options and
// --long-lines/--class fallbacks for older decide binaries.
type agentbusDecideNotifier struct {
	bin    string
	runner notify.Runner
}

func (n *agentbusDecideNotifier) Notify(ctx context.Context, ev notify.Event) error {
	if ctx == nil {
		ctx = context.Background()
	}
	callCtx, cancel := context.WithTimeout(ctx, decideTimeout)
	defer cancel()

	argv := decideArgv(n.bin, eventNoteText(ev))
	if ev.Kind == daemon.DialogWaitingKind {
		argv = decideDialogArgv(n.bin, ev)
	}
	err := runDecide(callCtx, n.runner, argv)
	if olderDecideFlag(err, "-long-lines") {
		argv = withoutFlag(argv, longLinesFlag, false)
		err = runDecide(callCtx, n.runner, argv)
	}
	if olderDecideFlag(err, "-class") {
		argv = withoutFlag(argv, "--class", true)
		err = runDecide(callCtx, n.runner, argv)
	}
	if olderDecideFlag(err, "-verbatim") {
		argv = withoutFlag(argv, "--verbatim", true)
		err = runDecide(callCtx, n.runner, argv)
	}
	if olderDecideFlag(err, "-notify-pane") {
		argv = withoutFlag(argv, "--notify-pane", true)
		err = runDecide(callCtx, n.runner, argv)
	}
	return err
}

func decideDialogArgv(decideBin string, ev notify.Event) []string {
	owner := "agentbus"
	if name, _ := ev.Metadata["agent_name"].(string); strings.TrimSpace(name) != "" {
		owner = strings.TrimSpace(name)
	}
	argv := []string{
		decideBin, "ask", "--class", "note", "--owner", owner, "--kind", "relay",
		"--notify-pane", "pull",
	}
	if verbatim, _ := ev.Metadata["verbatim"].(string); strings.TrimSpace(verbatim) != "" {
		argv = append(argv, "--verbatim", verbatim)
	}
	return append(argv, formatDialogDecideNote(ev))
}

func formatDialogDecideNote(ev notify.Event) string {
	title := strings.TrimSpace(ev.Title)
	var bullets []string
	for _, line := range strings.Split(strings.ReplaceAll(ev.Body, "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		bullets = append(bullets, "- "+line)
	}
	if len(bullets) == 0 {
		return title
	}
	if title == "" {
		return strings.Join(bullets, "\n")
	}
	return title + "\n\n" + strings.Join(bullets, "\n")
}

// dialogRelayConfig returns the notifier and wait duration for the dialog
// watcher. It returns nil, 0 when dialog_relay_after is "0s" or when no
// active notifier is configured.
func dialogRelayConfig(cfg config.Config, notifier notify.Notifier) (notify.Notifier, time.Duration) {
	after := daemon.DefaultDialogRelayAfter
	if cfg.DialogRelayAfter != nil {
		after = *cfg.DialogRelayAfter
	}
	if after <= 0 || notifier == nil {
		return nil, 0
	}
	if _, isNop := notifier.(notify.Nop); isNop {
		return nil, 0
	}
	return notifier, after
}

func runDecide(ctx context.Context, runner notify.Runner, argv []string) error {
	_, stderr, err := runner.Run(ctx, argv, nil)
	if err == nil {
		return nil
	}
	if msg := strings.TrimSpace(string(stderr)); msg != "" {
		return fmt.Errorf("%s: %w: %s", argv[0], err, msg)
	}
	return err //nolint:wrapcheck // caller's runner already formats error context when stderr is empty
}

// buildDaemonNotifier builds the pkg/notify.Notifier for agentbusd.
// When cfgs is non-nil, it delegates to notify.Build; when unconfigured
// (nil), it auto-configures the backward-compatible decide notifier if
// decide is on PATH, otherwise returning notify.Nop{}.
func buildDaemonNotifier(cfgs []notify.SinkConfig, opts notify.BuildOptions) (notify.Notifier, error) {
	if cfgs != nil {
		return notify.Build(cfgs, opts) //nolint:wrapcheck // notify.Build already prefixes sink index
	}
	runner := opts.Runner
	if runner == nil {
		runner = osNotifyRunner{}
	}
	decide, err := runner.LookPath("decide")
	if err != nil {
		return notify.Nop{}, nil
	}
	return &agentbusDecideNotifier{bin: decide, runner: runner}, nil
}

func notifyCallback(prefix string, n notify.Notifier, stderr io.Writer) func(string) {
	if n == nil {
		return nil
	}
	return func(text string) {
		if err := n.Notify(context.Background(), eventForNote(text)); err != nil {
			fmt.Fprintf(stderr, "%s: notify: %s\n", prefix, err)
		}
	}
}

func eventForNote(text string) notify.Event {
	ev := notify.Event{
		Version:   notify.EventVersion,
		Source:    "agentbus",
		Kind:      "note",
		Severity:  notify.SeverityInfo,
		Title:     text,
		Body:      text,
		Timestamp: time.Now().UTC(),
	}
	switch {
	case strings.Contains(text, lease.NeedsAdoptMark):
		ev.Kind = "needs_adopt"
		ev.Severity = notify.SeverityWarn
		ev.Title = "lease needs adopt"
		ev.Subject = extractBetween(text, "agentbus lease: ", " was taken over from ")
	case strings.HasPrefix(text, "agentbus lease: your pause of "):
		ev.Kind = "lease_paused"
		ev.Severity = notify.SeverityInfo
		ev.Title = "lease pause granted"
		ev.Subject = extractBetween(text, "agentbus lease: your pause of ", " is granted;")
	case strings.HasPrefix(text, "agentbus job "):
		ev.Kind = "job_reconcile"
		ev.Severity = notify.SeverityWarn
		ev.Title = "job reconcile needed"
		ev.Subject = extractBetween(text, "agentbus job ", " (")
	case strings.HasPrefix(text, "agentbusd jobs policy refused:"):
		ev.Kind = "jobs_policy_refused"
		ev.Severity = notify.SeverityError
		ev.Title = "jobs policy refused"
	}
	return ev
}

func extractBetween(s, prefix, suffix string) string {
	rest, ok := strings.CutPrefix(s, prefix)
	if !ok {
		return ""
	}
	mid, _, ok := strings.Cut(rest, suffix)
	if !ok {
		return ""
	}
	return mid
}

func eventNoteText(ev notify.Event) string {
	if ev.Body != "" {
		return ev.Body
	}
	return ev.Title
}

// decideNotifier tells the user about lease events through decide, or
// returns nil when decide is not installed. lookPath finds decide; run
// runs a command. A failed note is reported on stderr and never stops
// the daemon.
func decideNotifier(lookPath func(string) (string, error), run func(ctx context.Context, argv []string) error, stderr io.Writer) func(string) {
	n, err := buildDaemonNotifier(nil, notify.BuildOptions{
		Runner: funcNotifyRunner{lookPath: lookPath, run: run},
		Stderr: stderr,
	})
	if err != nil {
		return nil
	}
	if _, isNop := n.(notify.Nop); isNop {
		return nil
	}
	return func(text string) {
		if err := n.Notify(context.Background(), eventForNote(text)); err != nil {
			fmt.Fprintf(stderr, "agentbusd: decide note: %s\n", err)
		}
	}
}

// longLinesFlag lets decide ask take the notes and gate questions
// agentbusd builds itself past decide's line limit for agents.
const longLinesFlag = "--long-lines"

// olderDecide reports whether err is a decide that does not know
// --long-lines. The same command then runs again without it.
func olderDecide(err error) bool {
	return olderDecideFlag(err, "-long-lines")
}

func olderDecideFlag(err error, flag string) bool {
	return err != nil && strings.Contains(err.Error(), "flag provided but not defined: "+flag)
}

func withoutFlag(argv []string, flag string, hasValue bool) []string {
	out := make([]string, 0, len(argv))
	for i := 0; i < len(argv); i++ {
		if argv[i] == flag {
			if hasValue && i+1 < len(argv) {
				i++
			}
			continue
		}
		out = append(out, argv[i])
	}
	return out
}

// withoutLongLines is argv without --long-lines.
func withoutLongLines(argv []string) []string {
	return slices.DeleteFunc(slices.Clone(argv), func(a string) bool { return a == longLinesFlag })
}

// runQuiet runs argv, discarding its output. Its stderr is part of the
// error.
func runQuiet(ctx context.Context, argv []string) error {
	return runDecide(ctx, osNotifyRunner{}, argv)
}
