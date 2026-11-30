package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
)

// jobGroups is controller/jobController.JobGroups.
//
//	GET    /svr/job/groups?includeJobs=1 -> {groups, totalCount, ungroupedCount, jobs?}
//	POST   /svr/job/groups               -> create  (not implemented in W1)
//	PUT    /svr/job/groups               -> rename/assignJobs/setGroupJobs (not implemented)
//	DELETE /svr/job/groups               -> remove (not implemented)
//
// The read path is implemented because the frozen job list and the group filter
// both depend on it; the write paths are scheduler state and land with W2.
func (s *Server) jobGroups(w http.ResponseWriter, r *http.Request, ctx *Context) (any, error) {
	if r.Method != http.MethodGet {
		return nil, NotImplemented(ctx, "jobGroups "+r.Method+" /svr/job/groups")
	}
	includeJobs := false
	if raw, ok := ctx.Request.Get("includeJobs").Str(); ok {
		switch strings.ToLower(strings.TrimSpace(raw)) {
		case "1", "true":
			includeJobs = true
		}
	}
	return s.groupOverview(includeJobs)
}

// groupOverview is jobGroupMapper.overview.
func (s *Server) groupOverview(includeJobs bool) (map[string]any, error) {
	groups, err := s.store.QueryRows(
		"select g.id, g.name, g.sortOrder, g.createTime, count(j.id) as jobCount " +
			"from job_group g left join job j on j.groupId = g.id " +
			"group by g.id order by g.sortOrder asc, g.id asc")
	if err != nil {
		return nil, err
	}
	total, err := s.store.Scalar("select count(id) from job")
	if err != nil {
		return nil, err
	}
	ungrouped, err := s.store.Scalar("select count(id) from job where groupId is null")
	if err != nil {
		return nil, err
	}
	if groups == nil {
		groups = []map[string]any{}
	}
	result := map[string]any{
		"groups":         groups,
		"totalCount":     total,
		"ungroupedCount": ungrouped,
	}
	if includeJobs {
		jobs, jobErr := s.store.QueryRows(
			"select id, remark, srcPath, dstPath, enable, groupId from job order by createTime desc, id desc")
		if jobErr != nil {
			return nil, jobErr
		}
		if jobs == nil {
			jobs = []map[string]any{}
		}
		result["jobs"] = jobs
	}
	return result, nil
}

// jobLinks is controller/jobController.JobLinks.
//
//	GET    /svr/job/links          -> jobLinkMapper.overview()
//	GET    /svr/job/links?id=&page=-> dispatch history (not implemented in W1)
//	POST/PUT/DELETE                -> link editing (not implemented)
func (s *Server) jobLinks(w http.ResponseWriter, r *http.Request, ctx *Context) (any, error) {
	if r.Method != http.MethodGet {
		return nil, NotImplemented(ctx, "jobLinks "+r.Method+" /svr/job/links")
	}
	if ctx.Request.Has("id") {
		return nil, NotImplemented(ctx, "jobLinks history")
	}
	return s.linkOverview()
}

// linkOverview is jobLinkMapper.overview.
func (s *Server) linkOverview() (map[string]any, error) {
	jobs, err := s.store.QueryRows("select id, remark from job order by id")
	if err != nil {
		return nil, err
	}
	if jobs == nil {
		jobs = []map[string]any{}
	}
	rows, err := s.store.QueryRows("select l.*, t.target from job_link l join job_link_target t " +
		"on l.id=t.linkId order by l.id desc,t.target")
	if err != nil {
		return nil, err
	}
	type ruleEntry struct {
		order int
		rule  map[string]any
	}
	var order []int64
	byID := map[int64]*ruleEntry{}
	for _, row := range rows {
		target := row["target"]
		delete(row, "target")
		id, ok := toInt64(row["id"])
		if !ok {
			return nil, errors.New("link row has no id")
		}
		entry, seen := byID[id]
		if !seen {
			entry = &ruleEntry{rule: copyMap(row)}
			byID[id] = entry
			order = append(order, id)
		}
		targets, _ := entry.rule["targets"].([]any)
		entry.rule["targets"] = append(targets, target)
	}
	rules := make([]any, 0, len(order))
	for _, id := range order {
		rule := byID[id].rule
		if _, ok := rule["targets"]; !ok {
			rule["targets"] = []any{}
		}
		rules = append(rules, rule)
	}
	return map[string]any{"jobs": jobs, "rules": rules}, nil
}

func copyMap(source map[string]any) map[string]any {
	clone := make(map[string]any, len(source))
	for key, value := range source {
		clone[key] = value
	}
	return clone
}

// toInt64 accepts the numeric shapes SQLite produces through database/sql.
func toInt64(value any) (int64, bool) {
	switch v := value.(type) {
	case int64:
		return v, true
	case int:
		return int64(v), true
	case float64:
		return int64(v), true
	case json.Number:
		parsed, err := v.Int64()
		if err != nil {
			return 0, false
		}
		return parsed, true
	}
	return 0, false
}
