package syncer

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/chorong-sh/chorong/factory/internal/source"
	"github.com/chorong-sh/chorong/factory/internal/store"
)

// refreshWorkflows fetches and caches workflow transitions for open items in
// name, once per (project, workflow) via WorkflowReader or once per distinct
// (project, workflow, status) via TransitionReader.
// Sources that do not support transition discovery are skipped without error.
func refreshWorkflows(ctx context.Context, st *store.Store, name string, src source.Source, full bool, now time.Time) error {
	items, err := st.Items(ctx, name)
	if err != nil {
		return err //nolint:wrapcheck // propagate context cancellation
	}
	workflows, samples := collectWorkflowSamples(items)
	if len(workflows) == 0 {
		if full {
			return st.PruneWorkflowTransitions(ctx, name, nil) //nolint:wrapcheck // propagate context cancellation
		}
		return nil
	}

	if graphs, ok, err := fetchViaWorkflowReader(ctx, name, src, workflows, samples); err != nil {
		return err
	} else if ok {
		return st.ReplaceWorkflowTransitions(ctx, name, graphs, now) //nolint:wrapcheck // propagate context cancellation
	}

	graphs, supported, err := fetchViaTransitionReader(ctx, name, src, samples)
	if err != nil {
		return err
	}
	if !supported {
		return nil
	}
	if err := st.UpsertWorkflowTransitions(ctx, name, graphs, now); err != nil {
		return err //nolint:wrapcheck // propagate context cancellation
	}
	if full {
		keep := make(map[source.WorkflowKey]bool, len(workflows))
		for _, wk := range workflows {
			keep[wk] = true
		}
		if err := st.PruneWorkflowTransitions(ctx, name, keep); err != nil {
			return err //nolint:wrapcheck // propagate context cancellation
		}
	}
	return nil
}

type statusSample struct {
	key        source.WorkflowKey
	fromStatus string
	itemID     string
}

func collectWorkflowSamples(items []source.Item) ([]source.WorkflowKey, []statusSample) {
	wkSeen := make(map[source.WorkflowKey]struct{})
	type sampleKey struct {
		wk     source.WorkflowKey
		status string
	}
	sampleByKey := make(map[sampleKey]string)
	for i := range items {
		it := items[i]
		if it.Done {
			continue
		}
		wk := source.WorkflowKeyFor(it)
		if wk.Project == "" {
			continue
		}
		wkSeen[wk] = struct{}{}
		sk := sampleKey{wk: wk, status: it.State}
		if prev, ok := sampleByKey[sk]; !ok || it.ID < prev {
			sampleByKey[sk] = it.ID
		}
	}
	workflows := make([]source.WorkflowKey, 0, len(wkSeen))
	for wk := range wkSeen {
		workflows = append(workflows, wk)
	}
	slices.SortFunc(workflows, compareWorkflowKey)

	samples := make([]statusSample, 0, len(sampleByKey))
	for sk, id := range sampleByKey {
		samples = append(samples, statusSample{
			key:        sk.wk,
			fromStatus: sk.status,
			itemID:     id,
		})
	}
	slices.SortFunc(samples, func(a, b statusSample) int {
		if c := compareWorkflowKey(a.key, b.key); c != 0 {
			return c
		}
		return strings.Compare(a.fromStatus, b.fromStatus)
	})
	return workflows, samples
}

func compareWorkflowKey(a, b source.WorkflowKey) int {
	if c := strings.Compare(a.Project, b.Project); c != 0 {
		return c
	}
	return strings.Compare(a.Workflow, b.Workflow)
}

func fetchViaWorkflowReader(ctx context.Context, name string, src source.Source, workflows []source.WorkflowKey, samples []statusSample) (map[source.WorkflowKey]source.WorkflowGraph, bool, error) {
	graphs := make(map[source.WorkflowKey]source.WorkflowGraph, len(workflows))
	supported := false
	for _, wk := range workflows {
		g, err := source.ReadWorkflowTransitions(ctx, src, wk.Project, wk.Workflow)
		if errors.Is(err, source.ErrNotSupported) {
			return nil, false, nil
		}
		if err != nil {
			if ctx.Err() != nil {
				return nil, false, err //nolint:wrapcheck // propagate context cancellation
			}
			slog.Warn("workflow transition lookup failed", "source", name, "project", wk.Project, "workflow", wk.Workflow, "err", err)
			continue
		}
		supported = true
		if g == nil {
			g = source.WorkflowGraph{}
		}
		graphs[wk] = g
	}
	if !supported {
		return nil, false, nil
	}
	// Ensure every observed open status for each workflow is represented in
	// the cached graph even if it has zero outgoing transitions.
	for _, sample := range samples {
		g, ok := graphs[sample.key]
		if !ok {
			continue
		}
		if _, exists := g[sample.fromStatus]; !exists {
			g[sample.fromStatus] = []source.Transition{}
		}
	}
	return graphs, true, nil
}

func fetchViaTransitionReader(ctx context.Context, name string, src source.Source, samples []statusSample) (map[source.WorkflowKey]source.WorkflowGraph, bool, error) {
	graphs := make(map[source.WorkflowKey]source.WorkflowGraph)
	supported := false
	for _, sample := range samples {
		trs, err := source.ReadTransitions(ctx, src, sample.itemID)
		if errors.Is(err, source.ErrNotSupported) {
			return nil, false, nil
		}
		if err != nil {
			if ctx.Err() != nil {
				return nil, false, err //nolint:wrapcheck // propagate context cancellation
			}
			slog.Warn("transition lookup failed", "source", name, "item", sample.itemID, "err", err)
			continue
		}
		supported = true
		if graphs[sample.key] == nil {
			graphs[sample.key] = make(source.WorkflowGraph)
		}
		if trs == nil {
			trs = []source.Transition{}
		}
		graphs[sample.key][sample.fromStatus] = trs
	}
	return graphs, supported, nil
}
