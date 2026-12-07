package daemon

import (
	"cmp"
	"context"
	"fmt"
	"time"

	"github.com/chorong-sh/chorong/agentbus/internal/adapter"
	"github.com/chorong-sh/chorong/agentbus/internal/dialogrelay"
)

// Defaults for the dialog relay.
const (
	// DefaultDialogRelayAfter is how long a dialog stays open on a pane
	// before it is filed in the decide inbox.
	DefaultDialogRelayAfter = 2 * time.Minute
	// defaultDialogRelayInterval is how often the relay reads the panes
	// when Config.DialogRelayTicks is nil.
	defaultDialogRelayInterval = 30 * time.Second
)

// relayPanes gives the dialog relay the panes that op dialogs reads. List
// remembers them for the Read and Press calls that follow in the same tick.
type relayPanes struct {
	s       *server
	targets map[string]dialogTarget
}

func (p *relayPanes) List(ctx context.Context) ([]dialogrelay.Pane, bool, error) {
	scanCtx, cancel := context.WithTimeout(ctx, DefaultDialogsTimeout)
	defer cancel()
	targets, partial, warned, err := p.s.listDialogTargets(ctx, scanCtx, "")
	if err != nil {
		return nil, false, err
	}
	p.targets = make(map[string]dialogTarget, len(targets))
	panes := make([]dialogrelay.Pane, 0, len(targets))
	for _, t := range targets {
		p.targets[t.ag.Handle] = t
		name := ""
		if names := p.s.reg.NamesOf(t.ag.Handle); len(names) > 0 {
			name = names[0]
		}
		panes = append(panes, dialogrelay.Pane{Handle: t.ag.Handle, Name: name, Kind: t.ag.Kind})
	}
	return panes, partial || warned, nil
}

func (p *relayPanes) Read(ctx context.Context, handle string) (string, error) {
	t, ok := p.targets[handle]
	if !ok {
		return "", fmt.Errorf("pane %s is not listed", handle)
	}
	readCtx, cancel := context.WithTimeout(ctx, cmp.Or(p.s.dialogsReadTimeout, DefaultDialogsReadTimeout))
	defer cancel()
	return t.sr.ReadScreen(readCtx, handle) //nolint:wrapcheck // the adapter names the failed call
}

func (p *relayPanes) Press(ctx context.Context, handle, key string) error {
	t, ok := p.targets[handle]
	if !ok {
		return fmt.Errorf("pane %s is not listed", handle)
	}
	keys, ok := adapter.AsKeySender(t.ad)
	if !ok {
		return fmt.Errorf("the %s adapter cannot press keys", t.ad.Name())
	}
	return keys.PaneSendKeys(ctx, handle, key) //nolint:wrapcheck // the adapter names the failed call
}

// newDialogRelay is the router that files dialogs which stay open on an
// agent pane in the decide inbox and types the answers back.
func (s *server) newDialogRelay(cfg Config) *dialogrelay.Router {
	return &dialogrelay.Router{
		Panes:   &relayPanes{s: s},
		Decider: cfg.DialogRelay,
		After:   cmp.Or(cfg.DialogRelayAfter, DefaultDialogRelayAfter),
		Now:     cfg.Now,
		Log:     cfg.DialogRelayLog,
	}
}

// watchDialogRelay runs the dialog relay on every tick until ctx ends.
func (s *server) watchDialogRelay(ctx context.Context, ticks <-chan time.Time, r *dialogrelay.Router, logf func(string, ...any)) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticks:
			if err := r.Tick(ctx); err != nil && ctx.Err() == nil && logf != nil {
				logf("dialog relay: %v", err)
			}
		}
	}
}
