// Package actions ports media_curator/core/actions.py.
package actions

import (
	"github.com/markmybytes/media-curator/internal/fileops"
)

type queuedAction struct {
	fn   func() error
	desc string
}

// ActionQueue batches operations with dry-run support.
type ActionQueue struct {
	Fops    *fileops.FileOps
	actions []queuedAction
}

func NewActionQueue(fops *fileops.FileOps) *ActionQueue {
	return &ActionQueue{Fops: fops}
}

// Add queues fn with a human description.
func (q *ActionQueue) Add(fn func() error, desc string) {
	q.actions = append(q.actions, queuedAction{fn: fn, desc: desc})
}

// Commit executes all queued actions, or logs them on dry-run.
func (q *ActionQueue) Commit() error {
	if q.Fops.DryRun {
		if len(q.actions) == 0 {
			q.Fops.Logger("[DRY-RUN] No actions.")
			return nil
		}
		q.Fops.Logger("[DRY-RUN] Planned actions:")
		for _, action := range q.actions {
			if action.desc != "" {
				q.Fops.Logger(action.desc)
			} else {
				q.Fops.Logger("[DRY-RUN] action")
			}
		}
		return nil
	}
	for _, action := range q.actions {
		if err := action.fn(); err != nil {
			return err
		}
	}
	return nil
}

// Clear drops all queued actions.
func (q *ActionQueue) Clear() {
	q.actions = nil
}
