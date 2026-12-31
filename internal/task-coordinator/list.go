package taskcoordinator

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

type TaskFilter struct {
	Project, Status, Kind, Cursor string
	Limit                         int
}

type TaskPage struct {
	Items []Task  `json:"items"`
	Next  *string `json:"next_cursor"`
}

func (f TaskFilter) valid() bool {
	if f.Limit < 1 || f.Limit > 100 || (f.Project != "" && !id(f.Project)) || (f.Cursor != "" && !id(f.Cursor)) {
		return false
	}
	switch f.Status {
	case "", "QUEUED", "RUNNING", "WAITING_APPROVAL", "WAITING_EXTERNAL", "RECOVERING", "CANCEL_REQUESTED", "RECONCILING", "SUCCEEDED", "FAILED", "CANCELLED":
	default:
		return false
	}
	switch f.Kind {
	case "", "OPEN_TASK", "REQUIREMENT", "WORKFLOW", "DEVELOPMENT":
		return true
	default:
		return false
	}
}

// ListTasks is a live, employee-scoped keyset read. Task IDs give a stable
// order; changes to visibility or status are observed on subsequent pages.
// A cursor only resumes the same query; every page rechecks current authority.
func (s *Service) ListTasks(ctx context.Context, p Principal, f TaskFilter) (TaskPage, error) {
	if !f.valid() {
		return TaskPage{}, Invalid
	}
	if e := s.authorize(ctx, p, "task.list", f.Project); e != nil {
		return TaskPage{}, e
	}
	t, e := s.begin(ctx, p)
	if e != nil {
		return TaskPage{}, e
	}
	defer t.Rollback()
	now, e := clock(ctx, t)
	if e != nil {
		return TaskPage{}, e
	}
	after, expires := "", now.Add(10*time.Minute)
	if f.Cursor != "" {
		e = t.QueryRowContext(ctx, `SELECT after_id,expires_at FROM task_runtime.task_list_cursors
			WHERE tenant=$1 AND environment=$2 AND employee=$3 AND id=$4 AND device=$5 AND lane=$6
			AND project_ref=$7 AND status_filter=$8 AND kind_filter=$9 AND page_size=$10`,
			p.Tenant, p.Environment, p.Employee, f.Cursor, p.Device, p.Lane, f.Project, f.Status, f.Kind, f.Limit).Scan(&after, &expires)
		if errors.Is(e, sql.ErrNoRows) || (e == nil && !now.Before(expires)) {
			return TaskPage{}, Invalid
		}
		if e != nil {
			return TaskPage{}, Internal
		}
	}
	// Bound per-request calls to authorization authorities. If the scan cannot
	// establish a visible next row or the end, fail rather than imply completeness.
	const candidateLimit = 500
	rows, e := t.QueryContext(ctx, `SELECT id FROM task_runtime.tasks
		WHERE tenant=$1 AND environment=$2 AND employee=$3 AND id>$4
		AND ($5='' OR input->>'project_ref'=$5) AND ($6='' OR status=$6) AND ($7='' OR input->>'kind'=$7)
		AND lane=$9 ORDER BY id LIMIT $8`, p.Tenant, p.Environment, p.Employee, after, f.Project, f.Status, f.Kind, candidateLimit+1, p.Lane)
	if e != nil {
		return TaskPage{}, Internal
	}
	ids := make([]string, 0, f.Limit+1)
	for rows.Next() {
		var task string
		if e = rows.Scan(&task); e != nil {
			rows.Close()
			return TaskPage{}, Internal
		}
		ids = append(ids, task)
	}
	e = rows.Err()
	rows.Close()
	if e != nil {
		return TaskPage{}, Internal
	}
	page := TaskPage{Items: make([]Task, 0, f.Limit)}
	for i, task := range ids {
		if i == candidateLimit {
			return TaskPage{}, PolicyDown
		}
		if e = s.authorize(ctx, p, "task.read", task); e != nil {
			if errors.Is(e, Forbidden) || errors.Is(e, NotFound) {
				continue
			}
			return TaskPage{}, e
		}
		v, e := s.taskSnapshot(ctx, t, p, task)
		if errors.Is(e, NotFound) {
			continue
		}
		if e != nil {
			return TaskPage{}, e
		}
		if (f.Project != "" && (v.Project == nil || *v.Project != f.Project)) || (f.Status != "" && v.Status != f.Status) || (f.Kind != "" && v.Kind != f.Kind) {
			continue
		}
		if _, summaryOnly := s.authority.(taskReadAuthority); summaryOnly {
			// The list-only deployment can authorize task summaries, not
			// artifact access. Do not expose references or fail the page
			// simply because an authorized task already has results.
			v.Artifacts = []Ref{}
		} else {
			v, e = s.visibleSnapshot(ctx, p, v)
			if errors.Is(e, Forbidden) || errors.Is(e, NotFound) {
				continue
			}
			if e != nil {
				return TaskPage{}, e
			}
		}
		if len(page.Items) < f.Limit {
			page.Items = append(page.Items, v)
			continue
		}
		next, e := newID()
		if e != nil {
			return TaskPage{}, Internal
		}
		_, e = t.ExecContext(ctx, `INSERT INTO task_runtime.task_list_cursors
			(tenant,environment,employee,id,device,lane,project_ref,status_filter,kind_filter,page_size,after_id,expires_at)
			VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)`,
			p.Tenant, p.Environment, p.Employee, next, p.Device, p.Lane, f.Project, f.Status, f.Kind, f.Limit, page.Items[len(page.Items)-1].ID, expires)
		if e != nil {
			return TaskPage{}, Internal
		}
		page.Next = &next
		break
	}
	if e = commit(t); e != nil {
		return TaskPage{}, e
	}
	return page, nil
}

func (s *Service) listTasksHTTP(w http.ResponseWriter, r *http.Request, p Principal) error {
	q, e := url.ParseQuery(r.URL.RawQuery)
	if e != nil {
		return Invalid
	}
	for k, v := range q {
		if len(v) != 1 || v[0] == "" {
			return Invalid
		}
		switch k {
		case "project_ref", "status", "kind", "cursor", "limit":
		default:
			return Invalid
		}
	}
	f := TaskFilter{Project: q.Get("project_ref"), Status: q.Get("status"), Kind: q.Get("kind"), Cursor: q.Get("cursor"), Limit: 50}
	if q.Has("limit") {
		f.Limit, e = strconv.Atoi(q.Get("limit"))
		if e != nil {
			return Invalid
		}
	}
	page, e := s.ListTasks(r.Context(), p, f)
	if e != nil {
		return e
	}
	success(w, http.StatusOK, page)
	return nil
}
