package source

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// Transition is one outgoing workflow transition from a status.
type Transition struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	To     string `json:"to"`
	ToDone bool   `json:"to_done,omitempty"` //nolint:tagliatelle // persisted cache JSON field
}

// WorkflowKey identifies one workflow transition table within a source.
// Project is the project key (such as "PRJ") and Workflow is the workflow
// identifier (such as the issue type "Task").
type WorkflowKey struct {
	Project  string
	Workflow string
}

// WorkflowGraph maps a starting status name to the transitions available from it.
type WorkflowGraph map[string][]Transition

// Clone returns a deep copy of g.
func (g WorkflowGraph) Clone() WorkflowGraph {
	if g == nil {
		return nil
	}
	out := make(WorkflowGraph, len(g))
	for status, trs := range g {
		out[status] = slices.Clone(trs)
	}
	return out
}

// ClaimStep is one transition step taken while moving an item to its claim status.
type ClaimStep struct {
	From       string     `json:"from"`
	To         string     `json:"to"`
	Transition Transition `json:"transition"`
}

// ClaimPath is a resolved sequence of transitions from Start to Target.
// When UnknownBeyond is non-empty, no known path reached Target and Steps
// ends at the non-terminal status UnknownBeyond whose outgoing transitions
// are absent from the graph.
type ClaimPath struct {
	Start         string      `json:"start"`
	Target        string      `json:"target"`
	Steps         []ClaimStep `json:"steps"`
	UnknownBeyond string      `json:"unknown_beyond,omitempty"` //nolint:tagliatelle // snake_case workflow JSON field
}

// Statuses returns every status visited along the path, starting with Start.
func (p ClaimPath) Statuses() []string {
	if p.Start == "" && len(p.Steps) == 0 {
		return nil
	}
	out := make([]string, 0, len(p.Steps)+1)
	out = append(out, p.Start)
	for _, step := range p.Steps {
		out = append(out, step.To)
	}
	return out
}

// String formats the path as "<status A> -> <status B> -> <target>".
func (p ClaimPath) String() string {
	return strings.Join(p.Statuses(), " -> ")
}

// Via formats a non-empty transition path as "claimed via: <status A> -> ...".
// It returns empty when no transitions were required.
func (p ClaimPath) Via() string {
	if len(p.Steps) == 0 {
		return ""
	}
	return "claimed via: " + p.String()
}

// FormatClaimPath formats a recorded list of statuses as "<A> -> <B> -> <C>".
func FormatClaimPath(statuses []string) string {
	return strings.Join(statuses, " -> ")
}

// NoClaimPathError reports that no valid forward transition path reaches the
// desired claim target from the item's current status.
type NoClaimPathError struct {
	Target     string
	From       string
	Mirror     string
	Available  []string
	Candidates []string
}

func (e *NoClaimPathError) Error() string {
	avail := "none"
	if len(e.Available) > 0 {
		avail = strings.Join(e.Available, ", ")
	}
	var b strings.Builder
	if len(e.Candidates) > 0 {
		fmt.Fprintf(&b, "no unambiguous transition to %s", e.Target)
	} else {
		fmt.Fprintf(&b, "no transition to %s", e.Target)
	}
	if e.From != "" {
		fmt.Fprintf(&b, " from %s", e.From)
	}
	if e.Mirror != "" && e.Mirror != e.From {
		fmt.Fprintf(&b, " (mirror: %s)", e.Mirror)
	}
	if len(e.Candidates) > 0 {
		fmt.Fprintf(&b, "; candidates: %s", strings.Join(e.Candidates, ", "))
	}
	fmt.Fprintf(&b, "; available: %s", avail)
	return b.String()
}

// PartialClaimError reports that a multi-step claim failed partway through,
// naming the step that failed and the status the item was left in.
type PartialClaimError struct {
	ItemID        string
	FailedStep    ClaimStep
	StepIndex     int // 1-based step index that failed.
	TotalSteps    int
	Completed     []ClaimStep
	CurrentStatus string
	Err           error
}

func (e *PartialClaimError) Error() string {
	label := e.FailedStep.Transition.Name
	if label == "" {
		label = e.FailedStep.Transition.ID
	}
	stepDesc := fmt.Sprintf("%s -> %s", e.FailedStep.From, e.FailedStep.To)
	if label != "" {
		stepDesc += fmt.Sprintf(" via %q", label)
	}
	return fmt.Sprintf("step %d/%d (%s) failed: %v (item left in status %q)",
		e.StepIndex, e.TotalSteps, stepDesc, e.Err, e.CurrentStatus)
}

func (e *PartialClaimError) Unwrap() error { return e.Err }

// TransitionReader is an optional interface implemented by sources that expose
// the workflow transitions currently available for an item.
type TransitionReader interface {
	Transitions(ctx context.Context, id string) ([]Transition, error)
}

// TransitionApplier is an optional interface implemented by sources that can
// execute a single workflow transition step on an item without assigning or
// adding claim labels.
type TransitionApplier interface {
	ApplyTransition(ctx context.Context, id string, step ClaimStep) error
}

// WorkflowReader is an optional interface implemented by sources that can return
// the full workflow transition graph for a (project, workflow) pair.
type WorkflowReader interface {
	WorkflowTransitions(ctx context.Context, project, workflow string) (WorkflowGraph, error)
}

// ReadTransitions returns the currently available workflow transitions for id
// when src implements TransitionReader, or ErrNotSupported otherwise.
func ReadTransitions(ctx context.Context, src Source, id string) ([]Transition, error) {
	tr, ok := src.(TransitionReader)
	if !ok {
		return nil, ErrNotSupported
	}
	return tr.Transitions(ctx, id) //nolint:wrapcheck // caller adds command context
}

// ApplyTransition executes step on id when src implements TransitionApplier,
// or returns ErrNotSupported otherwise.
func ApplyTransition(ctx context.Context, src Source, id string, step ClaimStep) error {
	ta, ok := src.(TransitionApplier)
	if !ok {
		return ErrNotSupported
	}
	return ta.ApplyTransition(ctx, id, step) //nolint:wrapcheck // caller adds command context
}

// ReadWorkflowTransitions returns the workflow transition graph for
// (project, workflow) when src implements WorkflowReader, or ErrNotSupported
// otherwise.
func ReadWorkflowTransitions(ctx context.Context, src Source, project, workflow string) (WorkflowGraph, error) {
	wr, ok := src.(WorkflowReader)
	if !ok {
		return nil, ErrNotSupported
	}
	return wr.WorkflowTransitions(ctx, project, workflow) //nolint:wrapcheck // caller adds command context
}

// ProjectKey returns the project prefix of a PROJECT-NUMBER item ID, or empty
// for IDs without a project prefix (such as GitHub owner/repo#N IDs).
func ProjectKey(id string) string {
	if id == "" || strings.ContainsAny(id, "/#") {
		return ""
	}
	project, rest, ok := strings.Cut(id, "-")
	if !ok || project == "" || rest == "" {
		return ""
	}
	return project
}

// WorkflowKeyFor returns the (Project, Workflow) cache key for it.
func WorkflowKeyFor(it Item) WorkflowKey {
	return WorkflowKey{
		Project:  ProjectKey(it.ID),
		Workflow: it.Type,
	}
}

var terminalTokens = map[string]struct{}{
	"done":      {},
	"closed":    {},
	"rejected":  {},
	"cancelled": {},
	"canceled":  {},
	"resolved":  {},
	"declined":  {},
	"obsolete":  {},
	"duplicate": {},
	"merged":    {},
	"released":  {},
	"invalid":   {},
	"wontfix":   {},
	"wontdo":    {},
	"wont":      {},
}

var terminalPhrases = map[string]struct{}{
	"won't do":  {},
	"wont do":   {},
	"won't fix": {},
	"wont fix":  {},
}

var toDoStatusPhrases = map[string]struct{}{
	"to do":                       {},
	"todo":                        {},
	"ready":                       {},
	"ready for dev":               {},
	"ready for development":       {},
	"ready for work":              {},
	"ready for engineering":       {},
	"ready for implementation":    {},
	"ready for pickup":            {},
	"ready for sprint":            {},
	"ready to start":              {},
	"ready to work":               {},
	"ready to develop":            {},
	"ready to implement":          {},
	"ready to begin":              {},
	"dev ready":                   {},
	"development ready":           {},
	"selected":                    {},
	"selected for development":    {},
	"selected for dev":            {},
	"selected for work":           {},
	"selected for sprint":         {},
	"selected for engineering":    {},
	"selected for implementation": {},
}

var validateTransitionPhrases = map[string]struct{}{
	"valid":                  {},
	"validate":               {},
	"validated":              {},
	"mark valid":             {},
	"mark as valid":          {},
	"confirm valid":          {},
	"select":                 {},
	"select for development": {},
	"select for dev":         {},
	"select for work":        {},
	"select for sprint":      {},
	"mark ready":             {},
	"move to ready":          {},
	"move to to do":          {},
	"move to todo":           {},
}

// IsTerminalStatus reports whether a status is a terminal/closed/rejected/
// merged/released/invalid/won't-style status that multi-step claims must never
// traverse through as an intermediate step.
func IsTerminalStatus(name string, toDone bool) bool {
	if toDone {
		return true
	}
	lower := strings.ToLower(strings.TrimSpace(name))
	if lower == "" {
		return false
	}
	if _, ok := terminalPhrases[lower]; ok {
		return true
	}
	words := splitWords(lower)
	for i, tok := range words {
		if _, ok := terminalTokens[tok]; ok {
			return true
		}
		if tok == "won" && i+1 < len(words) && words[i+1] == "t" {
			return true
		}
	}
	return false
}

func isToDoStyleStatus(name string) bool {
	words := splitWords(strings.ToLower(strings.TrimSpace(name)))
	if len(words) == 0 {
		return false
	}
	joined := strings.Join(words, " ")
	if _, ok := toDoStatusPhrases[joined]; ok {
		return true
	}
	for i, w := range words {
		if w == "todo" || (w == "to" && i+1 < len(words) && words[i+1] == "do") {
			return true
		}
	}
	return false
}

func isToDoOrValidateTransition(tr Transition) bool {
	if isToDoStyleStatus(tr.To) {
		return true
	}
	words := splitWords(strings.ToLower(strings.TrimSpace(tr.Name)))
	if len(words) == 0 {
		return false
	}
	joined := strings.Join(words, " ")
	if _, ok := validateTransitionPhrases[joined]; ok {
		return true
	}
	return isToDoStyleStatus(tr.Name)
}

func splitWords(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < '0' || r > '9')
	})
}

// ClaimPathOptions configures intermediate-step filtering and unknown-beyond
// selection for FindClaimPathWithOptions.
type ClaimPathOptions struct {
	// Exclude lists statuses already visited in a live claim (never revisited).
	Exclude map[string]bool
	// NeverTraverse lists statuses that multi-step claims must never traverse
	// as intermediate steps (matched case-insensitively).
	NeverTraverse []string
	// AllowedIntermediates, when non-nil, restricts intermediate steps strictly
	// to transitions whose target status, transition name, or transition ID
	// matches an entry in this list (matched case-insensitively). An explicit
	// non-nil empty slice disallows all intermediate steps.
	AllowedIntermediates []string
	// HintGraphs are additional cached workflow graphs (for example sibling
	// workflows in the same project) consulted only when choosing among
	// unknown-beyond frontiers to prefer a status that already has known
	// transitions leading to the target.
	HintGraphs []WorkflowGraph
}

// FindClaimPath finds the shortest forward-only sequence of transitions from
// startStatus to targetStatus (or to a transition matching targetTransition
// when targetStatus is empty) in graph using strict default intermediate rules.
//
// Direct transitions (1 step) follow the standard claim_transition selection
// rules. Multi-step paths use breadth-first search, never traversing through
// terminal-looking or unrelated statuses and never revisiting a status. When
// no known path reaches the target but a uniquely eligible intermediate step
// leads to a status whose outgoing transitions are absent from graph, it
// returns that prefix path with UnknownBeyond set. Otherwise it returns
// *NoClaimPathError naming the target and available statuses.
func FindClaimPath(startStatus, targetStatus, targetTransition string, graph WorkflowGraph) (ClaimPath, error) {
	return FindClaimPathWithOptions(startStatus, targetStatus, targetTransition, graph, ClaimPathOptions{})
}

// FindClaimPathExcluding behaves like FindClaimPath while refusing to traverse
// into any status present in exclude (such as statuses already visited during
// a live multi-step claim).
func FindClaimPathExcluding(startStatus, targetStatus, targetTransition string, graph WorkflowGraph, exclude map[string]bool) (ClaimPath, error) {
	return FindClaimPathWithOptions(startStatus, targetStatus, targetTransition, graph, ClaimPathOptions{
		Exclude: exclude,
	})
}

type claimSearchNode struct {
	status string
	steps  []ClaimStep
}

// FindClaimPathWithOptions finds the shortest forward-only sequence of
// transitions from startStatus to targetStatus (or targetTransition) in graph
// under opts.
func FindClaimPathWithOptions(startStatus, targetStatus, targetTransition string, graph WorkflowGraph, opts ClaimPathOptions) (ClaimPath, error) {
	if targetStatus != "" && startStatus == targetStatus {
		return ClaimPath{Start: startStatus, Target: targetStatus}, nil
	}

	queue := []claimSearchNode{{status: startStatus}}
	visited := make(map[string]bool, len(opts.Exclude)+1)
	for st, skip := range opts.Exclude {
		if skip {
			visited[st] = true
		}
	}
	visited[startStatus] = true
	var (
		available []string
		seenAvail = map[string]struct{}{}
		unknowns  []claimSearchNode
	)
	recordAvail := func(tr Transition) {
		label := tr.To
		if targetStatus == "" && targetTransition != "" && tr.Name != "" {
			if tr.To != "" && tr.Name != tr.To {
				label = fmt.Sprintf("%s (%s)", tr.Name, tr.To)
			} else {
				label = tr.Name
			}
		}
		if label == "" {
			return
		}
		if _, ok := seenAvail[label]; ok {
			return
		}
		seenAvail[label] = struct{}{}
		available = append(available, label)
	}

	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		trs, known := graph[cur.status]
		if !known {
			if len(cur.steps) > 0 {
				unknowns = append(unknowns, cur)
			}
			continue
		}
		if len(trs) == 0 {
			continue
		}
		// Check whether any outgoing transition from cur.status hits the goal.
		chosen, matched, err := selectGoalTransition(targetStatus, targetTransition, trs)
		if err != nil {
			return ClaimPath{}, err
		}
		if matched {
			steps := append(slices.Clone(cur.steps), ClaimStep{
				From:       cur.status,
				To:         chosen.To,
				Transition: chosen,
			})
			return ClaimPath{
				Start:  startStatus,
				Target: chosen.To,
				Steps:  steps,
			}, nil
		}
		// Enqueue allowed, non-terminal, unvisited intermediate statuses.
		for _, tr := range trs {
			if tr.To != startStatus || cur.status == startStatus {
				recordAvail(tr)
			}
			if tr.To == "" || visited[tr.To] || !isAllowedIntermediate(tr, opts) {
				continue
			}
			visited[tr.To] = true
			nextSteps := append(slices.Clone(cur.steps), ClaimStep{
				From:       cur.status,
				To:         tr.To,
				Transition: tr,
			})
			queue = append(queue, claimSearchNode{status: tr.To, steps: nextSteps})
		}
	}

	target := targetStatus
	if target == "" {
		target = targetTransition
	}

	if len(unknowns) > 0 {
		chosen, ambiguous := selectUnknownBeyond(startStatus, targetStatus, targetTransition, unknowns, opts)
		if chosen != nil {
			return ClaimPath{
				Start:         startStatus,
				Target:        targetStatus,
				Steps:         chosen.steps,
				UnknownBeyond: chosen.status,
			}, nil
		}
		return ClaimPath{}, &NoClaimPathError{
			Target:     target,
			From:       startStatus,
			Available:  available,
			Candidates: ambiguous,
		}
	}

	return ClaimPath{}, &NoClaimPathError{
		Target:    target,
		From:      startStatus,
		Available: available,
	}
}

func isAllowedIntermediate(tr Transition, opts ClaimPathOptions) bool {
	if IsTerminalStatus(tr.To, tr.ToDone) {
		return false
	}
	if matchesStatusList(tr.To, opts.NeverTraverse) {
		return false
	}
	if opts.AllowedIntermediates != nil {
		return allowedIntermediateRank(tr, opts.AllowedIntermediates) >= 0
	}
	return isToDoOrValidateTransition(tr)
}

func matchesStatusList(status string, list []string) bool {
	for _, entry := range list {
		if entry != "" && strings.EqualFold(status, entry) {
			return true
		}
	}
	return false
}

func allowedIntermediateRank(tr Transition, list []string) int {
	for i, entry := range list {
		if entry == "" {
			continue
		}
		if strings.EqualFold(tr.To, entry) ||
			(tr.Name != "" && strings.EqualFold(tr.Name, entry)) ||
			(tr.ID != "" && strings.EqualFold(tr.ID, entry)) {
			return i
		}
	}
	return -1
}

// selectUnknownBeyond picks a safe unknown-beyond frontier from unknowns:
//  1. Prefer a candidate that already has known transitions leading to the
//     target in opts.HintGraphs (shortest total path, breaking ties by
//     opts.AllowedIntermediates order when configured).
//  2. Otherwise, when opts.AllowedIntermediates is configured, prefer the
//     candidate matching the earliest allow-list entry (and fewest steps).
//  3. Otherwise, allow only a single unambiguous to-do/validate-style frontier
//     and refuse with the candidate status names when multiple remain.
func selectUnknownBeyond(
	startStatus, targetStatus, targetTransition string,
	unknowns []claimSearchNode,
	opts ClaimPathOptions,
) (*claimSearchNode, []string) {
	if len(opts.HintGraphs) > 0 {
		var best []claimSearchNode
		bestTotal := 0
		for _, u := range unknowns {
			hintSteps, ok := knownHintSteps(startStatus, targetStatus, targetTransition, u, opts)
			if !ok {
				continue
			}
			total := len(u.steps) + hintSteps
			if len(best) == 0 || total < bestTotal {
				best = []claimSearchNode{u}
				bestTotal = total
			} else if total == bestTotal {
				best = append(best, u)
			}
		}
		if len(best) == 1 {
			return &best[0], nil
		}
		if len(best) > 1 {
			if len(opts.AllowedIntermediates) > 0 {
				narrowed := filterByAllowedRank(best, opts.AllowedIntermediates)
				if len(narrowed) == 1 {
					return &narrowed[0], nil
				}
				return nil, candidateStatuses(narrowed)
			}
			return nil, candidateStatuses(best)
		}
	}

	if opts.AllowedIntermediates != nil {
		narrowed := filterByAllowedRank(unknowns, opts.AllowedIntermediates)
		narrowed = filterByFewestSteps(narrowed)
		if len(narrowed) == 1 {
			return &narrowed[0], nil
		}
		return nil, candidateStatuses(narrowed)
	}

	if len(unknowns) == 1 {
		return &unknowns[0], nil
	}
	return nil, candidateStatuses(unknowns)
}

func knownHintSteps(startStatus, targetStatus, targetTransition string, u claimSearchNode, opts ClaimPathOptions) (int, bool) {
	prefixVisited := make(map[string]bool, len(opts.Exclude)+len(u.steps)+1)
	for st, skip := range opts.Exclude {
		if skip {
			prefixVisited[st] = true
		}
	}
	prefixVisited[startStatus] = true
	for _, step := range u.steps {
		prefixVisited[step.From] = true
		prefixVisited[step.To] = true
	}
	delete(prefixVisited, u.status)

	hintOpts := ClaimPathOptions{
		Exclude:              prefixVisited,
		NeverTraverse:        opts.NeverTraverse,
		AllowedIntermediates: opts.AllowedIntermediates,
	}
	best := 0
	found := false
	for _, hg := range opts.HintGraphs {
		if _, exists := hg[u.status]; !exists {
			continue
		}
		p, err := FindClaimPathWithOptions(u.status, targetStatus, targetTransition, hg, hintOpts)
		if err != nil || p.UnknownBeyond != "" {
			continue
		}
		if !found || len(p.Steps) < best {
			best = len(p.Steps)
			found = true
		}
	}
	return best, found
}

func filterByAllowedRank(nodes []claimSearchNode, allowed []string) []claimSearchNode {
	var best []claimSearchNode
	bestRank := -1
	for _, n := range nodes {
		if len(n.steps) == 0 {
			continue
		}
		rank := allowedIntermediateRank(n.steps[0].Transition, allowed)
		if rank < 0 {
			continue
		}
		if bestRank < 0 || rank < bestRank {
			bestRank = rank
			best = []claimSearchNode{n}
		} else if rank == bestRank {
			best = append(best, n)
		}
	}
	return best
}

func filterByFewestSteps(nodes []claimSearchNode) []claimSearchNode {
	var best []claimSearchNode
	for _, n := range nodes {
		if len(best) == 0 || len(n.steps) < len(best[0].steps) {
			best = []claimSearchNode{n}
		} else if len(n.steps) == len(best[0].steps) {
			best = append(best, n)
		}
	}
	return best
}

func candidateStatuses(nodes []claimSearchNode) []string {
	out := make([]string, 0, len(nodes))
	for _, n := range nodes {
		out = append(out, n.status)
	}
	return out
}

// selectGoalTransition checks if any transition in list reaches the goal
// defined by targetStatus and targetTransition.
// When matched is false and err is nil, no transition in list hits the goal.
func selectGoalTransition(targetStatus, targetTransition string, list []Transition) (Transition, bool, error) {
	if targetStatus == "" {
		var hits []Transition
		for _, tr := range list {
			if tr.ID == targetTransition || tr.Name == targetTransition {
				hits = append(hits, tr)
			}
		}
		switch len(hits) {
		case 0:
			return Transition{}, false, nil
		case 1:
			return hits[0], true, nil
		default:
			return Transition{}, false, fmt.Errorf("expected one transition matching %q, found %d", targetTransition, len(hits))
		}
	}

	var landing []Transition
	for _, tr := range list {
		if tr.To == targetStatus {
			landing = append(landing, tr)
		}
	}
	if len(landing) == 0 {
		return Transition{}, false, nil
	}
	if len(landing) == 1 {
		return landing[0], true, nil
	}
	var named []Transition
	for _, tr := range landing {
		if tr.Name == targetStatus {
			named = append(named, tr)
		}
	}
	if len(named) == 1 {
		return named[0], true, nil
	}
	if targetTransition != "" {
		var hits []Transition
		for _, tr := range landing {
			if tr.ID == targetTransition || tr.Name == targetTransition {
				hits = append(hits, tr)
			}
		}
		switch len(hits) {
		case 1:
			return hits[0], true, nil
		case 0:
			return Transition{}, false, fmt.Errorf("expected claim_transition %q to match one transition to %q, found none", targetTransition, targetStatus)
		default:
			return Transition{}, false, fmt.Errorf("expected one transition to %q for claim_transition %q, found %d", targetStatus, targetTransition, len(hits))
		}
	}
	ordered := slices.Clone(landing)
	slices.SortStableFunc(ordered, func(a, b Transition) int {
		if lessTransitionID(a.ID, b.ID) {
			return -1
		}
		if lessTransitionID(b.ID, a.ID) {
			return 1
		}
		return 0
	})
	return ordered[0], true, nil
}

func lessTransitionID(a, b string) bool {
	ai, aErr := strconv.Atoi(a)
	bi, bErr := strconv.Atoi(b)
	if aErr == nil && bErr == nil && ai != bi {
		return ai < bi
	}
	return a < b
}
