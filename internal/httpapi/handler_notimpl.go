package httpapi

import "net/http"

// Every handler in this file covers a frozen route that W1 does not implement.
// They return a business failure whose message names the exact action, so a
// client never mistakes a missing feature for success. Each entry is also listed
// in NOTES-w1.md under "未完成".

// engine is controller/jobController.Alist. Engine management and directory
// browsing need the OpenList client and storage drivers (W3).
func (s *Server) engine(w http.ResponseWriter, r *http.Request, ctx *Context) (any, error) {
	return nil, NotImplemented(ctx, "engine "+r.Method+" /svr/alist")
}

// storage is controller/jobController.Storage (W3: storage drivers).
func (s *Server) storage(w http.ResponseWriter, r *http.Request, ctx *Context) (any, error) {
	return nil, NotImplemented(ctx, "storage "+r.Method+" /svr/storage")
}

// job is controller/jobController.Job: job scheduling, task history and file
// retry belong to the scheduler and sync slices (W2/W4).
func (s *Server) job(w http.ResponseWriter, r *http.Request, ctx *Context) (any, error) {
	return nil, NotImplemented(ctx, "job "+r.Method+" /svr/job")
}

// updateCheck is controller/updateController.UpdateCheck (W4: program update).
func (s *Server) updateCheck(w http.ResponseWriter, r *http.Request, ctx *Context) (any, error) {
	return nil, NotImplemented(ctx, "update updateCheck")
}

// updateReleases is controller/updateController.UpdateReleases.
func (s *Server) updateReleases(w http.ResponseWriter, r *http.Request, ctx *Context) (any, error) {
	return nil, NotImplemented(ctx, "update updateReleases")
}

// onlineUpdate is controller/updateController.OnlineUpdate.
func (s *Server) onlineUpdate(w http.ResponseWriter, r *http.Request, ctx *Context) (any, error) {
	return nil, NotImplemented(ctx, "update onlineUpdate")
}

// onlineUpdatePackage is controller/updateController.OnlineUpdatePackage.
func (s *Server) onlineUpdatePackage(w http.ResponseWriter, r *http.Request, ctx *Context) (any, error) {
	return nil, NotImplemented(ctx, "update onlineUpdatePackage")
}

// programUpload is controller/updateController.ProgramUpload.
func (s *Server) programUpload(w http.ResponseWriter, r *http.Request, ctx *Context) (any, error) {
	return nil, NotImplemented(ctx, "update programUpload")
}

// retiredAndroidInstall is controller/updateController.AndroidInstallTrigger.
// Android support is retired by v0.2, so the route answers explicitly instead of
// silently disappearing.
func (s *Server) retiredAndroidInstall(w http.ResponseWriter, r *http.Request, ctx *Context) (any, error) {
	return nil, Errorf(ctx.Text("update_unsupported"))
}
