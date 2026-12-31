package taskcoordinator

import (
	"net/http"
	"net/url"
	"strconv"
)

func claimKey(r *http.Request) (string, error) {
	k, ok := header(r, "Idempotency-Key")
	if !ok {
		return "", Invalid
	}
	if k == "" {
		return "", missing
	}
	if !keyPattern.MatchString(k) {
		return "", Invalid
	}
	return k, nil
}
func (s *Service) claimHTTP(w http.ResponseWriter, r *http.Request, p Principal) error {
	if e := noQuery(r); e != nil {
		return e
	}
	k, e := claimKey(r)
	if e != nil {
		return e
	}
	var b struct {
		Attempt string `json:"attempt_id"`
	}
	obj, e := decode(w, r, &b)
	if e != nil {
		return e
	}
	if e = fields(obj, "attempt_id"); e != nil {
		return e
	}
	c, e := s.ClaimLocal(r.Context(), p, k, r.PathValue("task_id"), b.Attempt)
	if e != nil {
		return e
	}
	w.Header().Set("Location", "/internal/v1/tasks/"+c.Task+"/claims/"+c.ID)
	success(w, 201, c)
	return nil
}
func (s *Service) getClaimHTTP(w http.ResponseWriter, r *http.Request, p Principal) error {
	if e := noQuery(r); e != nil {
		return e
	}
	c, e := s.GetLocalClaim(r.Context(), p, r.PathValue("task_id"), r.PathValue("claim_id"))
	if e != nil {
		return e
	}
	success(w, 200, c)
	return nil
}
func (s *Service) renewHTTP(w http.ResponseWriter, r *http.Request, p Principal) error {
	if e := noQuery(r); e != nil {
		return e
	}
	k, e := claimKey(r)
	if e != nil {
		return e
	}
	var b struct {
		Epoch int64 `json:"epoch"`
	}
	obj, e := decode(w, r, &b)
	if e != nil {
		return e
	}
	if e = fields(obj, "epoch"); e != nil {
		return e
	}
	c, e := s.RenewLocal(r.Context(), p, k, r.PathValue("task_id"), r.PathValue("claim_id"), b.Epoch)
	if e != nil {
		return e
	}
	success(w, 200, c)
	return nil
}
func (s *Service) bindingHTTP(w http.ResponseWriter, r *http.Request, p Principal) error {
	q, e := url.ParseQuery(r.URL.RawQuery)
	if e != nil {
		return Invalid
	}
	for k, v := range q {
		if len(v) != 1 || (k != "claim_id" && k != "epoch") {
			return Invalid
		}
	}
	if q.Get("claim_id") == "" || q.Get("epoch") == "" {
		return missing
	}
	epoch, e := strconv.ParseInt(q.Get("epoch"), 10, 64)
	if e != nil || epoch < 1 || epoch > maxEpoch {
		return Invalid
	}
	b, e := s.ReadLocalBinding(r.Context(), p, r.PathValue("task_id"), r.PathValue("attempt_id"), q.Get("claim_id"), epoch)
	if e != nil {
		return e
	}
	success(w, 200, b)
	return nil
}
