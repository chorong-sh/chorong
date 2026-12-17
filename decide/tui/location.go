package tui

import (
	"context"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/chorong-sh/chorong/decide"
	"github.com/chorong-sh/chorong/pkg/hubcall"
)

// locationMsg is the herdr lookup result for item id's owner.
type locationMsg struct {
	id  string
	loc decide.OwnerLocation
}

// ownerLocation is the cached owner location of it, or its stored pane
// until the lookup returns.
func (m *Model) ownerLocation(it *decide.Item) decide.OwnerLocation {
	if loc, ok := m.locations[it.ID]; ok {
		return loc
	}
	return m.store().OwnerPane(it)
}

// locateCmd looks up the open item's owner in herdr off the update
// loop, once each time the item is opened.
func (m *Model) locateCmd() tea.Cmd {
	if !m.locateWant {
		return nil
	}
	m.locateWant = false
	if m.detail == nil {
		return nil
	}
	pending := m.store().OwnerPane(m.detail)
	if pending.Pane == "" {
		return nil
	}
	item := *m.detail
	store := m.store()
	return func() tea.Msg {
		return locationMsg{id: item.ID, loc: store.Locate(context.Background(), &item)}
	}
}

func (m *Model) setLocation(msg locationMsg) {
	if m.locations == nil {
		m.locations = map[string]decide.OwnerLocation{}
	}
	m.locations[msg.id] = msg.loc
}

// focusMsg carries the status after a jump and any fresh owner location.
type focusMsg struct {
	status   string
	location *locationMsg
}

// ownerHasTab reports whether the open item's owner has a focusable terminal
// tab (or a herdr pane whose location lookup is still in flight).
func (m *Model) ownerHasTab() bool {
	if m.detail == nil {
		return false
	}
	if loc, ok := m.locations[m.detail.ID]; ok {
		return loc.State == decide.LocationLive && loc.WorkspaceID != "" && loc.TabID != ""
	}
	target := decide.ParseTarget(m.detail.NotifyPane, m.detail.NotifyMachine)
	return target.Scheme == decide.SchemeHerdr && target.Address != ""
}

// jumpToOwner asks Update to focus the open item's owner tab from its
// cached location. It leaves the inbox and the item as they are.
func (m *Model) jumpToOwner() {
	if m.detail == nil {
		return
	}
	loc, ok := m.locations[m.detail.ID]
	if !ok {
		loc = m.store().OwnerPane(m.detail)
		target := decide.ParseTarget(m.detail.NotifyPane, m.detail.NotifyMachine)
		if target.Scheme == decide.SchemeHerdr && target.Address != "" {
			m.status = "owner location still loading"
			return
		}
	}
	m.focusWant = &loc
}

// focusCmd runs the jump jumpToOwner asked for off the update loop.
func (m *Model) focusCmd() tea.Cmd {
	if m.focusWant == nil {
		return nil
	}
	loc := *m.focusWant
	m.focusWant = nil
	store := m.store()
	if m.detail != nil && decide.ParseTarget(m.detail.NotifyPane, m.detail.NotifyMachine).Scheme == decide.SchemeAgentbus {
		item := *m.detail
		return func() tea.Msg {
			ctx := context.Background()
			fresh := store.Locate(ctx, &item)
			return focusMsg{status: store.Focus(ctx, fresh), location: &locationMsg{id: item.ID, loc: fresh}}
		}
	}
	return func() tea.Msg {
		return focusMsg{status: store.Focus(context.Background(), loc)}
	}
}

// localBusOwnerPane looks up the exact bus name and accepts only a live
// registration on this Herdr server.
func (b *LocalBackend) localBusOwnerPane(ctx context.Context, name string) string {
	if name == "" {
		return ""
	}
	agents, err := b.listBusAgents(ctx, b.now())
	if err != nil {
		return ""
	}
	for _, agent := range agents {
		if agent.Name != name || agent.Liveness != "alive" {
			continue
		}
		machine, _, pane, err := hubcall.ParseHandle(agent.Handle)
		if err == nil && machine == hubcall.LocalMachine {
			return pane
		}
	}
	return ""
}
