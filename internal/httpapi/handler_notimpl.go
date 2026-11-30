package httpapi

import "net/http"

// Every handler in this file covers a frozen route that this build does not
// implement. They return a business failure whose message names the exact
// action, so a client never mistakes a missing feature for success.

// job is controller/jobController.Job: job scheduling, task history and file
// retry belong to the scheduler and sync slices.
func (s *Server) job(w http.ResponseWriter, r *http.Request, ctx *Context) (any, error) {
	return nil, NotImplemented(ctx, "job "+r.Method+" /svr/job")
}

// retiredAndroidInstall is controller/updateController.AndroidInstallTrigger.
// Android support is retired by v0.2, so the route answers explicitly instead of
// silently disappearing.
func (s *Server) retiredAndroidInstall(w http.ResponseWriter, r *http.Request, ctx *Context) (any, error) {
	return nil, Errorf(ctx.Text("update_unsupported"))
}

// buildVersion is injected by the build script from version.txt.
var buildVersion = ""

// version reports the embedded program version.
func (s *Server) version() string {
	if buildVersion == "" {
		return "dev"
	}
	return buildVersion
}
