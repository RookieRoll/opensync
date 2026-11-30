package httpapi

import "net/http"

// Every handler in this file covers a frozen route that this build does not
// implement. They return a business failure whose message names the exact
// action, so a client never mistakes a missing feature for success.
//
// After the W1 (jobs/scheduler) and W8 (controllers) slices merged, this file
// holds a single route: Android install, retired by v0.2 and answered explicitly
// instead of silently disappearing.

// retiredAndroidInstall is controller/updateController.AndroidInstallTrigger.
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
