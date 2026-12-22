// Package daemon is the agentbus server. It owns the socket and the state directory.
package daemon

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/chorong-sh/chorong/agentbus/internal/adapter"
	"github.com/chorong-sh/chorong/agentbus/internal/config"
	"github.com/chorong-sh/chorong/agentbus/internal/eventlog"
	"github.com/chorong-sh/chorong/agentbus/internal/hibernate"
	"github.com/chorong-sh/chorong/agentbus/internal/jobs"
	"github.com/chorong-sh/chorong/agentbus/internal/lastturn"
	"github.com/chorong-sh/chorong/agentbus/internal/lease"
	"github.com/chorong-sh/chorong/agentbus/internal/leasecache"
	"github.com/chorong-sh/chorong/agentbus/internal/mailbox"
	"github.com/chorong-sh/chorong/agentbus/internal/paths"
	"github.com/chorong-sh/chorong/agentbus/internal/registry"
	"github.com/chorong-sh/chorong/pkg/notify"
	"github.com/chorong-sh/chorong/pkg/procinfo"
	"github.com/chorong-sh/chorong/pkg/version"
)

// Config chooses daemon behavior that the skeleton left open.
type Config struct {
	// RetentionDays is how many daily log files to keep. Zero uses the default.
	RetentionDays int
	// Adapters identify callers and report liveness. Empty means nobody can register.
	Adapters []adapter.Adapter
	// PollInterval is how often the daemon refreshes adapter inventories.
	// Zero uses two seconds. Names do not expire on this timer.
	PollInterval time.Duration
	// InlineBytes is the largest body pasted in full. Zero uses the default.
	// A longer or unsafe body is stored and delivered as a preview.
	InlineBytes int
	// HubCaller checks the caller handle of a request on the hub socket
	// and returns it. Nil means the daemon does not listen on the hub
	// socket.
	HubCaller func(handle string) (string, error)
	// Now is the lease clock. Nil uses time.Now.
	Now func() time.Time
	// LeaseTiming is the soft-deadline timing. Zero fields use the
	// defaults. Its Takeover is lease_takeover: takeovers are carried out
	// only when it is lease.TakeoverOn, and only logged otherwise.
	LeaseTiming lease.Timing
	// LeaseNotify are bus names (or handles) sent a message when the
	// daemon decides a would-take-over or carries out a real takeover.
	LeaseNotify []string
	// LeaseTicks, when not nil, drives the soft-deadline checks instead
	// of a ticker at LeaseTiming.Interval.
	LeaseTicks <-chan time.Time
	// Notify, when not nil, tells the user that a checkout needs adopt
	// after a takeover, or that a queued pause was granted. It runs on
	// the lease watcher or a request and must not block for long.
	Notify func(text string)
	// Waker relaunches a hibernated agent when a message is delivered
	// to it or `agentbus wake` names it. Nil holds such messages as
	// hibernated.
	Waker mailbox.Waker
	// WakeModel and WakeModelByName choose the model a woken agent
	// resumes on.
	WakeModel       string
	WakeModelByName []config.WakeModelRule
	// WakeTimeout is how long wake and restart wait for the relaunched
	// agent. Zero uses hibernate.DefaultWakeTimeout.
	WakeTimeout time.Duration
	// HibernateExempt are names, handles, or globs never stopped by
	// hibernate or restart.
	HibernateExempt []string
	// RestartLaunch and RestartPrompt configure `agentbus restart --fresh`.
	RestartLaunch []config.RestartLaunchRule
	RestartPrompt string
	// RestartPanes, RestartClock, RestartProcs, and RestartCwd override
	// the dependencies used by `agentbus restart` in tests.
	RestartPanes hibernate.RestartPanes
	RestartClock hibernate.Clock
	RestartProcs func(context.Context) ([]procinfo.Process, error)
	RestartCwd   procinfo.CwdFunc
	// HibernatePolicy, when not nil, makes the memory-pressure
	// hibernation policy from the daemon's own hibernate ops. Serve runs
	// it on PolicyTicks, or every PolicyInterval.
	HibernatePolicy func(hibernate.Bus) *hibernate.Policy
	PolicyInterval  time.Duration
	PolicyTicks     <-chan time.Time
	// SocketTicks, when not nil, drives the check that this process
	// still owns the socket it bound. Nil uses a one-minute ticker. A
	// socket whose inode changed makes Serve log a stop and return.
	SocketTicks <-chan time.Time
	// LastTurn, when not nil, bounds the idle time of an agent the
	// daemon has not seen change state, such as after a restart.
	LastTurn hibernate.LastTurnFunc
	// ListLivenessMaxAge is how old list's cached liveness may get
	// before a list starts a background refresh. Zero uses
	// registry.DefaultListMaxAge.
	ListLivenessMaxAge time.Duration
	// PasteBound is how long one paste may run after shutdown starts.
	// Zero uses five seconds. The paste is not canceled when Serve's
	// context ends; this bound is.
	PasteBound time.Duration
	// HoldNoticeAfter is how long a held message waits before one notice
	// to its sender. Nil uses 10 minutes. A pointer to zero sends none.
	HoldNoticeAfter *time.Duration
	// GoneAfter is how long a message to a raw pane handle waits after
	// the pane is gone before it expires. Nil uses one hour.
	GoneAfter *time.Duration
	// Transcript reads an agent's transcript turns for post-delivery
	// verification. Nil disables transcript verification.
	Transcript func(adapter.Agent) ([]lastturn.Turn, bool)
	// VerifyDeliveryWithin bounds post-delivery transcript verification.
	// Nil uses 60s; zero disables it.
	VerifyDeliveryWithin *time.Duration
	// AuthErrorPatterns identify an assistant auth-error reply. Nil uses
	// mailbox defaults.
	AuthErrorPatterns []string
	// StaleComposerAfter is how long unchanged composer text holds a
	// message before notifying the sender once per tab.
	StaleComposerAfter *time.Duration
	// HibernateWarnWithin is how recent a delivery must be for
	// hibernating its agent to log a warning. Nil means 60s; a pointer
	// to zero turns the warning off.
	HibernateWarnWithin *time.Duration
	// Jobs is the jobs config: per-kind behavior and the heartbeat
	// timeout.
	Jobs jobs.Config
	// JobTicks, when not nil, drives the heartbeat and reconcile checks
	// instead of a ticker every 15 seconds.
	JobTicks <-chan time.Time
	// JobHook runs a kind's reconcile argv. Nil runs none, so every lost
	// outward job goes to the user through Notify.
	JobHook jobs.Hook
	// JobHold, when not nil, is a hold besides the pause file, such as
	// the user's decide status.
	JobHold func() (bool, string)
	// JobPolicy is the user's gate policy. The zero policy asks for
	// every kind.
	JobPolicy jobs.Policy
	// JobDecider files and reads the ask gate's decide items. Nil
	// leaves every gated job waiting.
	JobDecider jobs.Decider
	// JobStatus, when not nil, gets the jobs status view, one row per
	// machine, when it changes and at most once per Jobs.StatusInterval.
	JobStatus jobs.StatusSink
	// DialogRules are extra regex rules for dialog detection.
	DialogRules []config.DialogRule
	// DialogsParallel bounds concurrent screen reads in op dialogs. Zero uses 8.
	DialogsParallel int
	// DialogsReadTimeout bounds each screen read in op dialogs. Zero uses 3s.
	DialogsReadTimeout time.Duration
	// DialogNotifier receives a dialog_waiting event when a dialog stays
	// open on an agent pane for DialogRelayAfter. Nil or notify.Nop turns
	// the dialog watcher off.
	DialogNotifier notify.Notifier
	// DialogRelayAfter is how long a dialog stays open before a
	// notification is sent. Zero uses DefaultDialogRelayAfter.
	DialogRelayAfter time.Duration
	// DialogRelayTicks, when not nil, drives the dialog watcher instead of
	// a ticker every 30 seconds.
	DialogRelayTicks <-chan time.Time
	// DialogRelayLog receives the dialog watcher's log lines. Nil logs nothing.
	DialogRelayLog func(format string, args ...any)
	// ExpectReplySenders are sender names, handles, or globs whose
	// delivered messages expect a reply unless already replied to.
	ExpectReplySenders []string
	// Services configures send-only systemd user units that may send under a
	// registered bus name on the daemon's own machine.
	Services []config.ServiceConfig
	// Machine is this daemon's machine name for service:<machine>/<unit>
	// handles. Empty uses "local".
	Machine string
	// ServiceCgroup, ServicePeerUID, and ServiceUnitLiveness override
	// Linux /proc/<pid>/cgroup, SO_PEERCRED UID, and systemctl probing in tests.
	ServiceCgroup       func(pid int) (string, error)
	ServicePeerUID      func(pid int) (uid int, ok bool)
	ServiceUnitLiveness func(ctx context.Context, unit string) string
	// Revision overrides the VCS revision reported on ping replies.
	// Empty uses version.ReadInfo().Revision().
	Revision string
	// Ready, when not nil, is closed once Serve has bound its sockets and is
	// ready to accept connections.
	Ready chan<- struct{}
	// Reload, when not nil, re-reads and validates configuration and returns
	// the prepared LiveConfig and ReloadResult. On any error, nothing is
	// applied and the daemon keeps its previous config.
	Reload func(ctx context.Context) (LiveConfig, ReloadResult, error)
	// ReloadSignals, when not nil, triggers a config reload whenever signaled
	// (such as from SIGHUP).
	ReloadSignals <-chan struct{}
}

// ProtocolVersion is the request format a hub-socket client must speak.
// A client on another machine may run a different agentbus build.
// Version 2 added the streaming log op.
const ProtocolVersion = 2

// Request is one client call. The daemon stamps identity from Env, or,
// on the hub socket, from Handle.
type Request struct {
	Op      string   `json:"op"`
	Name    string   `json:"name,omitempty"`
	When    string   `json:"when,omitempty"`
	To      string   `json:"to,omitempty"`
	Query   string   `json:"query,omitempty"`
	Body    string   `json:"body,omitempty"`
	Env     []string `json:"env,omitempty"`
	TTL     string   `json:"ttl,omitempty"`
	Wait    bool     `json:"wait,omitempty"`
	Session string   `json:"session,omitempty"`
	// Protocol is the client's ProtocolVersion. The hub socket needs it.
	Protocol int `json:"protocol,omitempty"`
	// Handle is the caller on another machine. The hub socket needs it
	// and ignores Env.
	Handle string `json:"handle,omitempty"`
	// Since, MsgID, Event, and Name filter the log op. Since is RFC3339.
	Since string `json:"since,omitempty"`
	MsgID string `json:"msg,omitempty"`
	Event string `json:"event,omitempty"`
	// Follow keeps a log stream open for new events.
	Follow bool `json:"follow,omitempty"`
	// Lease carries the arguments of the lease-* ops.
	Lease *lease.Args `json:"lease,omitempty"`
	// Jobs carries the arguments of the jobs-* ops.
	Jobs *jobs.Args `json:"jobs,omitempty"`
	// Hibernate carries the arguments of the hibernate-* ops.
	Hibernate *hibernate.Args `json:"hibernate,omitempty"`
	// Restart carries the arguments of op restart.
	Restart *RestartArgs `json:"restart,omitempty"`
	// Fresh makes list probe liveness now instead of answering from
	// the cache. A daemon that predates it always probes.
	Fresh bool `json:"fresh,omitempty"`
	// Machine makes a wake's Name a herdr pane id on that machine.
	Machine string `json:"machine,omitempty"`
	// Model overrides wake_model for a single wake.
	Model string `json:"model,omitempty"`
	// CallerPane is the herdr pane id of the CLI running wake, so the
	// daemon detects an in-pane wake instead of typing into it.
	CallerPane string `json:"callerPane,omitempty"`
	// ClientID is the caller's retry key for send and reply.
	ClientID string `json:"clientId,omitempty"`
	// IDs are the message or client ids of op status-report.
	IDs []string `json:"ids,omitempty"`
	// LogName is the recipient named in a lost-reply hint. It is not sent.
	LogName string `json:"-"`
	// Events are client log lines for op log-append.
	// Origin on each line is ignored; the daemon records origin client.
	Events []ClientEvent `json:"events,omitempty"`
	// Reason, DryRun, and Force are for op replay.
	Reason string `json:"reason,omitempty"`
	DryRun bool   `json:"dryRun,omitempty"`
	Force  bool   `json:"force,omitempty"`
	// OlderThan, Reasons, NotReasons, From, ExpectReply, DialogRules,
	// Timeout, DialogsParallel, and DialogsReadTimeout support send
	// --expect-reply and the held, asks, and dialogs ops.
	OlderThan          string              `json:"olderThan,omitempty"`
	Reasons            []string            `json:"reasons,omitempty"`
	NotReasons         []string            `json:"notReasons,omitempty"`
	From               string              `json:"from,omitempty"`
	ExpectReply        bool                `json:"expectReply,omitempty"`
	DialogRules        []config.DialogRule `json:"dialogRules,omitempty"`
	Timeout            string              `json:"timeout,omitempty"`
	DialogsParallel    int                 `json:"dialogsParallel,omitempty"`
	DialogsReadTimeout string              `json:"dialogsReadTimeout,omitempty"`
	// RedactBodies replaces message bodies with "[redacted]" in thread replies.
	RedactBodies bool `json:"redactBodies,omitempty"`
}

// ClientEvent is one log line a client asks the daemon to append.
// A non-zero Time is kept. Origin is not trusted.
type ClientEvent struct {
	Time        time.Time `json:"time,omitempty"`
	Event       string    `json:"event"`
	Actor       string    `json:"actor"`
	Name        string    `json:"name,omitempty"`
	MsgID       string    `json:"msg,omitempty"`
	Detail      string    `json:"detail,omitempty"`
	Reason      string    `json:"reason,omitempty"`
	TargetState string    `json:"targetState,omitempty"`
	Resolved    string    `json:"resolved,omitempty"`
	Origin      string    `json:"origin,omitempty"`
}

// bypassPreview is how many bytes of a SendMessage body a bypass event keeps.
const bypassPreview = 200

// AgentRow is one list or search result. An empty Name means the bus
// did not assign a logical name.
type AgentRow struct {
	Name      string `json:"name,omitempty"`
	When      string `json:"when,omitempty"`
	Liveness  string `json:"liveness,omitempty"`
	Transport string `json:"transport,omitempty"`
	Handle    string `json:"handle,omitempty"`
	Label     string `json:"label,omitempty"`
	Title     string `json:"title,omitempty"`
	// LivenessAge is how many seconds ago list observed Liveness. Nil
	// means never, or a daemon that predates it.
	LivenessAge *int64 `json:"liveness_age,omitempty"` //nolint:tagliatelle // list --json prints it as liveness_age
}

// NameRecord is one registered name returned to the client.
type NameRecord struct {
	Name   string `json:"name"`
	Handle string `json:"handle"`
	When   string `json:"when,omitempty"`
}

// Response is the daemon's reply to one request.
type Response struct {
	OK     bool         `json:"ok"`
	Error  string       `json:"error,omitempty"`
	Name   string       `json:"name,omitempty"`
	Handle string       `json:"handle,omitempty"`
	Names  []NameRecord `json:"names,omitempty"`
	Rows   []AgentRow   `json:"rows,omitempty"`
	State  string       `json:"state,omitempty"`
	// Duplicate is true when send or reply absorbed a repeated client id.
	Duplicate bool   `json:"duplicate,omitempty"`
	Text      string `json:"text,omitempty"`
	// Protocol is the daemon's ProtocolVersion on hub-socket replies.
	Protocol int `json:"protocol,omitempty"`
	// End marks the last reply of a log stream that does not follow.
	End bool `json:"end,omitempty"`
	// Lease is the answer to a lease-* op.
	Lease *lease.Reply `json:"lease,omitempty"`
	// Jobs is the answer to a jobs-* op.
	Jobs *jobs.Reply `json:"jobs,omitempty"`
	// Hibernate is the answer to a hibernate-* op.
	Hibernate *hibernate.Reply `json:"hibernate,omitempty"`
	// Restart is the answer to op restart.
	Restart *RestartReply `json:"restart,omitempty"`
	// Wake is the resume command for an in-place wake (State == WakeInPlace).
	Wake *hibernate.WakeExec `json:"wake,omitempty"`
	// Unreachable is set when a stored send is held because the transport
	// cannot be reached. The CLI exits 3.
	Unreachable bool `json:"unreachable,omitempty"`
	// AnonHerdr is set when HERDR_PANE_ID was set and herdr could not
	// identify the pane.
	AnonHerdr bool `json:"anonHerdr,omitempty"`
	// Transport lists live "name transport unreachable: reason" lines
	// from op transport-status. Empty means every adapter answered.
	Transport []string `json:"transport,omitempty"`
	// Reports answers op status-report, one per requested id, in order.
	Reports []mailbox.Report `json:"reports,omitempty"`
	// Released is the number of held messages released by op release-held.
	Released int `json:"released,omitempty"`
	// Replayed are the messages replayed (or matched in dry-run) by op replay.
	Replayed []mailbox.ReplayEntry `json:"replayed,omitempty"`
	// HeldMessages answers op held.
	HeldMessages []mailbox.HeldMessage `json:"heldMessages,omitempty"`
	// Asks answers op asks.
	Asks []mailbox.Ask `json:"asks,omitempty"`
	// Dialogs answers op dialogs.
	Dialogs []DialogEntry `json:"dialogs,omitempty"`
	// DialogsResult carries scan metadata for op dialogs.
	DialogsResult *DialogsResult `json:"dialogsResult,omitempty"`
	// Revision is the running daemon's VCS revision, returned by op ping.
	Revision string `json:"revision,omitempty"`
	// Reload is the answer to op reload-config.
	Reload *ReloadResult `json:"reload,omitempty"`
}

// Serve listens on dirs.SocketPath until ctx is cancelled. It creates
// dirs.StateDir so registry, queue, and log state have a place that
// survives a later start. The daemon is the only writer of the event log.
func Serve(ctx context.Context, dirs paths.Dirs, cfg Config) (err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	unlock, err := lockDaemon(dirs)
	if err != nil {
		return err
	}
	defer unlock()
	lg := eventlog.Open(dirs.StateDir)
	lg.RetentionDays = cfg.RetentionDays
	srv, err := newServer(ctx, dirs.StateDir, cfg, lg)
	if err != nil {
		return err
	}
	srv.leaseCache = leasecache.Cache{Dir: dirs.LeaseCacheDir()}
	started := false
	stopDetail := "shutdown"
	defer func() {
		if !started {
			return
		}
		stopErr := lg.Append(eventlog.Event{
			Event:  eventlog.EventStop,
			Actor:  "daemon",
			Detail: stopDetail,
		})
		if stopErr != nil && err == nil {
			err = fmt.Errorf("log stop: %w", stopErr)
		}
	}()
	pid := os.Getpid()
	pidPath := filepath.Join(dirs.StateDir, "daemon.pid")
	if err := os.WriteFile(pidPath, []byte(strconv.Itoa(pid)+"\n"), 0o600); err != nil {
		return fmt.Errorf("record daemon pid: %w", err)
	}
	defer removePIDFile(pidPath, pid)
	socks, err := bindSockets(dirs, cfg, srv)
	if err != nil {
		return err
	}
	defer closeSockets(socks)
	if err := lg.Append(eventlog.Event{
		Event:  eventlog.EventStart,
		Actor:  "daemon",
		Detail: "listening; lease_takeover=" + string(srv.live.Load().timing.Takeover),
	}); err != nil {
		return fmt.Errorf("log start: %w", err)
	}
	started = true

	sockTicks, stopSockTicks := tickerOr(cfg.SocketTicks, time.Minute)
	defer stopSockTicks()
	// The polls and lease checks end, and are waited for, before Serve
	// logs stop, so an inventory poll cut short by shutdown does not
	// write the state dir after Serve returns.
	var watching sync.WaitGroup
	var reloadWG sync.WaitGroup
	watchCtx, stopWatching := context.WithCancel(ctx)
	if cfg.LeaseTicks == nil {
		srv.leaseIntervalCh = make(chan time.Duration, 1)
	}
	srv.initManagedLoops(watchCtx, cfg)
	defer func() {
		stopWatching()
		reloadWG.Wait()
		srv.stopManagedLoops()
		watching.Wait()
	}()
	startWatchers(watchCtx, &watching, srv, cfg, cfg.LeaseTicks, sockTicks, socks, func() {
		stopDetail = "socket rebound"
		cancel()
	})
	if cfg.ReloadSignals != nil {
		reloadWG.Add(1)
		go func() {
			defer reloadWG.Done()
			srv.watchReloadSignals(watchCtx, cfg.ReloadSignals)
		}()
	}
	if cfg.Ready != nil {
		close(cfg.Ready)
	}
	return srv.serve(ctx, socks[0].ln, hubListener(socks))
}

// tickerOr returns ticks, or a new ticker's channel when ticks is nil.
// The stop function releases a ticker this function created.
func tickerOr(ticks <-chan time.Time, every time.Duration) (<-chan time.Time, func()) {
	if ticks != nil {
		return ticks, func() {}
	}
	ticker := time.NewTicker(every)
	return ticker.C, ticker.Stop
}

// bindSockets listens on the daemon socket and, when a hub caller is
// configured, the hub socket. The caller closes every returned socket.
func bindSockets(dirs paths.Dirs, cfg Config, srv *server) ([]socketFile, error) {
	sock, err := listen(dirs.SocketPath)
	if err != nil {
		return nil, err
	}
	if cfg.HubCaller == nil || dirs.HubSocketPath == "" {
		return []socketFile{sock}, nil
	}
	hub, err := listen(dirs.HubSocketPath)
	if err != nil {
		sock.close()
		return nil, err
	}
	srv.hubCaller = cfg.HubCaller
	return []socketFile{sock, hub}, nil
}

func closeSockets(socks []socketFile) {
	for i := len(socks) - 1; i >= 0; i-- {
		socks[i].close()
	}
}

func hubListener(socks []socketFile) net.Listener {
	if len(socks) < 2 {
		return nil
	}
	return socks[1].ln
}

// startWatchers runs the polls, the lease check, the socket-inode check,
// and the job heartbeat, reconcile, and ask gate checks until ctx ends.
// The dialog relay and hibernation policy run under managed loops so they can
// be reconfigured on a live config reload.
func startWatchers(ctx context.Context, watching *sync.WaitGroup, srv *server, cfg Config, leaseTicks, sockTicks <-chan time.Time, socks []socketFile, lost func()) {
	watching.Add(5)
	go func() {
		defer watching.Done()
		srv.reg.Poll(ctx, cfg.PollInterval)
	}()
	go func() {
		defer watching.Done()
		srv.box.Poll(ctx, cfg.PollInterval)
	}()
	go func() {
		defer watching.Done()
		srv.watchLeases(ctx, leaseTicks)
	}()
	go func() {
		defer watching.Done()
		watchSockets(ctx, socks, sockTicks, lost)
	}()
	jobTicks, stopJobTicks := tickerOr(cfg.JobTicks, defaultJobInterval)
	go func() {
		defer stopJobTicks()
		defer watching.Done()
		srv.watchJobs(ctx, jobTicks, cfg.JobHook, cfg.JobDecider, statusPublisher(cfg))
	}()
}

// newServer opens the registry, mailbox, lease table, and job store in
// stateDir.
func newServer(ctx context.Context, stateDir string, cfg Config, lg *eventlog.Log) (*server, error) {
	reg, box, err := openState(stateDir, cfg, lg)
	if err != nil {
		return nil, err
	}
	reg.Now = cfg.Now
	reg.LastTurn = cfg.LastTurn
	reg.ListMaxAge = cfg.ListLivenessMaxAge
	if cfg.Waker != nil {
		box.SetWaker(cfg.Waker)
	}
	box.SetWakeModel(cfg.WakeModel, cfg.WakeModelByName)
	box.SetPasteBound(cfg.PasteBound)
	leases, err := lease.Open(stateDir, lg, cfg.Now, func(handle string) string {
		if names := reg.NamesOf(handle); len(names) > 0 {
			return names[0]
		}
		return ""
	})
	if err != nil {
		return nil, fmt.Errorf("open leases: %w", err)
	}
	queue, err := jobs.Open(stateDir, lg, cfg.Now, cfg.Jobs)
	if err != nil {
		return nil, fmt.Errorf("open jobs: %w", err)
	}
	queue.SetExternalHold(cfg.JobHold)
	queue.SetPolicy(cfg.JobPolicy)
	srv := &server{
		ctx: ctx, reg: reg, box: box, log: lg, leases: leases, jobs: queue,
		adapters:             cfg.Adapters,
		live:                 newLivePointer(snapshotFromConfig(cfg)),
		reloadMu:             new(sync.Mutex),
		reloadFn:             cfg.Reload,
		clock:                cfg.Now,
		restartPanesOverride: cfg.RestartPanes, restartClockOverride: cfg.RestartClock,
		restartProcsOverride: cfg.RestartProcs, restartCwdOverride: cfg.RestartCwd,
		serviceMachine: cfg.Machine, serviceCgroup: cfg.ServiceCgroup,
		servicePeerUID: cfg.ServicePeerUID, serviceUnitLiveness: cfg.ServiceUnitLiveness,
		revision: cmp.Or(cfg.Revision, version.ReadInfo().Revision()),
	}
	queue.SetLeaser(jobLeases{srv})
	return srv, nil
}

// serve handles connections on ln and, when it is not nil, hubLn, each
// on its own goroutine, until ctx ends. A log stream or a send --wait
// does not hold up other clients; the registry and mailbox lock their
// own state. It returns after every connection is done.
func (s *server) serve(ctx context.Context, ln, hubLn net.Listener) error {
	conns := make(chan accepted)
	errc := make(chan error, 2)
	go accept(ctx, ln, false, conns, errc)
	if hubLn != nil {
		go accept(ctx, hubLn, true, conns, errc)
	}
	var wg sync.WaitGroup
	defer wg.Wait()
	for {
		select {
		case <-ctx.Done():
			return nil
		case err := <-errc:
			if ctx.Err() != nil {
				return nil
			}
			return err
		case c := <-conns:
			wg.Add(1)
			go func() {
				defer wg.Done()
				// Shutdown closes the connection, so a client that never
				// writes a request does not keep Serve from returning.
				stop := context.AfterFunc(ctx, func() { c.conn.Close() })
				defer stop()
				s.handle(c.conn, c.hub)
			}()
		}
	}
}

type accepted struct {
	conn net.Conn
	hub  bool
}

// accept passes each connection on ln to conns until ctx ends.
func accept(ctx context.Context, ln net.Listener, hub bool, conns chan<- accepted, errc chan<- error) {
	go func() {
		<-ctx.Done()
		ln.Close()
	}()
	for {
		conn, err := ln.Accept()
		if err != nil {
			errc <- fmt.Errorf("accept: %w", err)
			return
		}
		select {
		case conns <- accepted{conn: conn, hub: hub}:
		case <-ctx.Done():
			conn.Close()
			return
		}
	}
}

func openState(dir string, cfg Config, lg *eventlog.Log) (*registry.Registry, *mailbox.Mailbox, error) {
	reg, err := registry.Open(dir, cfg.Adapters, lg)
	if err != nil {
		return nil, nil, fmt.Errorf("open registry: %w", err)
	}
	box, err := mailbox.Open(dir, reg, cfg.Adapters, lg, cfg.InlineBytes)
	if err != nil {
		return nil, nil, fmt.Errorf("open mailbox: %w", err)
	}
	box.SetHoldNoticeAfter(cfg.HoldNoticeAfter)
	box.SetGoneAfter(cfg.GoneAfter)
	box.SetTranscript(cfg.Transcript)
	box.SetVerifyWithin(cfg.VerifyDeliveryWithin)
	box.SetAuthErrorPatterns(cfg.AuthErrorPatterns)
	box.SetStaleComposerAfter(cfg.StaleComposerAfter)
	box.SetHibernateWarnWithin(cfg.HibernateWarnWithin)
	box.SetExpectReplySenders(cfg.ExpectReplySenders)
	if cfg.Now != nil {
		box.SetNow(cfg.Now)
	}
	configureServices(reg, box, cfg)
	return reg, box, nil
}

type server struct {
	ctx       context.Context
	reg       *registry.Registry
	box       *mailbox.Mailbox
	log       *eventlog.Log
	leases    *lease.Table
	jobs      *jobs.Store
	adapters  []adapter.Adapter
	hubCaller func(string) (string, error)
	live      *atomic.Pointer[liveSnapshot]
	reloadMu  *sync.Mutex
	reloadFn  func(ctx context.Context) (LiveConfig, ReloadResult, error)
	// leaseCache is the lease hook's cache of "you hold it" answers on
	// this machine. A change that can take that answer away drops it.
	leaseCache leasecache.Cache
	// clock is the Config's Now. Nil uses time.Now.
	clock                func() time.Time
	leaseIntervalCh      chan time.Duration
	dialogLoop           *managedLoop
	dialogWatcher        *dialogWatcher
	dialogRelayTicks     <-chan time.Time
	dialogRelayLog       func(format string, args ...any)
	policyLoop           *managedLoop
	policyTicks          <-chan time.Time
	serviceMachine       string
	serviceCgroup        func(pid int) (string, error)
	servicePeerUID       func(pid int) (uid int, ok bool)
	serviceUnitLiveness  func(ctx context.Context, unit string) string
	restartPanesOverride hibernate.RestartPanes
	restartClockOverride hibernate.Clock
	restartProcsOverride func(context.Context) ([]procinfo.Process, error)
	restartCwdOverride   procinfo.CwdFunc
	revision             string
}

func (s *server) now() time.Time {
	if s.clock != nil {
		return s.clock()
	}
	return time.Now()
}

func (s *server) handle(conn net.Conn, hub bool) {
	defer conn.Close()
	reply := func(resp Response) error {
		if hub {
			resp.Protocol = ProtocolVersion
		}
		if err := json.NewEncoder(conn).Encode(resp); err != nil {
			return fmt.Errorf("write reply: %w", err)
		}
		return nil
	}
	var req Request
	if err := json.NewDecoder(conn).Decode(&req); err != nil {
		_ = reply(Response{Error: "bad request"})
		return
	}
	scoped := s
	if hub {
		var err error
		if scoped, err = s.forwarded(req); err != nil {
			_ = reply(Response{Error: err.Error()})
			return
		}
		req.Env = nil
	}
	if req.Op == "log" {
		scoped.streamLog(conn, req, reply)
		return
	}
	var peer peerCred
	if !hub {
		peer = peerCredFromConn(conn)
		if peer.HasUID || peer.PID > 0 {
			copySrv := *scoped
			copySrv.ctx = mailbox.WithPeer(scoped.ctx, mailbox.Peer{PID: peer.PID, UID: peer.UID, HasUID: peer.HasUID})
			scoped = &copySrv
		}
	}
	resp := scoped.dispatch(req, peer.PID)
	resp, watched := scoped.finishAccept(req, resp)
	_ = reply(resp)
	// The paste follows the bytes, so a slow delivery does not hold the reply.
	// finishAccept already started it when it watched for a fast hold.
	if !watched {
		scoped.box.DeliverDeferred(scoped.ctx)
	}
}

// finishAccept watches a queued send or reply for a fast unreachable hold.
// watched means the deferred paste was started here.
func (s *server) finishAccept(req Request, resp Response) (Response, bool) {
	if !resp.OK || req.Wait || (req.Op != "send" && req.Op != "reply") {
		return resp, false
	}
	next, watched := s.box.AbsorbFastHold(s.ctx, resp.Name)
	if !watched {
		return resp, false
	}
	resp.State = next.State
	resp.Unreachable = next.Unreachable
	return resp, true
}

// forwarded checks a request from the hub socket and returns the server
// scoped to its caller. The caller is the request's Handle, never its Env.
func (s *server) forwarded(req Request) (*server, error) {
	if req.Protocol != ProtocolVersion {
		return nil, fmt.Errorf("hub daemon speaks protocol %d, this client speaks %d", ProtocolVersion, req.Protocol)
	}
	if req.Handle == "" {
		return nil, errors.New("a request on the hub socket must carry the caller handle")
	}
	caller, err := s.hubCaller(req.Handle)
	if err != nil {
		return nil, err
	}
	scoped := *s
	scoped.ctx = adapter.WithForwardedCaller(s.ctx, caller)
	return &scoped, nil
}

// streamLog sends each matching event log line as its own reply. Without
// Follow it ends with an End reply. With Follow it runs until the client
// leaves or the daemon stops.
func (s *server) streamLog(conn net.Conn, req Request, reply func(Response) error) {
	filter := eventlog.Filter{Name: req.Name, MsgID: req.MsgID, Event: req.Event}
	if req.Since != "" {
		ts, err := time.Parse(time.RFC3339Nano, req.Since)
		if err != nil {
			_ = reply(Response{Error: fmt.Sprintf("log since %q is not an RFC3339 time", req.Since)})
			return
		}
		filter.Since = ts
	}
	emit := func(line string) error { return reply(Response{OK: true, Text: line}) }
	if !req.Follow {
		lines, err := s.log.Read(filter)
		if err != nil {
			_ = reply(Response{Error: err.Error()})
			return
		}
		for _, line := range lines {
			if emit(line) != nil {
				return
			}
		}
		_ = reply(Response{OK: true, End: true})
		return
	}
	ctx, cancel := context.WithCancel(s.ctx)
	defer cancel()
	// The client sends nothing after its request, so a read returns only
	// when it leaves.
	go func() {
		_, _ = io.Copy(io.Discard, conn)
		cancel()
	}()
	if err := s.log.Follow(ctx, filter, emit); err != nil {
		_ = reply(Response{Error: err.Error()})
	}
}

func (s *server) dispatch(req Request, pid int) Response {
	switch req.Op {
	case "ping":
		return Response{OK: true, Revision: s.revision}
	case "reload-config":
		return s.handleReloadConfig()
	case "transport-status":
		return s.transportStatus()
	case "register":
		return s.register(req)
	case "describe":
		return s.describe(req)
	case "whoami":
		return s.whoami(req, pid)
	case "release":
		return s.release(req)
	case "list":
		return s.list(req)
	case "search":
		return s.search(req)
	case "log-append":
		return s.appendLog(req)
	default:
		return s.dispatchMessage(req, pid)
	}
}

// appendLog writes client events with their original timestamps.
// Every line is marked origin client, whatever Origin the request carried.
func (s *server) appendLog(req Request) Response {
	if len(req.Events) == 0 {
		return Response{Error: "log-append needs events"}
	}
	for _, line := range req.Events {
		err := s.log.Append(eventlog.Event{
			Time:        line.Time,
			Event:       line.Event,
			MsgID:       line.MsgID,
			Actor:       line.Actor,
			Name:        line.Name,
			Resolved:    line.Resolved,
			Detail:      line.Detail,
			Reason:      line.Reason,
			TargetState: line.TargetState,
			Origin:      eventlog.OriginClient,
		})
		if err != nil {
			return Response{Error: err.Error()}
		}
	}
	return Response{OK: true}
}

// dispatchMessage handles the message and hook ops.
func (s *server) dispatchMessage(req Request, pid int) Response {
	switch req.Op {
	case "send":
		return s.send(req, pid)
	case "reply":
		return s.reply(req, pid)
	case "show":
		return s.show(req)
	case "thread":
		return s.thread(req)
	case "status":
		return s.status(req)
	case "status-report":
		return s.statusReport(req)
	case "held", "asks", "dialogs":
		return s.dispatchChecks(req)
	case "release-held", "replay":
		return s.dispatchDeliveryRecovery(req)
	case "bypass":
		return s.bypass(req)
	case "requeue":
		return s.requeue(req)
	case "wake", "forget", "restart":
		return s.dispatchWake(req)
	default:
		return s.dispatchPrefixed(req)
	}
}

func (s *server) dispatchPrefixed(req Request) Response {
	switch {
	case strings.HasPrefix(req.Op, "lease-"):
		return s.lease(req)
	case strings.HasPrefix(req.Op, "hibernate-"):
		return s.hibernateOp(req)
	case strings.HasPrefix(req.Op, "jobs-"):
		return s.jobsOp(req)
	default:
		return Response{Error: "unknown op"}
	}
}

func (s *server) dispatchWake(req Request) Response {
	switch req.Op {
	case "forget":
		return s.forgetAgent(req)
	case "restart":
		return s.restartAgent(req)
	default:
		return s.wakeAgent(req)
	}
}

func (s *server) dispatchDeliveryRecovery(req Request) Response {
	if req.Op == "release-held" {
		return s.releaseHeld(req)
	}
	return s.replay(req)
}

func (s *server) releaseHeld(req Request) Response {
	target := req.To
	if target == "" {
		target = req.Name
	}
	n, err := s.box.ReleaseHeld(s.ctx, target)
	if err != nil {
		return Response{Error: err.Error()}
	}
	return Response{OK: true, Released: n}
}

func (s *server) replay(req Request) Response {
	var since time.Time
	if req.Since != "" {
		t, err := time.Parse(time.RFC3339Nano, req.Since)
		if err != nil {
			return Response{Error: "invalid since: " + err.Error()}
		}
		since = t
	}
	entries, err := s.box.Replay(s.ctx, mailbox.ReplayOptions{
		To:     req.To,
		Since:  since,
		Reason: req.Reason,
		DryRun: req.DryRun,
		Force:  req.Force,
	})
	if err != nil {
		return Response{Error: err.Error()}
	}
	return Response{OK: true, Replayed: entries}
}

// lease handles the lease-* ops, each only on a checkout sameMachine
// allows.
func (s *server) lease(req Request) Response {
	var args lease.Args
	if req.Lease != nil {
		args = *req.Lease
	}
	if err := s.sameMachine(req, args.Checkout); err != nil {
		return Response{Error: err.Error()}
	}
	return s.leaseOp(req, args)
}

// leaseOp runs one lease-* op. The caller is the stamped handle, as
// whoami resolves it.
func (s *server) leaseOp(req Request, args lease.Args) Response {
	switch req.Op {
	case "lease-status":
		r, err := s.leases.Status(args)
		if err == nil {
			r.Takeover = s.live.Load().timing.Takeover
			r.Now = s.now().UTC().Format(time.RFC3339)
			if !args.NoPane {
				s.fillHolderPanes(r.Leases)
			}
		}
		return leaseResponse(r, err)
	case "lease-adopt-begin", "lease-adopt":
		return s.leaseAdopt(req, args)
	case "lease-pause", "lease-unshare", "lease-resume-begin", "lease-resume-abort", "lease-resume", "lease-takeover":
		return s.leaseUser(req, args)
	}
	caller, _, err := s.reg.WhoAmI(s.ctx, req.Env)
	if err != nil && req.Op != "lease-check" {
		return Response{Error: "identify the lease caller: " + err.Error()}
	}
	var r lease.Reply
	switch req.Op {
	case "lease-claim":
		r, err = s.leases.Claim(caller, args)
		s.tellWaiting(r)
		if err == nil && r.Result == lease.ResultQueued {
			s.fillHolderPane(r.Lease)
		}
	case "lease-extend":
		r, err = s.leases.Extend(caller, args)
	case "lease-leave":
		r, err = s.leaveLease(caller, args)
	case "lease-check":
		r, err = s.leaseCheck(req, caller, args)
		if err == nil && r.Result == lease.ResultDenied {
			s.fillHolderPane(r.Lease)
		}
	case "lease-release-begin":
		r, err = s.leases.BeginRelease(caller, args)
	case "lease-release-abort":
		r, err = s.leases.AbortRelease(caller, args)
	case "lease-release":
		r, err = s.releaseLease(caller, args)
	case "lease-hand-on":
		r, err = s.handOnLease(caller, args)
	default:
		return Response{Error: "unknown op"}
	}
	if err == nil {
		r.Now = s.now().UTC().Format(time.RFC3339)
	}
	r.Caller = caller
	return leaseResponse(r, err)
}

// leaseCheck answers whether caller may change the checkout, and logs
// a denial of the lease hook's check. A caller herdr cannot name holds
// nothing.
func (s *server) leaseCheck(req Request, caller string, args lease.Args) (lease.Reply, error) {
	r, err := s.leases.Check(caller, args)
	if err == nil && args.Hook && r.Result == lease.ResultDenied {
		s.logHookDeny(req, caller, args, r)
	}
	return r, err //nolint:wrapcheck // the table's errors are the reply
}

// logHookDeny logs the lease hook's denied tool call: the caller, the
// holder and state, the tool and its target, and, for a caller on
// another machine, that machine. A log that cannot be written does not
// change the answer.
func (s *server) logHookDeny(req Request, caller string, args lease.Args, r lease.Reply) {
	var detail []string
	// caller is the trusted form of the remote handle.
	if _, remote := s.remoteCaller(req.Env); remote && caller != "" {
		detail = append(detail, "machine "+handleMachine(caller))
	}
	holder, state := "none", lease.StateFree
	if r.Lease != nil {
		state = r.Lease.State
		if r.Lease.Holder != nil {
			holder = r.Lease.Holder.Handle
		}
	}
	detail = append(detail, "tool "+args.Tool, "target "+args.Target, "holder "+holder, "state "+string(state))
	actor := caller
	if actor == "" {
		actor = "unknown"
	}
	_ = s.log.Append(eventlog.Event{
		Event:  eventlog.EventLeaseHookDeny,
		Actor:  actor,
		Name:   args.Checkout,
		Detail: strings.Join(detail, "; "),
	})
}

// sameMachine refuses a lease change by a caller on another machine to
// a checkout keyed to a machine other than its own: such a caller runs
// the git and process steps on its own machine only. The user and
// callers on this machine keep their rules. Status and check change
// nothing, so they are not refused.
func (s *server) sameMachine(req Request, checkout string) error {
	if req.Op == "lease-status" || req.Op == "lease-check" {
		return nil
	}
	caller, remote := s.remoteCaller(req.Env)
	if !remote {
		return nil
	}
	// A checkout key is <machine>:<path>.
	machine := handleMachine(caller)
	keyMachine, _, _ := strings.Cut(checkout, ":")
	if machine == "" || keyMachine != machine {
		return fmt.Errorf("checkout %s is not on machine %s; %s may change leases only on its own machine's checkouts", checkout, machine, caller)
	}
	return nil
}

// remoteCaller returns the handle of a caller on another machine: the
// hub socket's forwarded caller, or AGENTBUS_AS_HANDLE from `agentbus
// lease forward`, which identifying the caller trusts only over ssh.
func (s *server) remoteCaller(env []string) (string, bool) {
	if caller, ok := adapter.ForwardedCaller(s.ctx); ok {
		return caller, true
	}
	caller := envValue(env, "AGENTBUS_AS_HANDLE")
	return caller, caller != ""
}

// tellWaiting sends the holder the notice of a claim that newly queued
// behind it, if the table made one. It runs after the table is
// unlocked, so a slow delivery cannot block claims.
func (s *server) tellWaiting(r lease.Reply) {
	if r.Waiting != nil {
		// A notice that cannot be queued is logged by the mailbox.
		_, _ = s.box.Post(s.ctx, "agentbus", r.Waiting.To, r.Waiting.Text)
	}
}

// releaseLease ends caller's hold, grants the next waiter whose pane is
// not gone, and wakes it with an agentbus message. Pane states are read
// before the table is locked.
func (s *server) releaseLease(caller string, args lease.Args) (lease.Reply, error) {
	gone, err := s.goneWaiters(args.Checkout)
	if err != nil {
		return lease.Reply{}, err
	}
	r, err := s.leases.Release(caller, args, func(handle string) bool { return gone[handle] })
	if err != nil {
		return lease.Reply{}, fmt.Errorf("release: %w", err)
	}
	s.dropCache(args.Checkout)
	s.wake(caller, args, r)
	return r, nil
}

// handOnLease passes a needs-adopt lease on still needs-adopt and wakes
// the next live waiter.
func (s *server) handOnLease(caller string, args lease.Args) (lease.Reply, error) {
	gone, err := s.goneWaiters(args.Checkout)
	if err != nil {
		return lease.Reply{}, err
	}
	r, err := s.leases.HandOn(caller, args, func(handle string) bool { return gone[handle] })
	if err != nil {
		return lease.Reply{}, err //nolint:wrapcheck // the table's errors are the reply
	}
	s.dropCache(args.Checkout)
	s.wake(caller, args, r)
	return r, nil
}

// leaveLease takes caller out of the queue, or when caller holds a
// needs-adopt lease, hands the lease on still needs-adopt and wakes the
// next live waiter.
func (s *server) leaveLease(caller string, args lease.Args) (lease.Reply, error) {
	gone, err := s.goneWaiters(args.Checkout)
	if err != nil {
		return lease.Reply{}, err
	}
	r, err := s.leases.Leave(caller, args, func(handle string) bool { return gone[handle] })
	if err != nil {
		return lease.Reply{}, err //nolint:wrapcheck // the table's errors are the reply
	}
	if r.Result == lease.ResultReleased {
		s.dropCache(args.Checkout)
		s.wake(caller, args, r)
	}
	return r, nil
}

// wake tells the waiter a release, leave hand-on, or resume granted the
// checkout to: an agent by an agentbus message, the user, who has no
// pane, by a note. The wake names the branch args.Branch says the git
// steps left, or tells the next adopter to adopt when still needs-adopt.
func (s *server) wake(caller string, args lease.Args, r lease.Reply) {
	needsAdopt := r.Lease != nil && r.Lease.State == lease.StateNeedsAdopt
	switch r.Granted {
	case "":
	case lease.UserHolder:
		if needsAdopt {
			s.notifyUser(lease.HandOnNeedsAdoptNote(args.Checkout, caller, r.Lease.BackupRef))
		} else {
			s.notifyUser(lease.PausedNote(args.Checkout))
		}
	default:
		text := lease.WakeText(args.Checkout, *r.Lease.Holder, args.Branch)
		if needsAdopt {
			text = lease.HandOnWakeText(args.Checkout, caller, r.Lease.BackupRef)
		}
		// A wake that cannot be queued does not undo the grant; the
		// mailbox logs why.
		_, _ = s.box.Post(s.ctx, "agentbus", r.Granted, text)
	}
}

// paneGone reports whether the adapter owning handle's scheme says
// handle is gone, or that handle's session UUID no longer matches an
// idle/non-busy live pane. An error, an unknown state, or a missing
// adapter is not gone.
func (s *server) paneGone(handle string) bool {
	obs, _ := s.paneObservation(handle)
	return obs.Pane == lease.PaneGone || (obs.SessionMismatch && obs.Pane != lease.PaneBusy)
}

// paneObservation reads handle's state from the adapter owning handle's
// scheme, returning the lease pane observation (including whether the
// live pane's session UUID differs from handle) and, when unknown, a
// short diagnostic reason naming the adapter or error.
func (s *server) paneObservation(handle string) (lease.PaneObservation, string) {
	scheme, ok := adapter.Scheme(handle)
	if !ok {
		return lease.PaneObservation{Pane: lease.PaneUnknown}, "handle has no transport scheme"
	}
	ad, ok := adapter.ForHandle(s.adapters, handle)
	if !ok {
		return lease.PaneObservation{Pane: lease.PaneUnknown}, fmt.Sprintf("no %s transport configured", scheme)
	}
	state, err := ad.State(s.ctx, handle)
	switch {
	case err != nil:
		return lease.PaneObservation{Pane: lease.PaneUnknown}, fmt.Sprintf("%s: %s", ad.Name(), err)
	case state == adapter.StateUnknown:
		return lease.PaneObservation{Pane: lease.PaneUnknown}, fmt.Sprintf("%s returned unknown", ad.Name())
	case state == adapter.StateGone:
		return lease.PaneObservation{Pane: lease.PaneGone}, ""
	}
	p := lease.PaneIdle
	if state == adapter.StateWorking || state == adapter.StateBlocked {
		p = lease.PaneBusy
	}
	return lease.PaneObservation{Pane: p, SessionMismatch: s.sessionMismatch(ad, handle)}, ""
}

// sessionMismatch reports whether handle is a 3-part pane handle whose
// live pane currently reports a different non-empty session UUID.
func (s *server) sessionMismatch(ad adapter.Adapter, handle string) bool {
	scheme, machine, session, pane, ok := splitPaneHandle(handle)
	if !ok {
		return false
	}
	if reader, ok := adapter.AsPaneAgentReader(ad); ok {
		ag, found, err := reader.PaneAgent(s.ctx, handle)
		if err != nil || !found || ag.SessionID == "" {
			return false
		}
		return ag.SessionID != session
	}
	agents, invErr := ad.Inventory(s.ctx)
	var warn *adapter.InventoryWarning
	if invErr != nil && !errors.As(invErr, &warn) {
		return false
	}
	for _, ag := range agents {
		if ag.Handle == handle {
			return false
		}
	}
	prefix := scheme + ":" + machine + "/"
	for _, ag := range agents {
		agPane, agSess := ag.PaneID, ag.SessionID
		if agPane == "" || agSess == "" {
			if s2, m2, sess2, p2, ok2 := splitPaneHandle(ag.Handle); ok2 && s2 == scheme && m2 == machine {
				agPane, agSess = p2, sess2
			}
		}
		if agPane == "" || agPane != pane || agSess == "" || agSess == session {
			continue
		}
		if ag.Handle != "" && !strings.HasPrefix(ag.Handle, prefix) {
			continue
		}
		return true
	}
	return false
}

func splitPaneHandle(handle string) (scheme, machine, session, pane string, ok bool) {
	scheme, rest, found := strings.Cut(handle, ":")
	if !found || scheme == "" || rest == "" {
		return "", "", "", "", false
	}
	parts := strings.SplitN(rest, "/", 3)
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return "", "", "", "", false
	}
	return scheme, parts[0], parts[1], parts[2], true
}

// paneState reads handle's state from the adapter owning handle's
// scheme, returning the lease pane state and, when unknown, a short
// diagnostic reason naming the adapter or error.
func (s *server) paneState(handle string) (lease.Pane, string) {
	obs, detail := s.paneObservation(handle)
	return obs.Pane, detail
}

// pane reads handle's state for the soft deadline from the adapter
// owning handle's scheme.
func (s *server) pane(handle string) lease.Pane {
	p, _ := s.paneState(handle)
	return p
}

// watchLeases runs the soft-deadline checks on each tick until ctx ends.
// When ticks is nil, it uses a ticker sized to the current LeaseTiming.Interval
// and resets it whenever a config reload changes lease_check_interval.
func (s *server) watchLeases(ctx context.Context, ticks <-chan time.Time) {
	if ticks != nil {
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticks:
				s.checkLeases()
			}
		}
	}
	curInterval := s.live.Load().timing.Interval
	ticker := time.NewTicker(curInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.checkLeases()
		case next := <-s.leaseIntervalCh:
			if next > 0 && next != curInterval {
				ticker.Reset(next)
				curInterval = next
			}
		}
	}
}

// checkLeases applies the soft-deadline rules to every watched holder.
// It reads each pane state with the lease table unlocked, lets the
// table decide, then sends the check-in and asks for the takeover. A
// check that fails to save is tried again on the next tick. With
// lease_takeover "log" the table never asks for a takeover; it logs a
// lease_would_take_over event once per holder instead.
func (s *server) checkLeases() {
	timing := s.live.Load().timing
	for _, w := range s.leases.Watched() {
		if s.ctx.Err() != nil {
			return
		}
		obs, _ := s.paneObservation(w.Holder)
		d, err := s.leases.ObservePane(w, obs, timing)
		if err != nil {
			continue
		}
		if d.CheckIn != "" {
			// A check-in that cannot be queued is logged by the mailbox.
			_, _ = s.box.Post(s.ctx, "agentbus", w.Holder, d.CheckIn)
		}
		if d.Notify != "" {
			s.notifyLeaseWatchers(d.Notify)
		}
		if d.TakeOver != "" {
			s.takeOver(w, d.TakeOver)
		}
	}
}

// takeOver hands w's checkout to the next live waiter as needs-adopt:
// w's holder was idle and silent for the grace after a check-in, or its
// pane, or an adopter's, is gone with a waiter queued. The daemon runs
// no git; it tells the old holder where its work will be saved, wakes
// the adopter, and notes the user. A takeover that fails to save is
// asked for again on the next check.
func (s *server) takeOver(w lease.Watch, reason string) {
	gone, err := s.goneWaiters(w.Checkout)
	if err != nil {
		return
	}
	tk, err := s.leases.TakeOver(w, reason, func(handle string) bool { return gone[handle] })
	if err != nil || !tk.Done {
		return
	}
	s.finishTakeOver(w.Checkout, tk)
}

func (s *server) finishTakeOver(checkout string, tk lease.Takeover) {
	s.dropCache(checkout)
	// Messages that cannot be queued are logged by the mailbox.
	if tk.FromHeld && lease.IsPaneHolder(tk.From) {
		_, _ = s.box.Post(s.ctx, "agentbus", tk.From, lease.TakenOverText(checkout, tk.BackupRef))
	}
	if tk.To != "" && tk.To != lease.UserHolder {
		_, _ = s.box.Post(s.ctx, "agentbus", tk.To, lease.AdoptWakeText(checkout, tk.From, tk.BackupRef))
	}
	s.notifyUser(lease.NeedsAdoptNote(tk))
	if tk.Notify != "" {
		s.notifyLeaseWatchers(tk.Notify)
	}
}

// notifyLeaseWatchers sends a takeover or would-take-over alert to each
// configured lease_notify bus target. Failures are logged by the mailbox.
func (s *server) notifyLeaseWatchers(text string) {
	targets := s.live.Load().leaseNotify
	if text == "" || len(targets) == 0 {
		return
	}
	for _, to := range targets {
		_, _ = s.box.Post(s.ctx, "agentbus", to, text)
	}
}

func (s *server) fillHolderPane(st *lease.Status) {
	if st == nil || st.Holder == nil || !lease.IsPaneHolder(st.Holder.Handle) {
		return
	}
	st.Holder.Pane, st.Holder.PaneDetail = s.paneState(st.Holder.Handle)
}

func (s *server) fillHolderPanes(leases []lease.Status) {
	type paneResult struct {
		pane   lease.Pane
		detail string
	}
	seen := map[string]paneResult{}
	for i := range leases {
		h := leases[i].Holder
		if h == nil || !lease.IsPaneHolder(h.Handle) {
			continue
		}
		res, ok := seen[h.Handle]
		if !ok {
			p, detail := s.paneState(h.Handle)
			res = paneResult{pane: p, detail: detail}
			seen[h.Handle] = res
		}
		h.Pane = res.pane
		h.PaneDetail = res.detail
	}
}

// dropCache forgets the lease hook's cached answers for checkout: its
// holder, or a pane the user's pause was shared with, may have just
// lost it. A cache that cannot be written is left to expire.
func (s *server) dropCache(checkout string) {
	_ = s.leaseCache.Drop(checkout)
}

// goneWaiters reads whether each waiter on checkout has a gone pane,
// before the table is locked.
func (s *server) goneWaiters(checkout string) (map[string]bool, error) {
	st, err := s.leases.Status(lease.Args{Checkout: checkout})
	if err != nil {
		return nil, fmt.Errorf("read the lease queue: %w", err)
	}
	gone := map[string]bool{}
	for _, w := range st.Leases[0].Queue {
		gone[w.Handle] = s.paneGone(w.Handle)
	}
	return gone, nil
}

// leaseAdopt handles the two adopt ops: begin, before the CLI's process
// check and git steps, and adopt, after them.
func (s *server) leaseAdopt(req Request, args lease.Args) Response {
	caller, err := s.adoptCaller(req.Env)
	if err != nil {
		return Response{Error: err.Error()}
	}
	var r lease.Reply
	if req.Op == "lease-adopt-begin" {
		var stale map[string]bool
		if caller == lease.UserHolder {
			stale = s.staleNeedsAdoptHolder(args.Checkout)
		}
		r, err = s.leases.BeginAdoptChecked(caller, args, func(handle string) bool { return stale[handle] })
	} else {
		r, err = s.leases.Adopt(caller, args)
	}
	r.Caller = caller
	return leaseResponse(r, err)
}

// staleNeedsAdoptHolder checks, before the table is locked, whether the
// current needs-adopt holder's pane is gone or its session UUID no
// longer matches the live pane.
func (s *server) staleNeedsAdoptHolder(checkout string) map[string]bool {
	st, err := s.leases.Status(lease.Args{Checkout: checkout})
	if err != nil || len(st.Leases) == 0 {
		return nil
	}
	cur := st.Leases[0]
	if cur.State != lease.StateNeedsAdopt || cur.Holder == nil || !lease.IsPaneHolder(cur.Holder.Handle) {
		return nil
	}
	obs, _ := s.paneObservation(cur.Holder.Handle)
	if obs.Pane == lease.PaneGone || obs.SessionMismatch {
		return map[string]bool{cur.Holder.Handle: true}
	}
	return nil
}

// adoptCaller identifies the caller of a user or adopt lease op. A
// caller outside any active transport, or in a plain shell pane with no
// running agent, is the user. A forwarded hub caller always resolves to
// its stamped handle unless its owning transport reports StateNoAgent.
func (s *server) adoptCaller(env []string) (string, error) {
	_, forwarded := adapter.ForwardedCaller(s.ctx)
	if forwarded || envValue(env, "AGENTBUS_AS_HANDLE") != "" {
		caller, _, err := s.reg.WhoAmI(s.ctx, env)
		if err != nil {
			return "", fmt.Errorf("identify the lease caller: %w", err)
		}
		if ad, ok := adapter.ForHandle(s.adapters, caller); ok {
			if state, err := ad.State(s.ctx, caller); err == nil && state == adapter.StateNoAgent {
				return lease.UserHolder, nil
			}
		}
		return caller, nil
	}
	paneID := envValue(env, "HERDR_PANE_ID")
	usable, err := s.reg.Usable(s.ctx)
	if err != nil {
		return "", fmt.Errorf("identify the lease caller: %w", err)
	}
	var herdrAd adapter.Adapter
	for _, ad := range s.adapters {
		if ad != nil && ad.Name() == "herdr" {
			herdrAd = ad
			break
		}
	}
	var herdrErr error
	for _, ad := range usable {
		handle, idErr := ad.Identify(s.ctx, env)
		if idErr != nil {
			if ad.Name() == "herdr" && paneID != "" && !errors.Is(idErr, adapter.ErrNoAgent) {
				herdrErr = idErr
			}
			continue
		}
		if handle == "" {
			continue
		}
		scheme, ok := adapter.Scheme(handle)
		if !ok || scheme != ad.Name() {
			continue
		}
		if state, sErr := ad.State(s.ctx, handle); sErr == nil && state == adapter.StateNoAgent {
			return lease.UserHolder, nil
		}
		return handle, nil
	}
	if paneID != "" && herdrAd != nil {
		if herdrErr != nil {
			return "", fmt.Errorf("identify the lease caller: herdr: %w", herdrErr)
		}
		if !slices.Contains(usable, herdrAd) {
			return "", errors.New("identify the lease caller: herdr transport is unreachable")
		}
	}
	return lease.UserHolder, nil
}

// leaseUser handles the user's ops: pause, unshare, and resume's begin,
// abort, and finish. They are refused from a pane that runs an agent.
func (s *server) leaseUser(req Request, args lease.Args) Response {
	caller, err := s.adoptCaller(req.Env)
	if err != nil {
		return Response{Error: err.Error()}
	}
	if caller != lease.UserHolder {
		verb := strings.TrimPrefix(strings.TrimSuffix(strings.TrimSuffix(req.Op, "-begin"), "-abort"), "lease-")
		return Response{Error: fmt.Sprintf("lease %s is for the user; %s runs an agent. Run it from a plain terminal pane or outside herdr", verb, caller)}
	}
	if req.Op == "lease-pause" || req.Op == "lease-unshare" {
		if args.With, err = s.withHandles(req.Env, args.With); err != nil {
			return Response{Error: err.Error()}
		}
	}
	var r lease.Reply
	switch req.Op {
	case "lease-pause":
		if r, err = s.leases.Pause(args); err == nil {
			if r.Asked != "" {
				// An ask that cannot be queued is logged by the mailbox.
				_, _ = s.box.Post(s.ctx, "agentbus", r.Asked, lease.PauseAskText(args.Checkout))
			}
			if r.Result == lease.ResultQueued {
				s.fillHolderPane(r.Lease)
			}
		}
	case "lease-unshare":
		if r, err = s.leases.Unshare(args); err == nil {
			s.dropCache(args.Checkout)
		}
	case "lease-resume-begin":
		r, err = s.leases.BeginResume(args)
	case "lease-resume-abort":
		r, err = s.leases.AbortResume(args)
	case "lease-takeover":
		r, err = s.forceTakeOverLease(args)
	default:
		r, err = s.resumeLease(args)
	}
	if err == nil {
		r.Now = s.now().UTC().Format(time.RFC3339)
	}
	r.Caller = caller
	return leaseResponse(r, err)
}

// forceTakeOverLease carries out a user-initiated takeover (`agentbus
// lease takeover`), reading the holder's pane state and gone waiters
// before locking the lease table.
func (s *server) forceTakeOverLease(args lease.Args) (lease.Reply, error) {
	st, err := s.leases.Status(lease.Args{Checkout: args.Checkout})
	if err != nil {
		return lease.Reply{}, fmt.Errorf("read lease status: %w", err)
	}
	obs := lease.PaneObservation{Pane: lease.PaneUnknown}
	if h := st.Leases[0].Holder; h != nil && lease.IsPaneHolder(h.Handle) {
		obs, _ = s.paneObservation(h.Handle)
	}
	gone := map[string]bool{}
	for _, w := range st.Leases[0].Queue {
		gone[w.Handle] = s.paneGone(w.Handle)
	}
	tk, r, err := s.leases.ForceTakeOverObserved(args, obs, func(handle string) bool { return gone[handle] })
	if err != nil {
		return lease.Reply{}, err //nolint:wrapcheck // the table's errors are the reply
	}
	if tk.Done {
		s.finishTakeOver(args.Checkout, tk)
	}
	return r, nil
}

// resumeLease ends the user's hold and grants and wakes the next live
// waiter, like releaseLease.
func (s *server) resumeLease(args lease.Args) (lease.Reply, error) {
	gone, err := s.goneWaiters(args.Checkout)
	if err != nil {
		return lease.Reply{}, err
	}
	r, err := s.leases.Resume(args, func(handle string) bool { return gone[handle] })
	if err != nil {
		return lease.Reply{}, fmt.Errorf("resume: %w", err)
	}
	s.dropCache(args.Checkout)
	s.wake(lease.UserHolder, args, r)
	return r, nil
}

// withHandles resolves pause --with and unshare targets to handles: a
// registered name, a handle, or a herdr pane id on this machine. A
// caller on another machine has resolved its own pane ids already, so
// its leftover targets are not looked up as this machine's panes.
func (s *server) withHandles(env []string, targets []string) ([]string, error) {
	_, remote := s.remoteCaller(env)
	out := make([]string, 0, len(targets))
	for _, target := range targets {
		if handle, err := s.reg.Resolve(target); err == nil {
			out = append(out, handle)
			continue
		}
		if remote {
			return nil, fmt.Errorf("--with %s is not a registered name, a handle, or an agent pane on your machine", target)
		}
		paneEnv := []string{"HERDR_PANE_ID=" + target}
		for _, kv := range env {
			if !strings.HasPrefix(kv, "HERDR_PANE_ID=") &&
				!strings.HasPrefix(kv, "AGENTBUS_AS_HANDLE=") &&
				!strings.HasPrefix(kv, "ANTIGRAVITY_ROOT_CONVERSATION_ID=") &&
				!strings.HasPrefix(kv, "ANTIGRAVITY_CONVERSATION_ID=") &&
				!strings.HasPrefix(kv, "ANTIGRAVITY_SOURCE_METADATA=") {
				paneEnv = append(paneEnv, kv)
			}
		}
		handle, _, err := s.reg.WhoAmI(s.ctx, paneEnv)
		if err != nil {
			return nil, fmt.Errorf("--with %s is not a registered name, a handle, or an agent pane: %w", target, err)
		}
		out = append(out, handle)
	}
	return out, nil
}

func envValue(env []string, key string) string {
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, key+"="); ok {
			return v
		}
	}
	return ""
}

func leaseResponse(r lease.Reply, err error) Response {
	if err != nil {
		return Response{Error: err.Error()}
	}
	return Response{OK: true, Lease: &r}
}

// bypass records an observe-only SendMessage. The tool call already proceeded.
// Response.Name is the bus name the target maps to, or empty.
func (s *server) bypass(req Request) Response {
	actor := strings.TrimSpace(req.Session)
	if actor == "" {
		actor = "unknown"
	}
	detail := preview(req.Body, bypassPreview)
	if detail == "" {
		detail = "bypass"
	}
	target := strings.TrimSpace(req.Name)
	resolved := s.reg.Lookup(target)
	if req.ClientID != "" {
		if err := mailbox.ValidClientID(req.ClientID); err != nil {
			return Response{Error: err.Error()}
		}
		lines, err := s.log.Read(eventlog.Filter{Event: eventlog.EventBypass, MsgID: req.ClientID})
		if err != nil {
			return Response{Error: err.Error()}
		}
		if len(lines) > 0 {
			return Response{OK: true, Name: resolved, Duplicate: true}
		}
	}
	if err := s.log.Append(eventlog.Event{
		Event:    eventlog.EventBypass,
		Actor:    actor,
		Name:     target,
		Resolved: resolved,
		Detail:   detail,
		MsgID:    req.ClientID,
	}); err != nil {
		return Response{Error: err.Error()}
	}
	return Response{OK: true, Name: resolved}
}

// requeue puts back a delivered message that a UserPromptSubmit hook
// blocked because it was merged into a user draft.
func (s *server) requeue(req Request) Response {
	actor := strings.TrimSpace(req.Session)
	if actor == "" {
		actor = "unknown"
	}
	if err := s.box.Requeue(req.Name, actor); err != nil {
		return Response{Error: err.Error()}
	}
	return Response{OK: true, Name: req.Name}
}

// preview keeps at most limit bytes and marks a cut with an ellipsis.
func preview(body string, limit int) string {
	if len(body) <= limit {
		return body
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(body[cut]) {
		cut--
	}
	if cut == 0 {
		cut = limit
	}
	return body[:cut] + "…"
}

func (s *server) register(req Request) Response {
	handle, err := s.reg.Register(s.ctx, req.Env, req.Name, req.When)
	if err != nil {
		return Response{Error: err.Error()}
	}
	return Response{OK: true, Name: req.Name, Handle: handle}
}

func (s *server) describe(req Request) Response {
	names, err := s.reg.Describe(s.ctx, req.Env, req.When)
	if err != nil {
		return Response{Error: err.Error()}
	}
	return Response{OK: true, Name: strings.Join(names, "\n")}
}

func (s *server) whoami(req Request, pid int) Response {
	handle, names, err := s.reg.WhoAmI(s.ctx, req.Env)
	if err != nil {
		if svc, ok := s.box.ResolveService(s.ctx, req.Env, pid); ok {
			when := s.reg.ServiceWhen(svc.Name)
			return Response{
				OK:     true,
				Handle: svc.Handle,
				Names:  []NameRecord{{Name: svc.Name, Handle: svc.Handle, When: when}},
			}
		}
		return Response{Error: err.Error()}
	}
	out := make([]NameRecord, 0, len(names))
	for _, name := range names {
		out = append(out, NameRecord{Name: name.Name, Handle: name.Handle, When: name.When})
	}
	return Response{OK: true, Handle: handle, Names: out}
}

// list answers from the liveness cache, or with req.Fresh probes every
// name now.
func (s *server) list(req Request) Response {
	var rows []registry.Row
	if req.Fresh {
		var err error
		if rows, err = s.reg.List(s.ctx); err != nil {
			return Response{Error: err.Error()}
		}
	} else {
		rows = s.reg.ListCached(s.ctx)
	}
	text := ""
	if lines := s.box.Held(); len(lines) > 0 {
		text = strings.Join(lines, "\n") + "\n"
	}
	out := agentRows(rows)
	now := s.now()
	for i, row := range rows {
		if row.Observed.IsZero() {
			continue
		}
		age := max(int64(now.Sub(row.Observed)/time.Second), 0)
		out[i].LivenessAge = &age
	}
	return Response{OK: true, Rows: out, Text: text}
}

func (s *server) search(req Request) Response {
	rows, err := s.reg.Search(s.ctx, req.Query)
	if err != nil {
		return Response{Error: err.Error()}
	}
	text := ""
	if lines := s.reg.Warnings(); len(lines) > 0 {
		text = strings.Join(lines, "\n") + "\n"
	}
	return Response{OK: true, Rows: agentRows(rows), Text: text}
}

func agentRows(in []registry.Row) []AgentRow {
	if len(in) == 0 {
		return nil
	}
	out := make([]AgentRow, len(in))
	for i, row := range in {
		out[i] = AgentRow{
			Name:      row.Name,
			When:      row.When,
			Liveness:  row.Liveness,
			Transport: row.Transport,
			Handle:    row.Handle,
			Label:     row.Label,
			Title:     row.Title,
		}
	}
	return out
}

func (s *server) send(req Request, pid int) Response {
	ttl, err := positiveDuration(req.TTL)
	if err != nil {
		return Response{Error: err.Error()}
	}
	result, err := s.box.Send(s.ctx, req.Env, pid, req.Name, req.Body, mailbox.Options{
		TTL: ttl, Wait: req.Wait, ClientID: req.ClientID, ReplyFirst: !req.Wait, ExpectReply: req.ExpectReply,
	})
	if err != nil {
		return sendError(err)
	}
	return Response{OK: true, Name: result.ID, State: result.State, Duplicate: result.Duplicate, Unreachable: result.Unreachable, AnonHerdr: result.AnonHerdr}
}

// sendError is a refused send or reply. A send-only service's State is
// SendOnlyService and an unknown target's State is UnknownTarget, so the CLI
// can exit 2 without matching the text.
func sendError(err error) Response {
	if errors.Is(err, mailbox.ErrSendOnlyService) {
		return Response{Error: err.Error(), State: SendOnlyService}
	}
	if errors.Is(err, mailbox.ErrUnknownTarget) {
		return Response{Error: err.Error(), State: UnknownTarget}
	}
	return Response{Error: err.Error()}
}

func (s *server) transportStatus() Response {
	lines, err := s.reg.LiveTransportProblems(s.ctx)
	if err != nil {
		return Response{Error: err.Error()}
	}
	return Response{OK: true, Transport: lines}
}

func positiveDuration(raw string) (time.Duration, error) {
	if strings.TrimSpace(raw) == "" {
		return 0, nil
	}
	d, err := time.ParseDuration(strings.TrimSpace(raw))
	if err != nil || d <= 0 {
		return 0, errors.New("ttl must be a positive duration")
	}
	return d, nil
}

func (s *server) reply(req Request, pid int) Response {
	result, err := s.box.Reply(s.ctx, req.Env, pid, req.Name, req.Body, mailbox.Options{ClientID: req.ClientID, ReplyFirst: true})
	if err != nil {
		return sendError(err)
	}
	return Response{OK: true, Name: result.ID, State: result.State, Duplicate: result.Duplicate, Unreachable: result.Unreachable, AnonHerdr: result.AnonHerdr}
}

func (s *server) show(req Request) Response {
	text, err := s.box.Show(req.Name)
	if err != nil {
		return Response{Error: err.Error()}
	}
	return Response{OK: true, Name: req.Name, Text: text}
}

func (s *server) thread(req Request) Response {
	var (
		text string
		err  error
	)
	if req.RedactBodies {
		text, err = s.box.ThreadRedacted(req.Name)
	} else {
		text, err = s.box.Thread(req.Name)
	}
	if err != nil {
		return Response{Error: err.Error()}
	}
	return Response{OK: true, Name: req.Name, Text: text}
}

func (s *server) status(req Request) Response {
	text, err := s.box.Status(s.ctx, req.Name)
	if err != nil {
		return Response{Error: err.Error()}
	}
	return Response{OK: true, Name: req.Name, Text: text}
}

// statusReport reports each of req.IDs. An unknown id is a report too.
func (s *server) statusReport(req Request) Response {
	if len(req.IDs) == 0 {
		return Response{Error: "status-report needs ids"}
	}
	reports := make([]mailbox.Report, 0, len(req.IDs))
	for _, id := range req.IDs {
		reports = append(reports, s.box.Report(s.ctx, id))
	}
	return Response{OK: true, Reports: reports}
}

func (s *server) release(req Request) Response {
	claimer, err := s.reg.Release(s.ctx, req.Env, req.Name, req.To)
	if err != nil {
		return Response{Error: err.Error()}
	}
	return Response{OK: true, Name: req.Name, Handle: claimer}
}
