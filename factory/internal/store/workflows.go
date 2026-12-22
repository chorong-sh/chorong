package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/chorong-sh/chorong/factory/internal/source"
)

// WorkflowTransitions returns the cached workflow transition graphs for
// sourceName, keyed by (Project, Workflow). When no rows exist, the returned
// map is empty.
func (s *Store) WorkflowTransitions(ctx context.Context, sourceName string) (out map[source.WorkflowKey]source.WorkflowGraph, err error) {
	if sourceName == "" {
		return nil, errors.New("workflow transitions: expected a non-empty source, found empty")
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT project, workflow, from_status, transitions_json
		FROM workflow_transitions
		WHERE source = ?`, sourceName)
	if err != nil {
		return nil, fmt.Errorf("workflow transitions %s: %w", sourceName, err)
	}
	defer func() { err = closeRows(rows, err) }()
	out = make(map[source.WorkflowKey]source.WorkflowGraph)
	for rows.Next() {
		var (
			project    string
			workflow   string
			fromStatus string
			raw        string
		)
		if err := rows.Scan(&project, &workflow, &fromStatus, &raw); err != nil {
			return nil, fmt.Errorf("workflow transitions %s: %w", sourceName, err)
		}
		var trs []source.Transition
		if err := json.Unmarshal([]byte(raw), &trs); err != nil {
			return nil, fmt.Errorf("workflow transitions %s (%s/%s %q): expected JSON array, found %q: %w",
				sourceName, project, workflow, fromStatus, raw, err)
		}
		if trs == nil {
			trs = []source.Transition{}
		}
		wk := source.WorkflowKey{Project: project, Workflow: workflow}
		if out[wk] == nil {
			out[wk] = make(source.WorkflowGraph)
		}
		out[wk][fromStatus] = trs
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("workflow transitions %s: %w", sourceName, err)
	}
	return out, nil
}

// WorkflowTransitionTimes returns the fetched_at timestamp for each cached
// (project, workflow, from_status) row in sourceName. When no rows exist, the
// returned map is empty.
func (s *Store) WorkflowTransitionTimes(ctx context.Context, sourceName string) (out map[source.WorkflowKey]map[string]time.Time, err error) {
	if sourceName == "" {
		return nil, errors.New("workflow transition times: expected a non-empty source, found empty")
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT project, workflow, from_status, fetched_at
		FROM workflow_transitions
		WHERE source = ?`, sourceName)
	if err != nil {
		return nil, fmt.Errorf("workflow transition times %s: %w", sourceName, err)
	}
	defer func() { err = closeRows(rows, err) }()
	out = make(map[source.WorkflowKey]map[string]time.Time)
	for rows.Next() {
		var (
			project    string
			workflow   string
			fromStatus string
			fetched    string
		)
		if err := rows.Scan(&project, &workflow, &fromStatus, &fetched); err != nil {
			return nil, fmt.Errorf("workflow transition times %s: %w", sourceName, err)
		}
		at, err := parseTime("workflow_transitions.fetched_at", fetched)
		if err != nil {
			return nil, fmt.Errorf("workflow transition times %s: %w", sourceName, err)
		}
		wk := source.WorkflowKey{Project: project, Workflow: workflow}
		if out[wk] == nil {
			out[wk] = make(map[string]time.Time)
		}
		out[wk][fromStatus] = at
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("workflow transition times %s: %w", sourceName, err)
	}
	return out, nil
}

// ReplaceWorkflowTransitions replaces every cached workflow transition row for
// sourceName with graphs.
func (s *Store) ReplaceWorkflowTransitions(ctx context.Context, sourceName string, graphs map[source.WorkflowKey]source.WorkflowGraph, fetchedAt time.Time) error {
	if sourceName == "" {
		return errors.New("replace workflow transitions: expected a non-empty source, found empty")
	}
	return s.withTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM workflow_transitions WHERE source = ?`, sourceName); err != nil {
			return fmt.Errorf("replace workflow transitions %s: %w", sourceName, err)
		}
		return upsertWorkflowGraphsTx(ctx, tx, sourceName, graphs, fetchedAt)
	})
}

// UpsertWorkflowTransitions inserts or updates the cached rows present in
// graphs for sourceName without removing other cached statuses.
func (s *Store) UpsertWorkflowTransitions(ctx context.Context, sourceName string, graphs map[source.WorkflowKey]source.WorkflowGraph, fetchedAt time.Time) error {
	if sourceName == "" {
		return errors.New("upsert workflow transitions: expected a non-empty source, found empty")
	}
	if len(graphs) == 0 {
		return nil
	}
	return s.withTx(ctx, func(tx *sql.Tx) error {
		return upsertWorkflowGraphsTx(ctx, tx, sourceName, graphs, fetchedAt)
	})
}

// PruneWorkflowTransitions deletes cached workflow transition rows for
// sourceName whose WorkflowKey is not in keep.
func (s *Store) PruneWorkflowTransitions(ctx context.Context, sourceName string, keep map[source.WorkflowKey]bool) error {
	if sourceName == "" {
		return errors.New("prune workflow transitions: expected a non-empty source, found empty")
	}
	return s.withTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT DISTINCT project, workflow FROM workflow_transitions WHERE source = ?`, sourceName)
		if err != nil {
			return fmt.Errorf("prune workflow transitions %s: %w", sourceName, err)
		}
		var drop []source.WorkflowKey
		for rows.Next() {
			var wk source.WorkflowKey
			if err := rows.Scan(&wk.Project, &wk.Workflow); err != nil {
				_ = rows.Close()
				return fmt.Errorf("prune workflow transitions %s: %w", sourceName, err)
			}
			if !keep[wk] {
				drop = append(drop, wk)
			}
		}
		if err := closeRows(rows, rows.Err()); err != nil {
			return fmt.Errorf("prune workflow transitions %s: %w", sourceName, err)
		}
		for _, wk := range drop {
			if _, err := tx.ExecContext(ctx,
				`DELETE FROM workflow_transitions WHERE source = ? AND project = ? AND workflow = ?`,
				sourceName, wk.Project, wk.Workflow); err != nil {
				return fmt.Errorf("prune workflow transitions %s (%s/%s): %w", sourceName, wk.Project, wk.Workflow, err)
			}
		}
		return nil
	})
}

func upsertWorkflowGraphsTx(ctx context.Context, tx *sql.Tx, sourceName string, graphs map[source.WorkflowKey]source.WorkflowGraph, fetchedAt time.Time) error {
	stamp := formatTime(fetchedAt)
	for wk, graph := range graphs {
		for fromStatus, trs := range graph {
			if trs == nil {
				trs = []source.Transition{}
			}
			raw, err := json.Marshal(trs)
			if err != nil {
				return fmt.Errorf("encode workflow transitions %s (%s/%s %q): %w",
					sourceName, wk.Project, wk.Workflow, fromStatus, err)
			}
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO workflow_transitions(source, project, workflow, from_status, transitions_json, fetched_at)
				VALUES (?, ?, ?, ?, ?, ?)
				ON CONFLICT(source, project, workflow, from_status) DO UPDATE SET
					transitions_json = excluded.transitions_json,
					fetched_at = excluded.fetched_at`,
				sourceName, wk.Project, wk.Workflow, fromStatus, string(raw), stamp,
			); err != nil {
				return fmt.Errorf("upsert workflow transitions %s (%s/%s %q): %w",
					sourceName, wk.Project, wk.Workflow, fromStatus, err)
			}
		}
	}
	return nil
}
