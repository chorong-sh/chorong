// Package dialogrelay sends a dialog that has stayed open on an agent pane
// to the decide inbox so the person can answer it in the original pane.
package dialogrelay

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/chorong-sh/chorong/agentbus/internal/dialog"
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

// Panes lists agent panes and reads their screens.
type Panes interface {
	// List is the agent panes. partial is true when it may miss a pane that
	// is there, such as one on a machine that did not answer: a pane that is
	// not listed is then not gone.
	List(ctx context.Context) (panes []Pane, partial bool, err error)
	// Read is the visible screen of the pane.
	Read(ctx context.Context, handle string) (string, error)
}

// Ask is a decide item for one dialog.
type Ask struct {
	Owner string
	// Question is a short note for the inbox. The dialog itself is Verbatim.
	Question string
	// Verbatim is the dialog as it stands on the screen.
	Verbatim    string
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
	closing  []string
}

// watch is the dialog the router last saw on one pane.
type watch struct {
	fp     string
	since  time.Time
	missed int
	// id is the item filed for the dialog, empty before it is filed.
	id string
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

// Tick reads panes, files long-open dialogs, and closes resolved items.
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
	var errs []error
	pending := r.closing
	r.closing = nil
	for _, c := range pending {
		errs = append(errs, r.finish(ctx, c))
	}
	listed := make(map[string]bool, len(panes))
	for _, p := range panes {
		listed[p.Handle] = true
		errs = append(errs, r.scan(ctx, p))
	}
	for handle, w := range r.watches {
		if !listed[handle] && !partial {
			errs = append(errs, r.miss(ctx, handle, w))
		}
	}
	return errors.Join(errs...)
}

// finish closes an item or keeps its ID for the next tick.
func (r *Router) finish(ctx context.Context, id string) error {
	if err := r.Decider.Done(ctx, id, "dialog closed in the pane"); err != nil {
		r.closing = append(r.closing, id)
		return fmt.Errorf("close item %s: %w", id, err)
	}
	return nil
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
	if w.id == "" && r.now().Sub(w.since) >= r.After {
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
	if w.id == "" {
		return nil
	}
	return r.finish(ctx, w.id)
}

func (r *Router) file(ctx context.Context, p Pane, w *watch, menu dialog.Menu) error {
	owner := p.Name
	if owner == "" {
		owner = "agentbus"
	}
	question := fmt.Sprintf("%s is waiting on a %s\n\n- pane: %s\n- open for more than %s\n- answer in the original terminal",
		oneLine(owner, 40), menu.Rule, oneLine(p.Handle, 100), strings.Replace(r.After.String(), "m0s", "m", 1))
	id, err := r.Decider.Ask(ctx, Ask{
		Owner: owner, Question: question, Verbatim: menu.Text, Handle: p.Handle, Fingerprint: w.fp,
	})
	if err != nil {
		return fmt.Errorf("file the dialog of %s: %w", p.Handle, err)
	}
	w.id = id
	r.logf("dialog relay: filed %s for %s", id, p.Handle)
	return nil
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
