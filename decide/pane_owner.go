package decide

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/chorong-sh/chorong/pkg/hubcall"
)

// checkRawPaneOwner verifies that a raw herdr pane target still belongs to
// item's owner before typing an answer into it.
//
// When agentbus is unavailable or cannot be queried, it degrades cleanly and
// lets delivery proceed so standalone decide works without agentbus. When
// agentbus reports registered agents and the target pane holds a different
// agent (or no active registered agent), delivery is held without typing.
func checkRawPaneOwner(item *Item, target Target, cfg Config) (Delivery, error, bool) {
	if item == nil || target.Scheme != SchemeHerdr || strings.TrimSpace(target.Address) == "" {
		return Delivery{}, nil, false
	}
	owner := strings.TrimSpace(item.Owner)
	if owner == "" {
		return Delivery{}, nil, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), cfg.BusListTimeout())
	defer cancel()
	agents, err := ListBusAgents(ctx, ExecAgentbus, time.Now())
	if err != nil {
		slog.Debug("decide: skip raw pane owner check; agentbus unavailable", "id", item.ID, "pane", target.Address, "err", err)
		return Delivery{}, nil, false
	}
	found := paneRegisteredAgents(agents, target.Address, target.Machine, LocalMachine(cfg))
	if paneOwnerMatches(item, cfg, agents, found) {
		return Delivery{}, nil, false
	}
	targetWire := target.Address
	if target.Machine != "" {
		targetWire = target.Address + "@" + target.Machine
	}
	reason := ownerPaneChangedReason(owner, found)
	derr := logDelivery(item.ID, fmt.Errorf("notify: %s", reason))
	return Delivery{
		Target:  targetWire,
		Outcome: OutcomeHeld,
		Reason:  reason,
	}, derr, true
}

func ownerPaneChangedReason(owner string, found []string) string {
	if len(found) == 0 {
		return fmt.Sprintf("%s: owner %s, no registered agent", ReasonOwnerPaneChanged, owner)
	}
	return fmt.Sprintf("%s: owner %s, found %s", ReasonOwnerPaneChanged, owner, strings.Join(found, ", "))
}

// paneRegisteredAgents returns the sorted, deduplicated names of active
// agentbus agents currently registered in (pane, targetMachine).
func paneRegisteredAgents(agents []BusAgent, pane, targetMachine, localMachine string) []string {
	seen := map[string]bool{}
	var found []string
	for _, a := range agents {
		if a.Name == "" || isInactiveLiveness(a.Liveness) {
			continue
		}
		if !busHandleMatchesPane(a.Handle, pane, targetMachine, localMachine) {
			continue
		}
		if !seen[a.Name] {
			seen[a.Name] = true
			found = append(found, a.Name)
		}
	}
	slices.Sort(found)
	return found
}

func isInactiveLiveness(liveness string) bool {
	switch strings.ToLower(strings.TrimSpace(liveness)) {
	case "dead", "gone":
		return true
	default:
		return false
	}
}

// busHandleMatchesPane reports whether an agentbus handle refers to pane on
// targetMachine (empty meaning this machine, optionally labeled localMachine).
func busHandleMatchesPane(handle, pane, targetMachine, localMachine string) bool {
	handle = strings.TrimSpace(handle)
	pane = strings.TrimSpace(pane)
	targetMachine = strings.TrimSpace(targetMachine)
	localMachine = strings.TrimSpace(localMachine)
	if handle == "" || pane == "" {
		return false
	}
	if strings.HasPrefix(handle, HerdrPanePrefix) {
		hMachine, _, hPane, err := hubcall.ParseHandle(handle)
		if err != nil || hPane != pane {
			return false
		}
		return machineMatches(hMachine, targetMachine, localMachine)
	}
	if m, rest, ok := strings.Cut(handle, "/"); ok && !strings.Contains(rest, "/") {
		if rest != pane {
			return false
		}
		if targetMachine != "" {
			return machineMatches(m, targetMachine, localMachine)
		}
		if localMachine != "" {
			return m == hubcall.LocalMachine || m == localMachine
		}
		return true
	}
	if targetMachine != "" {
		return false
	}
	return SamePane(handle, pane)
}

func machineMatches(handleMachine, targetMachine, localMachine string) bool {
	if targetMachine == "" {
		return handleMachine == hubcall.LocalMachine || (localMachine != "" && handleMachine == localMachine)
	}
	if handleMachine == targetMachine {
		return true
	}
	return localMachine != "" && targetMachine == localMachine && handleMachine == hubcall.LocalMachine
}

// paneOwnerMatches reports whether any active agent name in found corresponds
// to item's owner (directly, via AskingAgent, via contactAliases, or via a
// unique short suffix among registered bus names). It intentionally never
// resolves through the pane's current occupant.
func paneOwnerMatches(item *Item, cfg Config, agents []BusAgent, found []string) bool {
	if len(found) == 0 {
		return false
	}
	aliases := normalizeAliases(cfg.ContactAliases)
	suffix := uniqueBusSuffixes(agents)
	candidates := map[string]bool{}
	addCandidate := func(raw string) {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return
		}
		candidates[raw] = true
		resolved := followAlias(aliases, raw)
		candidates[resolved] = true
		if !strings.Contains(resolved, ":") {
			if full, ok := suffix[resolved]; ok {
				candidates[full] = true
			}
		}
	}
	addCandidate(item.Owner)
	addCandidate(item.AskingAgent)
	for _, name := range found {
		if candidates[name] || candidates[followAlias(aliases, name)] {
			return true
		}
	}
	return false
}

func followAlias(aliases map[string]string, name string) string {
	cur := name
	seen := map[string]bool{cur: true}
	for {
		next := strings.TrimSpace(aliases[cur])
		if next == "" || seen[next] {
			return cur
		}
		seen[next] = true
		cur = next
	}
}

func uniqueBusSuffixes(agents []BusAgent) map[string]string {
	counts := map[string]int{}
	for _, a := range agents {
		name := strings.TrimSpace(a.Name)
		if name == "" {
			continue
		}
		counts[lastNameSegment(name)]++
	}
	out := map[string]string{}
	for _, a := range agents {
		name := strings.TrimSpace(a.Name)
		if name == "" {
			continue
		}
		seg := lastNameSegment(name)
		if counts[seg] == 1 && seg != name {
			out[seg] = name
		}
	}
	return out
}
