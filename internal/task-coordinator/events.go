package taskcoordinator

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

type EventPage struct {
	Items []TaskEvent `json:"items"`
	Next  *string     `json:"next_cursor"`
}

// A cursor is a persisted opaque reference, not a bearer authorization. Reads
// retain a fixed snapshot watermark even when concurrent events arrive.
func (s *Service) ListEvents(ctx context.Context, p Principal, task string, after *int64, cursor string, limit int) (EventPage, error) {
	if s.results == nil {
		return EventPage{}, PolicyDown
	}
	if !id(task) || limit < 1 || limit > 100 || (after != nil && (*after < 0 || *after > maxEpoch)) || (cursor != "" && (after != nil || !id(cursor))) {
		return EventPage{}, Invalid
	}
	if e := s.authorize(ctx, p, "task.read", task); e != nil {
		return EventPage{}, e
	}
	if e := s.authorize(ctx, p, "task.event.read", task); e != nil {
		return EventPage{}, e
	}
	t, e := s.begin(ctx, p)
	if e != nil {
		return EventPage{}, e
	}
	defer t.Rollback()
	var water, lower int64
	var expires time.Time
	// Task row lock keeps event rows and snapshot watermark consistent.
	if _, e = s.lockOwnedTask(ctx, t, p, task); e != nil {
		return EventPage{}, e
	}
	now, e := clock(ctx, t)
	if e != nil {
		return EventPage{}, e
	}
	if cursor != "" {
		var holder, original string
		e = t.QueryRowContext(ctx, `SELECT holder,task_id,after_sequence,watermark,expires_at FROM task_runtime.event_cursors WHERE tenant=$1 AND environment=$2 AND employee=$3 AND id=$4`, p.Tenant, p.Environment, p.Employee, cursor).Scan(&holder, &original, &lower, &water, &expires)
		if errors.Is(e, sql.ErrNoRows) {
			return EventPage{}, Conflict
		}
		if e != nil {
			return EventPage{}, Internal
		}
		if holder != p.Device || original != task || !now.Before(expires) {
			return EventPage{}, Conflict
		}
	} else {
		if after != nil {
			lower = *after
		}
		if e = t.QueryRowContext(ctx, `SELECT snapshot_sequence FROM task_runtime.tasks WHERE tenant=$1 AND environment=$2 AND employee=$3 AND id=$4`, p.Tenant, p.Environment, p.Employee, task).Scan(&water); e != nil {
			return EventPage{}, Internal
		}
		expires = now.Add(10 * time.Minute)
		if lower > water {
			return EventPage{}, Conflict
		}
	}
	rows, e := t.QueryContext(ctx, `SELECT event_id,sequence,task_id,attempt_id,type,occurred_at,summary FROM task_runtime.events WHERE tenant=$1 AND environment=$2 AND employee=$3 AND task_id=$4 AND sequence>$5 AND sequence<=$6 ORDER BY sequence LIMIT $7`, p.Tenant, p.Environment, p.Employee, task, lower, water, limit+1)
	if e != nil {
		return EventPage{}, Internal
	}
	page := EventPage{Items: []TaskEvent{}}
	expected := lower + 1
	for rows.Next() {
		var v TaskEvent
		if e = rows.Scan(&v.ID, &v.Sequence, &v.Task, &v.Attempt, &v.Type, &v.At, &v.Summary); e != nil {
			rows.Close()
			return EventPage{}, Internal
		}
		if v.Sequence != expected {
			rows.Close()
			return EventPage{}, Conflict
		}
		expected++
		page.Items = append(page.Items, v)
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return EventPage{}, Internal
	}
	if len(page.Items) == 0 && lower < water {
		return EventPage{}, Conflict
	}
	if len(page.Items) <= limit && expected <= water {
		return EventPage{}, Conflict
	}
	if e = s.authorize(ctx, p, "task.event.read", task); e != nil {
		return EventPage{}, e
	}
	if len(page.Items) > limit {
		page.Items = page.Items[:limit]
		n, e := newID()
		if e != nil {
			return EventPage{}, Internal
		}
		if _, e = t.ExecContext(ctx, `INSERT INTO task_runtime.event_cursors(tenant,environment,employee,id,holder,task_id,after_sequence,watermark,expires_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9)`, p.Tenant, p.Environment, p.Employee, n, p.Device, task, page.Items[limit-1].Sequence, water, expires); e != nil {
			return EventPage{}, Internal
		}
		page.Next = &n
	}
	if e = commit(t); e != nil {
		return EventPage{}, e
	}
	return page, nil
}
