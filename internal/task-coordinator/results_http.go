package taskcoordinator

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
)

func (s *Service) cancelHTTP(w http.ResponseWriter, r *http.Request, p Principal) error {
	if e := noQuery(r); e != nil {
		return e
	}
	k, e := claimKey(r)
	if e != nil {
		return e
	}
	var b struct {
		Reason string `json:"reason"`
	}
	obj, e := decode(w, r, &b)
	if e != nil {
		return e
	}
	if e = fields(obj, "reason"); e != nil {
		return e
	}
	v, e := s.Cancel(r.Context(), p, k, r.PathValue("task_id"), b.Reason)
	if e != nil {
		return e
	}
	success(w, 200, v)
	return nil
}
func (s *Service) eventHTTP(w http.ResponseWriter, r *http.Request, p Principal) error {
	if e := noQuery(r); e != nil {
		return e
	}
	k, e := claimKey(r)
	if e != nil {
		return e
	}
	var b struct {
		Event ClaimEvent `json:"event"`
	}
	obj, e := decode(w, r, &b)
	if e != nil {
		return e
	}
	if e = fields(obj, "event"); e != nil {
		return e
	}
	var inner map[string]json.RawMessage
	if json.Unmarshal(obj["event"], &inner) != nil {
		return malformed
	}
	if e = fields(inner, "event_id", "epoch", "sequence", "type", "summary"); e != nil {
		return e
	}
	v, e := s.RecordEvent(r.Context(), p, k, r.PathValue("task_id"), r.PathValue("claim_id"), b.Event)
	if e != nil {
		return e
	}
	success(w, 200, v)
	return nil
}
func (s *Service) resultHTTP(w http.ResponseWriter, r *http.Request, p Principal) error {
	if e := noQuery(r); e != nil {
		return e
	}
	k, e := claimKey(r)
	if e != nil {
		return e
	}
	var b Result
	obj, e := decode(w, r, &b)
	if e != nil {
		return e
	}
	if e = fields(obj, "epoch", "outcome", "artifact_refs"); e != nil {
		return e
	}
	if v, ok := obj["failure_code"]; ok && string(v) == "null" {
		return malformed
	}
	v, e := s.Complete(r.Context(), p, k, r.PathValue("task_id"), r.PathValue("claim_id"), b)
	if e != nil {
		return e
	}
	success(w, 200, v)
	return nil
}
func (s *Service) eventsHTTP(w http.ResponseWriter, r *http.Request, p Principal) error {
	q, e := url.ParseQuery(r.URL.RawQuery)
	if e != nil {
		return Invalid
	}
	for k, v := range q {
		if len(v) != 1 || v[0] == "" || (k != "after_sequence" && k != "cursor" && k != "limit") {
			return Invalid
		}
	}
	var after *int64
	if x := q.Get("after_sequence"); x != "" {
		n, e := strconv.ParseInt(x, 10, 64)
		if e != nil {
			return Invalid
		}
		after = &n
	}
	limit := 50
	if x := q.Get("limit"); x != "" {
		limit, e = strconv.Atoi(x)
		if e != nil {
			return Invalid
		}
	}
	v, e := s.ListEvents(r.Context(), p, r.PathValue("task_id"), after, q.Get("cursor"), limit)
	if e != nil {
		return e
	}
	success(w, 200, v)
	return nil
}
