package syncer

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/chorong-sh/chorong/factory/internal/config"
	"github.com/chorong-sh/chorong/factory/internal/source"
	"github.com/chorong-sh/chorong/factory/internal/store"
)

const (
	// DefaultTransitionsTimeout bounds each workflow-transitions lookup
	// (including retries) during sync.
	DefaultTransitionsTimeout = config.DefaultTransitionsTimeout
	// DefaultTransitionsMaxAge is how long cached workflow transitions are
	// reused before sync refetches them.
	DefaultTransitionsMaxAge = config.DefaultTransitionsMaxAge

	transitionMaxAttempts  = 3
	transitionInitialDelay = 200 * time.Millisecond
)

// refreshWorkflows fetches and caches workflow transitions for open items in
// name, once per (project, workflow) via WorkflowReader or once per distinct
// (project, workflow, status) via TransitionReader.
// Cached entries younger than the source's TransitionsMaxAge are reused
// without refetching; new or stale entries are fetched with a per-call timeout
// and bounded retries so one slow item cannot fail the sync.
// Sources that do not support transition discovery are skipped without error.
func refreshWorkflows(ctx context.Context, st *store.Store, name string, src source.Source, full bool, now time.Time, opts Options) error {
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

	cachedTimes, err := st.WorkflowTransitionTimes(ctx, name)
	if err != nil {
		return err //nolint:wrapcheck // propagate context cancellation
	}
	timeout := transitionsTimeoutFor(opts, name)
	maxAge := transitionsMaxAgeFor(opts, name)
	staleWorkflows, staleSamples := filterStaleSamples(samples, cachedTimes, now, maxAge)

	if len(staleSamples) > 0 {
		graphs, ok, err := fetchViaWorkflowReader(ctx, name, src, staleWorkflows, samples, timeout, opts.Sleep)
		if err != nil {
			return err
		}
		if !ok {
			graphs, _, err = fetchViaTransitionReader(ctx, name, src, staleSamples, timeout, opts.Sleep)
			if err != nil {
				return err
			}
		}
		if len(graphs) > 0 {
			if err := st.UpsertWorkflowTransitions(ctx, name, graphs, now); err != nil {
				return err //nolint:wrapcheck // propagate context cancellation
			}
		}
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

func transitionsTimeoutFor(opts Options, name string) time.Duration {
	if d := opts.TransitionsTimeout[name]; d > 0 {
		return d
	}
	return DefaultTransitionsTimeout
}

func transitionsMaxAgeFor(opts Options, name string) time.Duration {
	if opts.TransitionsMaxAge != nil {
		if d, ok := opts.TransitionsMaxAge[name]; ok {
			return d
		}
	}
	return DefaultTransitionsMaxAge
}

func cacheEntryFresh(cached map[source.WorkflowKey]map[string]time.Time, wk source.WorkflowKey, status string, now time.Time, maxAge time.Duration) bool {
	if maxAge <= 0 {
		return false
	}
	fetchedAt, ok := cached[wk][status]
	if !ok || fetchedAt.IsZero() {
		return false
	}
	return now.Sub(fetchedAt) < maxAge
}

func filterStaleSamples(samples []statusSample, cached map[source.WorkflowKey]map[string]time.Time, now time.Time, maxAge time.Duration) ([]source.WorkflowKey, []statusSample) {
	wkSeen := make(map[source.WorkflowKey]struct{})
	var staleSamples []statusSample
	for _, sample := range samples {
		if cacheEntryFresh(cached, sample.key, sample.fromStatus, now, maxAge) {
			continue
		}
		staleSamples = append(staleSamples, sample)
		wkSeen[sample.key] = struct{}{}
	}
	staleWorkflows := make([]source.WorkflowKey, 0, len(wkSeen))
	for wk := range wkSeen {
		staleWorkflows = append(staleWorkflows, wk)
	}
	slices.SortFunc(staleWorkflows, compareWorkflowKey)
	return staleWorkflows, staleSamples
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

func fetchViaWorkflowReader(
	ctx context.Context,
	name string,
	src source.Source,
	workflows []source.WorkflowKey,
	allSamples []statusSample,
	timeout time.Duration,
	sleep func(context.Context, time.Duration) error,
) (map[source.WorkflowKey]source.WorkflowGraph, bool, error) {
	graphs := make(map[source.WorkflowKey]source.WorkflowGraph, len(workflows))
	supported := false
	for _, wk := range workflows {
		g, err := readWithRetry(ctx, timeout, sleep, func(callCtx context.Context) (source.WorkflowGraph, error) {
			return source.ReadWorkflowTransitions(callCtx, src, wk.Project, wk.Workflow)
		})
		if errors.Is(err, source.ErrNotSupported) {
			return nil, false, nil
		}
		supported = true
		if err != nil {
			if ctx.Err() != nil {
				return nil, false, err //nolint:wrapcheck // propagate context cancellation
			}
			slog.Warn("workflow transition lookup failed", "source", name, "project", wk.Project, "workflow", wk.Workflow, "err", err)
			continue
		}
		if g == nil {
			g = source.WorkflowGraph{}
		}
		graphs[wk] = g
	}
	if !supported {
		return nil, false, nil
	}
	// Ensure every observed open status for each fetched workflow is represented
	// in the cached graph even if it has zero outgoing transitions.
	for _, sample := range allSamples {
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

func fetchViaTransitionReader(
	ctx context.Context,
	name string,
	src source.Source,
	samples []statusSample,
	timeout time.Duration,
	sleep func(context.Context, time.Duration) error,
) (map[source.WorkflowKey]source.WorkflowGraph, bool, error) {
	graphs := make(map[source.WorkflowKey]source.WorkflowGraph)
	supported := false
	for _, sample := range samples {
		trs, err := readWithRetry(ctx, timeout, sleep, func(callCtx context.Context) ([]source.Transition, error) {
			return source.ReadTransitions(callCtx, src, sample.itemID)
		})
		if errors.Is(err, source.ErrNotSupported) {
			return nil, false, nil
		}
		supported = true
		if err != nil {
			if ctx.Err() != nil {
				return nil, false, err //nolint:wrapcheck // propagate context cancellation
			}
			slog.Warn("transition lookup failed", "source", name, "item", sample.itemID, "err", err)
			continue
		}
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

func readWithRetry[T any](
	ctx context.Context,
	timeout time.Duration,
	sleep func(context.Context, time.Duration) error,
	fn func(context.Context) (T, error),
) (T, error) {
	var zero T
	if timeout <= 0 {
		timeout = DefaultTransitionsTimeout
	}
	if sleep == nil {
		sleep = sleepContext
	}
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	delay := transitionInitialDelay
	var lastErr error
	for attempt := 0; attempt < transitionMaxAttempts; attempt++ {
		if attempt > 0 {
			if err := sleep(callCtx, delay); err != nil {
				if lastErr != nil {
					return zero, fmt.Errorf("%v: %w", lastErr, err)
				}
				return zero, err
			}
			delay *= 2
		}
		val, err := fn(callCtx)
		if err == nil {
			return val, nil
		}
		lastErr = err
		if errors.Is(err, source.ErrNotSupported) || errors.Is(err, source.ErrNotFound) {
			return zero, err
		}
		if ctx.Err() != nil || callCtx.Err() != nil {
			return zero, err
		}
	}
	return zero, lastErr
}

func sleepContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err() //nolint:wrapcheck // propagate context cancellation
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err() //nolint:wrapcheck // propagate context cancellation
	case <-timer.C:
		return nil
	}
}
