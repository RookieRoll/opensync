package httpapi

import (
	"net/http"
	"os"
	"runtime"
)

// maxUpdateBytes mirrors programUpdate.MAX_BYTES for the info payload.
const maxUpdateBytes = 1 << 30

// updateInfo is controller/updateController.UpdateInfo -> programUpdate.info().
// The update engine itself (download, verify, supervised restart) belongs to W4;
// the info payload is reported with supported=false so a client never starts an
// update this build cannot perform.
func (s *Server) updateInfo(w http.ResponseWriter, r *http.Request, ctx *Context) (any, error) {
	w.Header().Set("Cache-Control", "no-store")
	return map[string]any{
		"architecture":     runtime.GOARCH,
		"target":           map[string]string{"os": runtime.GOOS, "arch": runtime.GOARCH},
		"version":          s.version(),
		"supported":        false,
		"onlineSupported":  false,
		"manualSupported":  false,
		"mode":             "unsupported",
		"maxBytes":         maxUpdateBytes,
		"container":        inContainer(),
		"result":           map[string]any{},
	}, nil
}

// version reports the embedded program version; the build sets it via ldflags.
func (s *Server) version() string {
	if buildVersion == "" {
		return "dev"
	}
	return buildVersion
}

// buildVersion is injected by the build script from version.txt.
var buildVersion = ""

// inContainer mirrors programUpdate._is_container.
func inContainer() bool {
	if _, err := os.Stat("/.dockerenv"); err == nil {
		return true
	}
	if _, err := os.Stat("/run/.containerenv"); err == nil {
		return true
	}
	return false
}
