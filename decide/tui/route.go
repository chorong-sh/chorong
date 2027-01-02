package tui

import (
	"strings"

	"github.com/chorong-sh/chorong/decide"
)

// routeChoices is the key help after the reply route warning.
func routeChoices() string {
	return "  " +
		buttonLabel("worker", "w", false, 0) + "  " +
		buttonLabel("both", "b", false, 0) + "  " +
		buttonLabel("owner only", "o", false, 0) + "  " +
		buttonLabel("cancel", "Esc", false, 0)
}

// askRoute holds a reply to item behind the route prompt when another
// agent is working on it and no route was picked for this reply yet.
func (m *Model) askRoute(item *decide.Item) bool {
	if m.replyRoute != "" || !item.HasOtherWorker() {
		return false
	}
	m.confirmKind = confirmRoute
	m.status = decide.RouteWarning(item) + routeChoices()
	return true
}

// routeKey answers the route prompt. w, b, and o send to the worker,
// both, or the owner only. n and Esc cancel and keep the draft.
func (m *Model) routeKey(r rune) error {
	switch r {
	case 'n', 'N', '\x1b':
		m.confirmKind = confirmNone
		m.status = ""
		return nil
	}
	route := replyRouteChoice(string(r))
	if route == "" {
		return nil
	}
	m.confirmKind = confirmNone
	m.replyRoute = route
	return m.submitReply()
}

func replyRouteChoice(key string) string {
	switch strings.ToLower(key) {
	case "w":
		return decide.RouteWorker
	case "b":
		return decide.RouteBoth
	case "o":
		return decide.RouteOwner
	default:
		return ""
	}
}
