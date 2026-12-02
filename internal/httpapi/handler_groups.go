package httpapi

import (
	"net/http"

	"opensync/internal/jobs"
)

// jobGroups dispatches controller/jobController.JobGroups.
//
//	GET    /svr/job/groups?includeJobs=1 -> {groups,totalCount,ungroupedCount,jobs?}
//	POST   /svr/job/groups {name}       -> created group
//	PUT    /svr/job/groups              -> rename (default) / assignJobs / setGroupJobs
//	DELETE /svr/job/groups {id}         -> {id,ungroupedJobs}
func (s *Server) jobGroups(w http.ResponseWriter, r *http.Request, ctx *Context) (any, error) {
	switch r.Method {
	case http.MethodGet:
		includeJobs := false
		if raw, ok := ctx.Request.Get("includeJobs").Str(); ok {
			switch lowerTrim(raw) {
			case "1", "true":
				includeJobs = true
			}
		}
		return s.groups.Overview(includeJobs)
	case http.MethodPost:
		return s.groups.Create(payloadMap(ctx.Request))
	case http.MethodPut:
		action, _ := ctx.Request.Get("action").Str()
		switch action {
		case "assignJobs":
			return s.groups.AssignJobs(payloadMap(ctx.Request))
		case "setGroupJobs":
			return s.groups.SetGroupJobs(payloadMap(ctx.Request))
		case "", "rename":
			return s.groups.Rename(payloadMap(ctx.Request))
		}
		return nil, jobs.Error("job_group_invalid_action")
	case http.MethodDelete:
		return s.groups.Remove(payloadMap(ctx.Request))
	}
	return nil, NotImplemented(ctx, r.Method+" /svr/job/groups")
}

// jobLinks dispatches controller/jobController.JobLinks.
//
//	GET    /svr/job/links              -> {jobs,rules}
//	GET    /svr/job/links?id=&page=    -> {count,rows}
//	POST   /svr/job/links             -> new link id
//	PUT    /svr/job/links             -> link id
//	DELETE /svr/job/links             -> clearAllLogs / clearLogs / remove
func (s *Server) jobLinks(w http.ResponseWriter, r *http.Request, ctx *Context) (any, error) {
	switch r.Method {
	case http.MethodGet:
		if ctx.Request.Has("id") {
			linkID, err := ctx.Request.Get("id").Int()
			if err != nil {
				return nil, err
			}
			page, err := ctx.Request.Get("page").IntOr(1)
			if err != nil {
				return nil, err
			}
			if page < 1 {
				page = 1
			}
			return s.links.History(linkID, page)
		}
		return s.links.Overview()
	case http.MethodPost:
		return s.links.Create(payloadMap(ctx.Request))
	case http.MethodPut:
		if err := s.links.Update(payloadMap(ctx.Request)); err != nil {
			return nil, err
		}
		return nil, nil
	case http.MethodDelete:
		action, _ := ctx.Request.Get("action").Str()
		switch action {
		case "clearAllLogs":
			return nil, s.links.Clear(nil)

		case "clearLogs":
			linkID, err := ctx.Request.Get("id").Int()
			if err != nil {
				return nil, err
			}
			return nil, s.links.Clear(&linkID)
		case "remove":
			linkID, err := ctx.Request.Get("id").Int()
			if err != nil {
				return nil, err
			}
			return nil, s.links.Remove(linkID)
		}
		return nil, jobs.Error("link_invalid_action")
	}
	return nil, NotImplemented(ctx, r.Method+" /svr/job/links")
}

// lowerTrim is the frozen str(value).lower() + strip() comparison for query flags.
func lowerTrim(value string) string {
	out := make([]byte, 0, len(value))
	for i := 0; i < len(value); i++ {
		ch := value[i]
		if ch >= 'A' && ch <= 'Z' {
			ch += 'a' - 'A'
		}
		out = append(out, ch)
	}
	return trimSpaces(string(out))
}

func trimSpaces(value string) string {
	start, end := 0, len(value)
	for start < end && (value[start] == ' ' || value[start] == '\t') {
		start++
	}
	for end > start && (value[end-1] == ' ' || value[end-1] == '\t') {
		end--
	}
	return value[start:end]
}
