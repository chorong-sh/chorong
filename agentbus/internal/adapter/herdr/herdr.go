// Package herdr is the agentbus adapter for herdr. It reaches the local
// server and saved herdr machines through `herdr --machine`.
package herdr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/chorong-sh/chorong/agentbus/internal/adapter"
	"github.com/chorong-sh/chorong/agentbus/internal/dialog"
	"github.com/chorong-sh/chorong/pkg/hubcall"
	"github.com/chorong-sh/chorong/pkg/procinfo"
	"github.com/chorong-sh/chorong/pkg/remotecall"
)

// localMachine is the machine part of a handle on the local herdr server.
const localMachine = hubcall.LocalMachine

// DefaultTimeout bounds one call to another machine when Timeout is zero.
const DefaultTimeout = 5 * time.Second

// Exec runs one herdr invocation. args do not include the herdr binary.
// A non-nil error means the process did not start. A non-zero code is herdr's.
type Exec func(ctx context.Context, args []string) (stdout, stderr string, code int, err error)

// Adapter talks to herdr through recorded or live command output.
// Machines are the saved herdr machines Inventory adds to the local one.
// Timeout bounds each call to another machine; zero uses DefaultTimeout.
type Adapter struct {
	Run Exec
	// RunEnv, when non-nil, overrides Run and receives the child
	// environment (with SSH_AUTH_SOCK set when resolved).
	RunEnv   func(ctx context.Context, env []string, args []string) (stdout, stderr string, code int, err error)
	Machines []string
	Timeout  time.Duration
	// HerdrPath is the herdr binary from herdr_path. It wins over
	// AGENTBUS_HERDR. Empty uses that variable, then "herdr" on PATH.
	HerdrPath string
	// Placeholders are extra whole-line strings (in addition to
	// DefaultComposerPlaceholders) treated as an empty composer.
	Placeholders []string
	// HoldScrolledPanes is scrolled_pane = "hold": a scrolled-up pane
	// holds whether or not it is focused. False judges an unfocused
	// scrolled pane by the input box at the bottom of the buffer.
	HoldScrolledPanes bool
	// SSHAgentSocket is the configured ssh_agent_socket (or
	// --ssh-agent-socket flag).
	SSHAgentSocket string
	// Env is the base environment for herdr calls. Nil uses os.Environ().
	Env []string
	// AgentSockets, when non-nil, overrides SSH agent socket discovery.
	AgentSockets func(ctx context.Context) []string
	// Log, when non-nil, receives operational messages such as which
	// fallback SSH agent socket worked.
	Log func(format string, args ...any)

	mu sync.RWMutex
}

// RuntimeConfig holds the herdr adapter fields that can be updated live on a
// config reload.
type RuntimeConfig struct {
	Machines          []string
	Timeout           time.Duration
	HerdrPath         string
	Placeholders      []string
	HoldScrolledPanes bool
	SSHAgentSocket    string
}

// UpdateConfig atomically replaces the adapter's live-reloadable settings.
func (a *Adapter) UpdateConfig(cfg RuntimeConfig) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.Machines = slices.Clone(cfg.Machines)
	a.Timeout = cfg.Timeout
	a.HerdrPath = cfg.HerdrPath
	a.Placeholders = slices.Clone(cfg.Placeholders)
	a.HoldScrolledPanes = cfg.HoldScrolledPanes
	a.SSHAgentSocket = cfg.SSHAgentSocket
}

// DefaultComposerPlaceholders are the known post-error and idle
// placeholder suggestions treated as empty.
var DefaultComposerPlaceholders = dialog.DefaultComposerPlaceholders

func (a *Adapter) placeholders() []string {
	a.mu.RLock()
	extra := slices.Clone(a.Placeholders)
	a.mu.RUnlock()
	return dialog.EffectivePlaceholders(extra)
}

func (a *Adapter) machines() []string {
	a.mu.RLock()
	out := slices.Clone(a.Machines)
	a.mu.RUnlock()
	return out
}

func (a *Adapter) holdScrolledPanes() bool {
	a.mu.RLock()
	v := a.HoldScrolledPanes
	a.mu.RUnlock()
	return v
}

func (a *Adapter) herdrPath() string {
	a.mu.RLock()
	v := a.HerdrPath
	a.mu.RUnlock()
	return v
}

func (a *Adapter) sshAgentSocket() string {
	a.mu.RLock()
	v := a.SSHAgentSocket
	a.mu.RUnlock()
	return v
}

// Name is the adapter name used when a self-test fails.
func (a *Adapter) Name() string { return "herdr" }

// Inventory reads `herdr agent list` and tab labels from `herdr tab list`,
// locally and then on each of Machines. A machine that cannot be listed
// adds a line to an *adapter.InventoryWarning returned with the rest.
func (a *Adapter) Inventory(ctx context.Context) ([]adapter.Agent, error) {
	out, err := a.inventoryOf(ctx, localMachine)
	if err != nil {
		return nil, err
	}
	var warnings []string
	for _, machine := range a.machines() {
		agents, err := a.inventoryOf(ctx, machine)
		if ue := remotecall.AsUnreachable(err); ue != nil {
			warnings = append(warnings, ue.Error())
			continue
		}
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("machine %s: %v", machine, err))
			continue
		}
		out = append(out, agents...)
	}
	if len(warnings) > 0 {
		return out, &adapter.InventoryWarning{Lines: warnings}
	}
	return out, nil
}

func (a *Adapter) inventoryOf(ctx context.Context, machine string) ([]adapter.Agent, error) {
	agents, err := a.agents(ctx, machine)
	if err != nil {
		return nil, err
	}
	labels, err := a.tabLabels(ctx, machine)
	if err != nil {
		return nil, err
	}
	out := make([]adapter.Agent, 0, len(agents))
	for _, item := range agents {
		session := item.Session.Value
		out = append(out, adapter.Agent{
			Handle:    handle(machine, session, item.PaneID),
			PaneID:    item.PaneID,
			TabID:     item.TabID,
			TabLabel:  labels[item.TabID],
			Kind:      item.Agent,
			Status:    item.Status,
			SessionID: session,
			Title:     item.Title,
			StateSeq:  item.StateSeq,
		})
	}
	return out, nil
}

// Identify builds herdr:local/<session>/<pane> from HERDR_PANE_ID.
// The pane's agent session id comes from herdr, not from the caller.
//
// A command that arrived in hub mode carries its caller in
// AGENTBUS_AS_HANDLE, a handle on another machine. It is trusted only
// when SSH_CONNECTION shows the command came over ssh.
//
// A request on the hub socket carries its caller in ctx, already checked
// by RemoteCaller. That caller wins over env.
func (a *Adapter) Identify(ctx context.Context, env []string) (string, error) {
	if caller, ok := adapter.ForwardedCaller(ctx); ok {
		return caller, nil
	}
	if raw := envValue(env, AsHandleEnv); raw != "" {
		if envValue(env, "SSH_CONNECTION") != "" {
			if _, anonErr := hubcall.AnonCaller(raw); anonErr != nil {
				if _, _, _, parseErr := hubcall.ParseHandle(raw); parseErr != nil {
					return "", fmt.Errorf("%s: %w", AsHandleEnv, parseErr)
				}
			}
		}
		return hubcall.TrustedCaller(env, AsHandleEnv) //nolint:wrapcheck // the shared trust rule names the variable
	}
	pane := envValue(env, "HERDR_PANE_ID")
	if pane == "" {
		return "", errors.New("HERDR_PANE_ID is not set")
	}
	agents, err := a.agents(ctx, localMachine)
	if err != nil {
		return "", err
	}
	for _, item := range agents {
		if item.PaneID != pane {
			continue
		}
		if item.Session.Value == "" {
			return "", fmt.Errorf("herdr pane %s has no agent session id: %w", pane, adapter.ErrNoAgent)
		}
		session := item.Session.Value
		if item.Agent == "agy" {
			if root := agyRootConversationID(env); root != "" {
				session = root
			}
		}
		return handle(localMachine, session, pane), nil
	}
	return "", fmt.Errorf("herdr pane %s is not in the agent list: %w", pane, adapter.ErrNoAgent)
}

// agyRootConversationID returns the pane's primary Antigravity conversation ID
// from env when present and valid, avoiding transient subagent session UUIDs
// reported by herdr while a subagent is active in the same pane.
func agyRootConversationID(env []string) string {
	if id := envValue(env, "ANTIGRAVITY_ROOT_CONVERSATION_ID"); validSessionValue(id) {
		return id
	}
	raw := envValue(env, "ANTIGRAVITY_SOURCE_METADATA")
	if raw == "" {
		return ""
	}
	var meta struct {
		RootConversationID string `json:"rootConversationId"`
	}
	if err := json.Unmarshal([]byte(raw), &meta); err != nil {
		return ""
	}
	if validSessionValue(meta.RootConversationID) {
		return meta.RootConversationID
	}
	return ""
}

func validSessionValue(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r <= 0x20 || r >= 0x7f || r == '/' {
			return false
		}
	}
	return true
}

// AsHandleEnv names the hub-mode caller handle in a command's environment.
const AsHandleEnv = "AGENTBUS_AS_HANDLE"

// RemoteCaller accepts raw only as herdr:<machine>/<session>/<pane> on
// a machine other than local: a caller that reached the hub from
// another machine.
func RemoteCaller(raw string) (string, error) {
	if _, _, _, err := hubcall.ParseHandle(raw); err != nil {
		return "", err //nolint:wrapcheck // the shared parser's message names the handle
	}
	return hubcall.RemoteCaller(raw) //nolint:wrapcheck // the shared rule's message names the handle
}

// HubCaller accepts a remote herdr handle or an anon:<host>-<pid> handle.
// A hub-mode outbox replays the sender it stored, including an anon pid
// that is not this flusher's.
func HubCaller(raw string) (string, error) {
	if _, err := hubcall.AnonCaller(raw); err == nil {
		return raw, nil
	}
	return RemoteCaller(raw)
}

// LocalHandle is the handle of the caller's pane on the local herdr
// server, herdr:local/<session>/<pane>.
func LocalHandle(ctx context.Context, env []string) (string, error) {
	return (&Adapter{Env: env}).Identify(ctx, without(env, AsHandleEnv))
}

// OnMachine rewrites a herdr:local/... handle to herdr:<machine>/....
func OnMachine(raw, machine string) (string, error) {
	if _, _, _, err := hubcall.ParseHandle(raw); err != nil {
		return "", err //nolint:wrapcheck // the shared parser's message names the handle
	}
	return hubcall.OnMachine(raw, machine) //nolint:wrapcheck // the shared rule's message names the handle
}

func without(env []string, key string) []string {
	out := make([]string, 0, len(env))
	for _, entry := range env {
		if name, _, _ := strings.Cut(entry, "="); name != key {
			out = append(out, entry)
		}
	}
	return out
}

// State maps herdr's agent status on the handle's machine. A machine that
// cannot be reached is a *remotecall.UnreachableError.
func (a *Adapter) State(ctx context.Context, raw string) (adapter.State, error) {
	machine, _, pane, err := parseHandle(raw)
	if err != nil {
		return adapter.StateUnknown, err
	}
	agents, err := a.agents(ctx, machine)
	if err != nil {
		return adapter.StateUnknown, err
	}
	for _, item := range agents {
		if item.PaneID != pane {
			continue
		}
		return mapStatus(item.Agent, item.Status), nil
	}
	return adapter.StateGone, nil
}

// composerMatchers reads the input box from a visible screen, per agent
// kind. ok is false when the screen does not parse.
var composerMatchers = map[string]func(screen string) (empty, ok bool){
	"claude": claudeComposerEmpty,
	"agy":    agyComposerEmpty,
}

// ComposerEmpty reads the pane's visible screen and parses the composer.
// A kind with no matcher cannot be read, so it holds while the pane is
// focused, where the user may be typing.
func (a *Adapter) ComposerEmpty(ctx context.Context, raw string) (bool, string, error) {
	machine, _, pane, err := parseHandle(raw)
	if err != nil {
		return false, adapter.HoldDraftUnknown, err
	}
	agents, err := a.agents(ctx, machine)
	if err != nil {
		return false, adapter.HoldDraftUnknown, err
	}
	for _, item := range agents {
		if item.PaneID != pane {
			continue
		}
		match, ok := composerMatchers[item.Agent]
		if !ok {
			if item.Focused {
				return false, adapter.HoldFocused, nil
			}
			return true, "", nil
		}
		stdout, stderr, code, err := a.exec(ctx, machine, []string{"agent", "read", pane, "--source", "visible", "--format", "ansi"})
		if err != nil {
			return false, adapter.HoldDraftUnknown, err
		}
		if code != 0 {
			return false, adapter.HoldDraftUnknown, fmt.Errorf("herdr agent read: exit %d: %s", code, firstText(stderr, stdout))
		}
		empty, parsed := a.parseComposer(item.Agent, match, stdout)
		switch {
		case !parsed:
			return a.scrolledOrUnknown(ctx, machine, pane, item.Agent, item.Focused, match)
		case !empty:
			return false, adapter.HoldDraft, nil
		default:
			return true, "", nil
		}
	}
	return false, adapter.HoldDraftUnknown, nil
}

// ComposerInfo reads the unsubmitted composer text (with dim placeholder
// text removed) and tab label for handle.
func (a *Adapter) ComposerInfo(ctx context.Context, raw string) (string, string, bool, error) {
	machine, _, pane, err := parseHandle(raw)
	if err != nil {
		return "", "", false, err
	}
	agents, err := a.agents(ctx, machine)
	if err != nil {
		return "", "", false, err
	}
	for _, item := range agents {
		if item.PaneID != pane {
			continue
		}
		if _, ok := composerMatchers[item.Agent]; !ok {
			return "", "", false, nil
		}
		tabLabel := item.TabID
		if labels, lerr := a.tabLabels(ctx, machine); lerr == nil && labels[item.TabID] != "" {
			tabLabel = labels[item.TabID]
		}
		stdout, stderr, code, err := a.exec(ctx, machine, []string{"agent", "read", pane, "--source", "visible", "--format", "ansi"})
		if err != nil {
			return "", tabLabel, false, err
		}
		if code != 0 {
			return "", tabLabel, false, fmt.Errorf("herdr agent read: exit %d: %s", code, firstText(stderr, stdout))
		}
		text, ok := a.draftText(item.Agent, stdout)
		if !ok {
			// ComposerEmpty judges a scrolled pane by the box at the
			// bottom of the buffer, so the draft is read from there too.
			if recent, scrolled := a.scrolledRecent(ctx, machine, pane, item.Agent); scrolled {
				text, ok = a.draftText(item.Agent, recent)
			}
		}
		if !ok {
			return "", tabLabel, false, nil
		}
		return strings.TrimSpace(text), tabLabel, true, nil
	}
	return "", "", false, nil
}

// PostErrorResend reports whether the pane's composer currently displays
// Claude Code's post-error resend placeholder, indicating the last turn
// ended in an API error.
func (a *Adapter) PostErrorResend(ctx context.Context, raw string) (bool, error) {
	machine, _, pane, err := parseHandle(raw)
	if err != nil {
		return false, err
	}
	agents, err := a.agents(ctx, machine)
	if err != nil {
		return false, err
	}
	for _, item := range agents {
		if item.PaneID != pane {
			continue
		}
		if item.Agent != "claude" {
			return false, nil
		}
		stdout, stderr, code, err := a.exec(ctx, machine, []string{"agent", "read", pane, "--source", "visible", "--format", "ansi"})
		if err != nil {
			return false, err
		}
		if code != 0 {
			return false, fmt.Errorf("herdr agent read: exit %d: %s", code, firstText(stderr, stdout))
		}
		placeholders := a.placeholders()
		if matched, ok := dialog.ClaudeComposerPlaceholder(stdout, placeholders); ok {
			return dialog.IsPostErrorResendPlaceholder(matched), nil
		}
		if _, parsed := dialog.ClaudeComposerDraftText(stdout, placeholders); !parsed {
			if recent, scrolled := a.scrolledRecent(ctx, machine, pane, item.Agent); scrolled {
				if matched, ok := dialog.ClaudeComposerPlaceholder(recent, placeholders); ok {
					return dialog.IsPostErrorResendPlaceholder(matched), nil
				}
			}
		}
		return false, nil
	}
	return false, nil
}

// parseComposer parses the input box of screen. Known placeholder
// text counts as empty.
func (a *Adapter) parseComposer(kind string, match func(string) (bool, bool), screen string) (empty, parsed bool) {
	switch kind {
	case "claude":
		return claudeComposerEmptyWithPlaceholders(screen, a.placeholders())
	case "agy":
		return agyComposerEmptyWithPlaceholders(screen, a.placeholders())
	default:
		return match(screen)
	}
}

// scrolledOrUnknown reads the bottom of the buffer when the visible
// screen has no input box. A box there means the pane is scrolled up.
// An unfocused pane is not being read, so it is judged by the box at
// the bottom: empty delivers, text is a draft. A focused pane stays held
// (pane scrolled up) because the user may be reading the scrollback.
// With HoldScrolledPanes every scrolled pane is held, focused or not.
// A pane that is not scrolled, a missing box, or a failed read stays
// draft-unknown. The visible read already succeeded, so a failed recent
// read is not an error.
func (a *Adapter) scrolledOrUnknown(ctx context.Context, machine, pane, kind string, focused bool, match func(string) (bool, bool)) (bool, string, error) {
	stdout, ok := a.scrolledRecent(ctx, machine, pane, kind)
	if !ok {
		return false, adapter.HoldDraftUnknown, nil
	}
	empty, parsed := a.parseComposer(kind, match, stdout)
	switch {
	case !parsed:
		return false, adapter.HoldDraftUnknown, nil
	case focused || a.holdScrolledPanes():
		return false, adapter.HoldScrolled, nil
	case !empty:
		return false, adapter.HoldDraft, nil
	default:
		return true, "", nil
	}
}

// scrolledRecent reads the bottom of the buffer, but only for a pane
// whose viewport `herdr pane get` reports scrolled up. `--source recent`
// does not follow the viewport. On a pane at the bottom with no box on
// screen, a box in it is an old one from the scrollback and the real UI
// is something else, so it is not trusted. For Claude, more than
// maxBelowBox lines after its bottom rule indicates a menu or dialog
// under an old box. For agy, dialog.AgyComposerText enforces its own
// footer rules, including background-task blocks and dialog rejection.
// ok is false when the pane is not scrolled up, when herdr gives no
// scroll, or when a read fails.
func (a *Adapter) scrolledRecent(ctx context.Context, machine, pane, kind string) (string, bool) {
	out, err := a.paneCallOn(ctx, machine, "pane get", []string{"pane", "get", pane})
	if err != nil || !scrolledUp(out) {
		return "", false
	}
	recent, err := a.readPane(ctx, machine, pane, "recent")
	if err != nil {
		return "", false
	}
	if kind == "agy" {
		_, ok := dialog.AgyComposerText(recent)
		return recent, ok
	}
	return recent, dialog.LinesBelowRule(recent) <= maxBelowBox
}

// maxBelowBox is how many non-blank lines may follow the bottom rule of
// the box in a scrolled pane's recent read: Claude's status lines.
// ponytail: a dialog this short under an old box still passes, and a
// taller footer holds as draft-unknown. Replace it with a check that the
// box is the live one if either shows up.
const maxBelowBox = 4

// scrolledUp reads `herdr pane get` output: scroll.offset_from_bottom is
// above zero. A missing or null scroll is not scrolled up.
func scrolledUp(out string) bool {
	var res struct {
		Result struct {
			Pane struct {
				Scroll *struct {
					Offset int `json:"offset_from_bottom"` //nolint:tagliatelle // herdr wire format
				} `json:"scroll"`
			} `json:"pane"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		return false
	}
	scroll := res.Result.Pane.Scroll
	return scroll != nil && scroll.Offset > 0
}

// Probe reads the recent scrollback and the visible composer. A kind
// with no parser, or a read that fails, is unreadable. recent is still
// returned when only the composer cannot be read, so a scrollback hit
// can confirm the paste.
func (a *Adapter) Probe(ctx context.Context, raw, _ string) (string, string, bool, error) {
	machine, pane, kind, ok := a.probeTarget(ctx, raw)
	if !ok {
		return "", "", true, nil
	}
	recent, err := a.readPane(ctx, machine, pane, "recent")
	if err != nil {
		return "", "", true, nil
	}
	visible, err := a.readPane(ctx, machine, pane, "visible")
	if err != nil {
		return recent, "", true, nil
	}
	text, parsed := a.probeComposerText(kind, visible)
	if !parsed {
		// The composer can sit below a scrolled-up viewport: read it from
		// the bottom of the buffer, as ComposerEmpty does.
		if bottom, scrolled := a.scrolledRecent(ctx, machine, pane, kind); scrolled {
			text, parsed = a.probeComposerText(kind, bottom)
		}
	}
	if !parsed {
		return recent, "", true, nil
	}
	return recent, text, false, nil
}

// Submit presses Enter in the pane. It does not send the text again.
func (a *Adapter) Submit(ctx context.Context, raw string) error {
	machine, _, pane, err := parseHandle(raw)
	if err != nil {
		return fmt.Errorf("submit enter: %w", err)
	}
	_, err = a.paneCallOn(ctx, machine, "pane send-keys", []string{"pane", "send-keys", pane, "enter"})
	if err != nil {
		return fmt.Errorf("submit enter: %w", err)
	}
	return nil
}

func (a *Adapter) probeTarget(ctx context.Context, raw string) (machine, pane, kind string, ok bool) {
	machine, _, pane, err := parseHandle(raw)
	if err != nil {
		return "", "", "", false
	}
	agents, err := a.agents(ctx, machine)
	if err != nil {
		return "", "", "", false
	}
	for _, item := range agents {
		if item.PaneID == pane {
			return machine, pane, item.Agent, true
		}
	}
	return "", "", "", false
}

func (a *Adapter) readPane(ctx context.Context, machine, pane, source string) (string, error) {
	return a.paneCallOn(ctx, machine, "agent read", []string{"agent", "read", pane, "--source", source})
}

func (a *Adapter) probeComposerText(kind, screen string) (string, bool) {
	return a.draftText(kind, screen)
}

func (a *Adapter) draftText(kind, screen string) (string, bool) {
	switch kind {
	case "claude":
		return dialog.ClaudeComposerDraftText(screen, a.placeholders())
	case "agy":
		return dialog.AgyComposerDraftText(screen, a.placeholders())
	default:
		return "", false
	}
}

func claudeComposerEmpty(screen string) (empty, ok bool) {
	return dialog.ClaudeComposerEmpty(screen, DefaultComposerPlaceholders)
}

func claudeComposerEmptyWithPlaceholders(screen string, placeholders []string) (empty, ok bool) {
	return dialog.ClaudeComposerEmpty(screen, placeholders)
}

func agyComposerEmpty(screen string) (empty, ok bool) {
	return dialog.AgyComposerEmpty(screen, DefaultComposerPlaceholders)
}

func agyComposerEmptyWithPlaceholders(screen string, placeholders []string) (empty, ok bool) {
	return dialog.AgyComposerEmpty(screen, placeholders)
}

func stripANSI(s string) string {
	return dialog.StripANSI(s)
}

// Deliver runs `herdr agent prompt` and does not wait for the agent to finish.
func (a *Adapter) Deliver(ctx context.Context, raw, text string) (adapter.Result, error) {
	machine, _, pane, err := parseHandle(raw)
	if err != nil {
		return adapter.ResultFailed, err
	}
	stdout, stderr, code, err := a.exec(ctx, machine, []string{"agent", "prompt", pane, text})
	if err != nil {
		return adapter.ResultFailed, err
	}
	return mapPrompt(code, stdout, stderr), nil
}

// SelfTest requires `herdr agent list` to return a parseable agent list.
func (a *Adapter) SelfTest(ctx context.Context) error {
	if _, err := a.agents(ctx, localMachine); err != nil {
		return fmt.Errorf("herdr agent list: %w", err)
	}
	return nil
}

// RunLive executes herdr. AGENTBUS_HERDR, when set, is the binary.
// Cancelling ctx kills herdr and the ssh it may have started.
func RunLive(ctx context.Context, args []string) (string, string, int, error) {
	return runHerdr(ctx, herdrBinary(""), args)
}

// herdrBinary is configured, else AGENTBUS_HERDR, else the name on PATH.
func herdrBinary(configured string) string {
	return herdrBinaryEnv(configured, nil)
}

func herdrBinaryEnv(configured string, env []string) string {
	if configured != "" {
		return configured
	}
	if len(env) > 0 {
		pathVal := ""
		for _, kv := range env {
			k, v, ok := strings.Cut(kv, "=")
			if !ok {
				continue
			}
			if k == "AGENTBUS_HERDR" && v != "" {
				return v
			}
			if k == "PATH" {
				pathVal = v
			}
		}
		for _, dir := range filepath.SplitList(pathVal) {
			if dir == "" {
				dir = "."
			}
			candidate := filepath.Join(dir, "herdr")
			if info, err := os.Stat(candidate); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
				return candidate
			}
		}
	}
	if bin := os.Getenv("AGENTBUS_HERDR"); bin != "" {
		return bin
	}
	return "herdr"
}

func runHerdr(ctx context.Context, bin string, args []string) (string, string, int, error) {
	return runHerdrEnv(ctx, nil, bin, args)
}

func runHerdrEnv(ctx context.Context, env []string, bin string, args []string) (string, string, int, error) {
	res, err := remotecall.RunEnv(ctx, env, bin, args...)
	if err != nil {
		return "", "", -1, fmt.Errorf("run herdr: %w", err)
	}
	return res.Stdout, res.Stderr, res.Code, nil
}

type listedAgent struct {
	PaneID  string `json:"pane_id"` //nolint:tagliatelle // herdr wire format
	TabID   string `json:"tab_id"`  //nolint:tagliatelle // herdr wire format
	Agent   string `json:"agent"`
	Status  string `json:"agent_status"`   //nolint:tagliatelle // herdr wire format
	Title   string `json:"terminal_title"` //nolint:tagliatelle // herdr wire format
	Focused bool   `json:"focused"`
	// StateSeq is herdr's state_change_seq.
	StateSeq int64 `json:"state_change_seq"` //nolint:tagliatelle // herdr wire format
	Session  struct {
		Value string `json:"value"`
	} `json:"agent_session"` //nolint:tagliatelle // herdr wire format
}

func (a *Adapter) agents(ctx context.Context, machine string) ([]listedAgent, error) {
	stdout, stderr, code, err := a.exec(ctx, machine, []string{"agent", "list"})
	if err != nil {
		return nil, err
	}
	if code != 0 {
		return nil, fmt.Errorf("exit %d: %s", code, firstText(stderr, stdout))
	}
	var env struct {
		Result struct {
			Agents []listedAgent `json:"agents"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(stdout), &env); err != nil {
		return nil, fmt.Errorf("decode agent list: %w", err)
	}
	return env.Result.Agents, nil
}

// ProcessInfo is a pane's process group from `herdr pane process-info`.
type ProcessInfo struct {
	ShellPID                 int                 `json:"shell_pid"`                   //nolint:tagliatelle // herdr wire format
	ForegroundProcessGroupID int                 `json:"foreground_process_group_id"` //nolint:tagliatelle // herdr wire format
	ForegroundProcesses      []ForegroundProcess `json:"foreground_processes"`        //nolint:tagliatelle // herdr wire format
}

// ForegroundProcess is one process in a pane's foreground process group.
type ForegroundProcess struct {
	PID  int      `json:"pid"`
	Name string   `json:"name"`
	Argv []string `json:"argv"`
	Cwd  string   `json:"cwd"`
}

// ForegroundPIDs are the pids of the foreground processes, in herdr's
// order.
func (p ProcessInfo) ForegroundPIDs() []int {
	out := make([]int, 0, len(p.ForegroundProcesses))
	for _, fp := range p.ForegroundProcesses {
		if fp.PID > 0 {
			out = append(out, fp.PID)
		}
	}
	return out
}

// ProcessInfo runs `herdr pane process-info --pane <pane>` on the local
// server.
func (a *Adapter) ProcessInfo(ctx context.Context, pane string) (ProcessInfo, error) {
	return a.processInfoOn(ctx, localMachine, pane)
}

// AtShell reports whether the pane's shell has the foreground: the
// foreground process group is the shell's. When herdr does not name the
// shell, every foreground process must be a shell by name.
func (p ProcessInfo) AtShell() bool {
	if p.ShellPID > 0 {
		return p.ForegroundProcessGroupID == p.ShellPID
	}
	if len(p.ForegroundProcesses) == 0 {
		return false
	}
	for _, fp := range p.ForegroundProcesses {
		if !procinfo.IsShell(procinfo.Process{PID: fp.PID, Name: fp.Name, Argv: fp.Argv}) {
			return false
		}
	}
	return true
}

func (a *Adapter) processInfoOn(ctx context.Context, machine, pane string) (ProcessInfo, error) {
	stdout, stderr, code, err := a.exec(ctx, machine, []string{"pane", "process-info", "--pane", pane})
	if err != nil {
		return ProcessInfo{}, err
	}
	if code != 0 {
		return ProcessInfo{}, fmt.Errorf("herdr pane process-info %s: exit %d: %s", pane, code, firstText(stderr, stdout))
	}
	var env struct {
		Result struct {
			ProcessInfo *ProcessInfo `json:"process_info"` //nolint:tagliatelle // herdr wire format
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(stdout), &env); err != nil {
		return ProcessInfo{}, fmt.Errorf("decode pane process-info: %w", err)
	}
	if env.Result.ProcessInfo == nil {
		return ProcessInfo{}, fmt.Errorf("herdr pane process-info %s: no process_info in the reply", pane)
	}
	return *env.Result.ProcessInfo, nil
}

func (a *Adapter) tabLabels(ctx context.Context, machine string) (map[string]string, error) {
	stdout, stderr, code, err := a.exec(ctx, machine, []string{"tab", "list"})
	if err != nil {
		return nil, err
	}
	if code != 0 {
		return nil, fmt.Errorf("exit %d: %s", code, firstText(stderr, stdout))
	}
	var env struct {
		Result struct {
			Tabs []struct {
				TabID string `json:"tab_id"` //nolint:tagliatelle // herdr wire format
				Label string `json:"label"`
			} `json:"tabs"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(stdout), &env); err != nil {
		return nil, fmt.Errorf("decode tab list: %w", err)
	}
	labels := make(map[string]string, len(env.Result.Tabs))
	for _, tab := range env.Result.Tabs {
		labels[tab.TabID] = tab.Label
	}
	return labels, nil
}

// exec runs one herdr call on machine. Every call path goes through it.
// A call to another machine runs as `herdr --machine <machine> <args>`
// under Timeout, and a failure that means the machine cannot be reached
// is a *remotecall.UnreachableError. Other failures are herdr's, as for
// a local call.
func (a *Adapter) exec(ctx context.Context, machine string, args []string) (string, string, int, error) {
	if machine == localMachine {
		return a.run(ctx, args)
	}
	sockets := a.resolveSockets(ctx)
	firstSock := ""
	if len(sockets) > 0 {
		firstSock = sockets[0]
	}
	stdout, stderr, code, err := a.execWithSocket(ctx, machine, firstSock, args)
	if ue := remotecall.AsUnreachable(err); ue != nil {
		if remotecall.IsAuthLocked(ue) && len(sockets) > 1 {
			nextSock := sockets[1]
			stdout2, stderr2, code2, err2 := a.execWithSocket(ctx, machine, nextSock, args)
			if ue2 := remotecall.AsUnreachable(err2); ue2 != nil {
				if remotecall.IsAuthLocked(ue2) {
					ue2.Cause = remotecall.AuthLockedCause(nextSock)
				}
				return stdout2, stderr2, code2, fmt.Errorf("herdr %s: %w", strings.Join(args[:min(2, len(args))], " "), ue2)
			}
			if err2 == nil {
				a.logf("ssh to %s succeeded with fallback agent socket %s (after %s failed)", machine, nextSock, firstSock)
			}
			return stdout2, stderr2, code2, err2 //nolint:wrapcheck // a start failure is a's own Exec error, as for a local call
		}
		if remotecall.IsAuthLocked(ue) && firstSock != "" {
			ue.Cause = remotecall.AuthLockedCause(firstSock)
		}
		return stdout, stderr, code, fmt.Errorf("herdr %s: %w", strings.Join(args[:min(2, len(args))], " "), ue)
	}
	return stdout, stderr, code, err //nolint:wrapcheck // a start failure is a's own Exec error, as for a local call
}

func (a *Adapter) execWithSocket(ctx context.Context, machine, sock string, args []string) (string, string, int, error) {
	run := func(c context.Context, callArgs []string) (string, string, int, error) {
		return a.runWithSocket(c, sock, callArgs)
	}
	return remotecall.OnHerdrMachine(ctx, run, remotecall.HerdrProbe(run, machine), machine, a.timeout(), args) //nolint:wrapcheck // caller wraps UnreachableError; start failures stay unwrapped
}

func (a *Adapter) runWithSocket(ctx context.Context, sock string, args []string) (string, string, int, error) {
	env := a.envForSocket(sock)
	if a.RunEnv != nil {
		return a.RunEnv(ctx, env, args)
	}
	if a.Run != nil {
		return a.Run(ctx, args)
	}
	return runHerdrEnv(ctx, env, herdrBinaryEnv(a.herdrPath(), env), args)
}

func (a *Adapter) resolveSockets(ctx context.Context) []string {
	if a.AgentSockets != nil {
		return a.AgentSockets(ctx)
	}
	return remotecall.ResolveAgentSockets(ctx, remotecall.AgentSocketOptions{
		Configured: a.sshAgentSocket(),
		Env:        a.Env,
	})
}

func (a *Adapter) envForSocket(sock string) []string {
	if sock == "" && len(a.Env) == 0 {
		return nil
	}
	base := a.Env
	if base == nil || (a.RunEnv == nil && !hasEnvKey(base, "PATH")) {
		base = os.Environ()
	}
	if sock == "" {
		return base
	}
	out := make([]string, 0, len(base)+1)
	replaced := false
	for _, entry := range base {
		if k, _, ok := strings.Cut(entry, "="); ok && k == "SSH_AUTH_SOCK" {
			out = append(out, "SSH_AUTH_SOCK="+sock)
			replaced = true
			continue
		}
		out = append(out, entry)
	}
	if !replaced {
		out = append(out, "SSH_AUTH_SOCK="+sock)
	}
	return out
}

func (a *Adapter) logf(format string, args ...any) {
	if a.Log != nil {
		a.Log(format, args...)
	}
}

func (a *Adapter) run(ctx context.Context, args []string) (string, string, int, error) {
	if a.Run != nil {
		return a.Run(ctx, args)
	}
	path := a.herdrPath()
	if len(a.Env) > 0 {
		return runHerdrEnv(ctx, herdrChildEnv(a.Env), herdrBinaryEnv(path, a.Env), args)
	}
	return runHerdr(ctx, herdrBinary(path), args)
}

func hasEnvKey(env []string, key string) bool {
	for _, entry := range env {
		if k, _, ok := strings.Cut(entry, "="); ok && k == key {
			return true
		}
	}
	return false
}

func herdrChildEnv(env []string) []string {
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok && k == "PATH" {
			base := os.Environ()
			out := make([]string, 0, len(base)+1)
			replaced := false
			for _, entry := range base {
				if ek, _, ok := strings.Cut(entry, "="); ok && ek == "PATH" {
					out = append(out, "PATH="+v)
					replaced = true
					continue
				}
				out = append(out, entry)
			}
			if !replaced {
				out = append(out, "PATH="+v)
			}
			return out
		}
	}
	return nil
}

func (a *Adapter) timeout() time.Duration {
	a.mu.RLock()
	d := a.Timeout
	a.mu.RUnlock()
	if d > 0 {
		return d
	}
	return DefaultTimeout
}

func mapStatus(kind, status string) adapter.State {
	if kind == "" && status == "" {
		return adapter.StateNoAgent
	}
	switch status {
	case "idle":
		return adapter.StateIdle
	case "working":
		return adapter.StateWorking
	case "blocked":
		return adapter.StateBlocked
	case "done":
		return adapter.StateDone
	case "unknown":
		return adapter.StateUnknown
	default:
		return adapter.StateUnknown
	}
}

func mapPrompt(code int, stdout, stderr string) adapter.Result {
	if code == 0 {
		return adapter.ResultAccepted
	}
	text := stderr + "\n" + stdout
	if strings.Contains(text, "agent_blocked") || strings.Contains(text, "agent_prompt_stalled") || strings.Contains(text, "timeout") {
		return adapter.ResultRefusedRetryable
	}
	return adapter.ResultFailed
}

func handle(machine, session, pane string) string {
	return hubcall.Handle(machine, session, pane)
}

func parseHandle(raw string) (machine, session, pane string, err error) {
	return hubcall.ParseHandle(raw) //nolint:wrapcheck // the shared parser's message names the handle
}

func envValue(env []string, key string) string {
	for _, entry := range env {
		name, value, ok := strings.Cut(entry, "=")
		if ok && name == key {
			return value
		}
	}
	return ""
}

func firstText(stderr, stdout string) string {
	if strings.TrimSpace(stderr) != "" {
		return strings.TrimSpace(stderr)
	}
	return strings.TrimSpace(stdout)
}
