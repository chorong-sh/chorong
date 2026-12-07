// Package dialogrelay sends a dialog that has stayed open on an agent pane
// to the decide inbox, and types the person's answer back into the pane.
package dialogrelay

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/chorong-sh/chorong/agentbus/internal/dialog"
	"github.com/chorong-sh/chorong/decide"
)

// Pane is an agent pane the router reads.
type Pane struct {
	// Handle is the agentbus pane handle.
	Handle string
	// Name is the agent's registered name. It may be empty.
	Name string
	// Kind is the agent kind, such as "claude".
	Kind string
}

// Panes reads and types into agent panes.
type Panes interface {
	// List is the agent panes. partial is true when it may miss a pane that
	// is there, such as one on a machine that did not answer: a pane that is
	// not listed is then not gone.
	List(ctx context.Context) (panes []Pane, partial bool, err error)
	// Read is the visible screen of the pane.
	Read(ctx context.Context, handle string) (string, error)
	// Press types one key: a menu number, or "esc".
	Press(ctx context.Context, handle, key string) error
}

// Ask is a decide item for one dialog.
type Ask struct {
	Owner string
	// Question is a short note for the inbox. The dialog itself is Verbatim.
	Question string
	// Verbatim is the dialog as it stands on the screen.
	Verbatim    string
	Options     []dialog.Option
	Handle      string
	Fingerprint string
}

// Filed is an open item the router filed earlier.
type Filed struct {
	ID          string
	Handle      string
	Fingerprint string
}

// Decider files and reads decide items.
type Decider interface {
	Ask(ctx context.Context, a Ask) (id string, err error)
	Show(ctx context.Context, id string) (decide.Item, error)
	Reply(ctx context.Context, id, text string) error
	Done(ctx context.Context, id, outcome string) error
	// Filed lists the open items the router filed, so that a restart does
	// not file a dialog twice.
	Filed(ctx context.Context) ([]Filed, error)
}

// goneAfter is how many reads in a row must miss a dialog before it counts
// as closed: one read can catch a screen that is half drawn.
const goneAfter = 2

// Router watches the panes for dialogs. Tick is not safe to call from
// more than one goroutine.
type Router struct {
	Panes   Panes
	Decider Decider
	// After is how long a dialog stays open before it is filed. Zero or
	// less turns the router off.
	After time.Duration
	Now   func() time.Time
	Log   func(format string, args ...any)

	recovered bool
	watches   map[string]*watch
	// readErrs is the last read error logged for each pane, so that the same
	// one is not logged on every tick.
	readErrs map[string]string
	// closing are the items that could not be closed yet. Each is tried
	// again on the next tick, and the key typed for it is not typed again.
	closing []closeItem
}

// closeItem is a reply to post on an item and the outcome that closes it.
type closeItem struct {
	id, reply, outcome string
	replied            bool
}

// watch is the dialog the router last saw on one pane.
type watch struct {
	fp     string
	since  time.Time
	missed int
	// id is the item filed for the dialog, empty before it is filed.
	id string
	// closed means the item is done or withdrawn: the dialog is not filed
	// again while it stays on the pane.
	closed bool
}

func (r *Router) logf(format string, args ...any) {
	if r.Log != nil {
		r.Log(format, args...)
	}
}

func (r *Router) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// Tick reads every pane once, types the answers that came in, and files the
// dialogs that have been open long enough.
func (r *Router) Tick(ctx context.Context) error {
	if r.Decider == nil || r.After <= 0 {
		return nil
	}
	if err := r.recover(ctx); err != nil {
		return err
	}
	panes, partial, err := r.Panes.List(ctx)
	if err != nil {
		return err
	}
	byHandle := make(map[string]Pane, len(panes))
	for _, p := range panes {
		byHandle[p.Handle] = p
	}
	var errs []error
	pending := r.closing
	r.closing = nil
	for _, c := range pending {
		errs = append(errs, r.finish(ctx, c))
	}
	for handle, w := range r.watches {
		// An answer waits for a pane that is not listed, which may be only
		// a machine that did not answer.
		if p, listed := byHandle[handle]; listed && w.id != "" && !w.closed {
			errs = append(errs, r.answer(ctx, p, handle, w))
		}
	}
	for _, p := range panes {
		errs = append(errs, r.scan(ctx, p))
	}
	for handle, w := range r.watches {
		if _, listed := byHandle[handle]; !listed && !partial {
			errs = append(errs, r.miss(ctx, handle, w))
		}
	}
	return errors.Join(errs...)
}

// finish posts the reply on an item and closes it. What fails is kept for
// the next tick.
func (r *Router) finish(ctx context.Context, c closeItem) error {
	var errs []error
	if c.reply != "" && !c.replied {
		if err := r.Decider.Reply(ctx, c.id, c.reply); err != nil {
			errs = append(errs, err)
		} else {
			c.replied = true
		}
	}
	if err := r.Decider.Done(ctx, c.id, c.outcome); err != nil {
		errs = append(errs, err)
		r.closing = append(r.closing, c)
	}
	return errors.Join(errs...)
}

// recover takes up the items an earlier run filed, once.
func (r *Router) recover(ctx context.Context) error {
	if r.recovered {
		return nil
	}
	filed, err := r.Decider.Filed(ctx)
	if err != nil {
		return fmt.Errorf("list the dialog items: %w", err)
	}
	r.watches = make(map[string]*watch, len(filed))
	for _, f := range filed {
		r.watches[f.Handle] = &watch{fp: f.Fingerprint, since: r.now(), id: f.ID}
	}
	r.recovered = true
	return nil
}

// scan reads one pane and starts, keeps or ends its watch.
func (r *Router) scan(ctx context.Context, p Pane) error {
	screen, err := r.Panes.Read(ctx, p.Handle)
	if err != nil {
		// The dialog may still be there: keep the watch as it is. A pane that
		// can never be read would fill the log, so say it once.
		if r.readErrs[p.Handle] != err.Error() {
			r.logf("dialog relay: read %s: %v", p.Handle, err)
			if r.readErrs == nil {
				r.readErrs = map[string]string{}
			}
			r.readErrs[p.Handle] = err.Error()
		}
		return nil
	}
	delete(r.readErrs, p.Handle)
	menu, ok := dialog.ParseMenu(p.Kind, screen)
	w := r.watches[p.Handle]
	if !ok {
		if w == nil {
			return nil
		}
		return r.miss(ctx, p.Handle, w)
	}
	var errs []error
	if w != nil && w.fp != menu.Fingerprint {
		errs = append(errs, r.end(ctx, p.Handle, w))
		w = nil
	}
	if w == nil {
		w = &watch{fp: menu.Fingerprint, since: r.now()}
		r.watches[p.Handle] = w
	}
	w.missed = 0
	if w.id == "" && !w.closed && r.now().Sub(w.since) >= r.After {
		errs = append(errs, r.file(ctx, p, w, menu))
	}
	return errors.Join(errs...)
}

// miss counts a read that did not find the dialog, and ends the watch once
// enough of them in a row have missed it.
func (r *Router) miss(ctx context.Context, handle string, w *watch) error {
	w.missed++
	if w.missed < goneAfter {
		return nil
	}
	return r.end(ctx, handle, w)
}

// end drops the watch of a dialog that is gone and closes its item.
func (r *Router) end(ctx context.Context, handle string, w *watch) error {
	delete(r.watches, handle)
	if w.id == "" || w.closed {
		return nil
	}
	return r.finish(ctx, closeItem{id: w.id, outcome: "dialog closed in the pane, nothing was typed"})
}

func (r *Router) file(ctx context.Context, p Pane, w *watch, menu dialog.Menu) error {
	owner := p.Name
	if owner == "" {
		owner = "agentbus"
	}
	question := fmt.Sprintf("%s is waiting on a %s\n\n- pane: %s\n- open for more than %s\n- the choice you pick is typed into the pane",
		oneLine(owner, 40), menu.Rule, oneLine(p.Handle, 100), strings.Replace(r.After.String(), "m0s", "m", 1))
	id, err := r.Decider.Ask(ctx, Ask{
		Owner: owner, Question: question, Verbatim: menu.Text, Options: menu.Options, Handle: p.Handle, Fingerprint: w.fp,
	})
	if err != nil {
		return fmt.Errorf("file the dialog of %s: %w", p.Handle, err)
	}
	w.id = id
	r.logf("dialog relay: filed %s for %s", id, p.Handle)
	return nil
}

// answer types the person's answer to w's item into the pane, if the same
// dialog is still on it, and closes the item. Only an answer the person
// gave in the inbox counts.
func (r *Router) answer(ctx context.Context, p Pane, handle string, w *watch) error {
	it, err := r.Decider.Show(ctx, w.id)
	if err != nil {
		return fmt.Errorf("read item %s: %w", w.id, err)
	}
	switch it.State {
	case decide.StateWithdrawn, decide.StateDone, decide.StateDoneUnread:
		w.closed = true
		return nil
	case decide.StateAnswered:
	default:
		return nil
	}
	res := decide.VerifyAnswer(&it)
	if !res.Verified {
		return nil
	}
	screen, err := r.Panes.Read(ctx, handle)
	if err != nil {
		return fmt.Errorf("read %s before typing: %w", handle, err)
	}
	menu, ok := dialog.ParseMenu(p.Kind, screen)
	var outcome, reply string
	switch {
	case !ok || menu.Fingerprint != w.fp:
		outcome = "stale, nothing was typed"
		reply = "Stale: the dialog on the pane changed, so nothing was typed.\n\n- Answer it in the pane."
	case !slices.ContainsFunc(menu.Options, func(o dialog.Option) bool { return o.Key == res.OptionKey }):
		outcome = "not a choice, nothing was typed"
		reply = fmt.Sprintf("%q is not a choice of the dialog on the pane, so nothing was typed.", oneLine(res.OptionKey, 20))
	default:
		if err := r.Panes.Press(ctx, handle, res.OptionKey); err != nil {
			outcome = "could not type the answer"
			reply = fmt.Sprintf("agentbus could not type %s into the pane.\n\n- %s\n- Answer it in the pane.", res.OptionKey, oneLine(err.Error(), 150))
		} else {
			outcome = "typed " + res.OptionKey
			reply = fmt.Sprintf("agentbus typed %s into the pane.", res.OptionKey)
		}
	}
	w.closed = true
	r.logf("dialog relay: %s on %s: %s", w.id, handle, outcome)
	return r.finish(ctx, closeItem{id: w.id, reply: reply, outcome: outcome})
}

// oneLine is s on one line of at most n characters, for a text that has to
// fit the inbox's line limit.
func oneLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}
