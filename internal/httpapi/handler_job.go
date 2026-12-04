package httpapi

import (
	"context"
	"errors"
	"net/http"

	"opensync/internal/jobs"
	"opensync/internal/repository"
)

// job dispatches job and task operations for the /svr/job endpoint.
//
//	GET    /svr/job?id=&current=   live run of one job
//	GET    /svr/job?id=&pageSize=  task history of one job
//	GET    /svr/job?taskId=       task detail items
//	GET    /svr/job?pageSize=     job list
//	POST   /svr/job               add (no id) or edit (id) a job
//	PUT    /svr/job               manual run / pause / continue / abort / retry
//	DELETE /svr/job?id= | taskId= delete a job or a task
func (s *Server) job(w http.ResponseWriter, r *http.Request, ctx *Context) (any, error) {
	switch r.Method {
	case http.MethodGet:
		data, err := s.jobGet(ctx)
		if errors.Is(err, repository.ErrTaskNotFound) && ctx.Request.Get("files").Bool() {
			WriteBusinessStatus(w, http.StatusNotFound, ctx.Text("task_not_found"))
			return nil, handled
		}
		return data, err
	case http.MethodPost:
		return s.jobPost(ctx)
	case http.MethodPut:
		return s.jobPut(r, ctx)
	case http.MethodDelete:
		return s.jobDelete(ctx)
	}
	return nil, NotImplemented(ctx, r.Method+" /svr/job")
}

func (s *Server) jobGet(ctx *Context) (any, error) {
	if ctx.Request.Has("id") {
		jobID, err := ctx.Request.Get("id").Int()
		if err != nil {
			return nil, err
		}
		if ctx.Request.Has("current") {
			var status *int64
			if ctx.Request.Has("status") {
				value, err := ctx.Request.Get("status").Int()
				if err != nil {
					return nil, err
				}
				status = &value
			}
			return s.jobs.Current(jobID, status, ctx.Lang)
		}
		return s.taskList(ctx, jobID)
	}
	if ctx.Request.Has("taskId") {
		return s.taskDetails(ctx)
	}
	return s.jobList(ctx)
}

func (s *Server) jobList(ctx *Context) (any, error) {
	params := map[string]any{}
	for key, value := range payloadMap(ctx.Request) {
		if key == "__user" || key == "__lang" {
			continue
		}
		params[key] = value
	}
	return s.jobs.List(params)
}

func (s *Server) taskList(ctx *Context, jobID int64) (any, error) {
	params := map[string]any{"id": jobID}
	for _, key := range []string{"pageSize", "pageNum"} {
		if value, ok := ctx.Request.Raw(key); ok {
			params[key] = value
		}
	}
	return s.tasks.List(params, ctx.Lang)
}

func (s *Server) taskDetails(ctx *Context) (any, error) {
	params := map[string]any{}
	for key, value := range payloadMap(ctx.Request) {
		if key == "__user" || key == "__lang" {
			continue
		}
		params[key] = value
	}
	if ctx.Request.Get("files").Bool() {
		for _, key := range []string{"taskId", "pageNum", "pageSize", "status", "type", "rapidUpload"} {
			if ctx.Request.Has(key) {
				value, err := ctx.Request.Get(key).Int()
				if err != nil {
					return nil, err
				}
				params[key] = value
			}
		}
		return s.tasks.FilePage(params, ctx.Lang)
	}
	return s.tasks.Details(params, ctx.Lang)
}

func (s *Server) jobPost(ctx *Context) (any, error) {
	payload := payloadMap(ctx.Request)
	if ctx.Request.Has("id") {
		return s.jobs.EditJob(payload)
	}
	return s.jobs.AddJob(payload)
}

// jobPut dispatches the frozen PUT branches in their original order.
func (s *Server) jobPut(r *http.Request, ctx *Context) (any, error) {
	if action, _ := ctx.Request.Get("action").Str(); action != "" {
		switch action {
		case "retryAll":
			taskID, err := ctx.Request.Get("taskId").Int()
			if err != nil {
				return nil, err
			}
			return s.tasks.RetryFiles(jobs.RetryRequest{TaskID: taskID})
		case "retryFile":
			taskID, err := ctx.Request.Get("taskId").Int()
			if err != nil {
				return nil, err
			}
			itemID, err := ctx.Request.Get("itemId").Int()
			if err != nil {
				return nil, err
			}
			return s.tasks.RetryFiles(jobs.RetryRequest{TaskID: taskID, ItemID: &itemID})
		}
		return nil, jobs.Error("lost_part")
	}

	pause := ctx.Request.Get("pause")
	switch {
	case pause.Missing():
		// Manual run: one job, a whole group, or every enabled job.
		if ctx.Request.Has("id") {
			jobID, err := ctx.Request.Get("id").Int()
			if err != nil {
				return nil, err
			}
			return s.manualRun(r, jobID)
		}
		groupFilter, err := payloadGroupFilter(ctx)
		if err != nil {
			return nil, err
		}
		outcomes, err := s.jobs.RunAll(context.WithoutCancel(r.Context()), groupFilter)
		if err != nil {
			return nil, err
		}
		return runSummary(outcomes), nil
	case pause.Bool():
		// Disabling jobs (an abort of a specific job is expressed as pause=true+abort).
		if ctx.Request.Has("abort") {
			jobID, err := ctx.Request.Get("id").Int()
			if err != nil {
				return nil, err
			}
			if ctx.Request.Has("taskId") {
				taskID, err := ctx.Request.Get("taskId").Int()
				if err != nil {
					return nil, err
				}
				return nil, s.jobs.AbortTask(jobID, taskID)
			}
			return nil, s.jobs.AbortJob(jobID)
		}
		if ctx.Request.Has("id") {
			jobID, err := ctx.Request.Get("id").Int()
			if err != nil {
				return nil, err
			}
			return nil, s.jobs.PauseJob(jobID)
		}
		groupFilter, err := payloadGroupFilter(ctx)
		if err != nil {
			return nil, err
		}
		return nil, s.jobs.PauseAll(groupFilter)
	default:
		// Enabling jobs.
		if ctx.Request.Has("id") {
			jobID, err := ctx.Request.Get("id").Int()
			if err != nil {
				return nil, err
			}
			return nil, s.jobs.ContinueJob(jobID)
		}
		groupFilter, err := payloadGroupFilter(ctx)
		if err != nil {
			return nil, err
		}
		return nil, s.jobs.ContinueAll(groupFilter)
	}
}

// manualRun returns once the job is tracked; transfers continue in the scheduler.
func (s *Server) manualRun(r *http.Request, jobID int64) (any, error) {
	// A run may outlive the HTTP request, but it must not be bound to it: the
	// scheduler uses its own context, and the response only reports the start.
	outcome, err := s.jobs.RunJob(context.WithoutCancel(r.Context()), jobID)
	if err != nil {
		return nil, err
	}
	return runSummary([]jobs.Outcome{outcome}), nil
}

func (s *Server) jobDelete(ctx *Context) (any, error) {
	if ctx.Request.Has("id") {
		jobID, err := ctx.Request.Get("id").Int()
		if err != nil {
			return nil, err
		}
		return nil, s.jobs.DeleteJob(jobID)
	}
	if ctx.Request.Has("taskId") {
		taskID, err := ctx.Request.Get("taskId").Int()
		if err != nil {
			return nil, err
		}
		return nil, s.tasks.Remove(taskID)
	}
	return nil, jobs.Error("lost_part")
}

// payloadGroupFilter reads groupId from the payload, allowing "ungrouped".
func payloadGroupFilter(ctx *Context) (any, error) {
	value, ok := ctx.Request.Raw("groupId")
	if !ok {
		return nil, nil
	}
	return value, nil
}

// runSummary renders the outcome of one or more runs. The frozen controller
// returns no data for these actions; the message names what happened so a client
// is never left guessing.
func runSummary(outcomes []jobs.Outcome) map[string]any {
	started := 0
	for _, outcome := range outcomes {
		if outcome.TaskID != 0 {
			started++
		}
	}
	return map[string]any{"started": started, "total": len(outcomes)}
}

// payloadMap exposes the parsed payload for handlers that pass it on wholesale.
func payloadMap(req *Request) map[string]any {
	values := map[string]any{}
	for _, key := range req.Keys() {
		if value, ok := req.Raw(key); ok {
			values[key] = value
		}
	}
	return values
}
