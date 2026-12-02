package httpapi

import (
	"context"
	"time"
)

// Closer is a running listener handle (implemented in cmd/opensync).
type Closer interface{ Close() error }

// SetBuildVersion records the version injected by the build script.
func SetBuildVersion(version string) { buildVersion = version }

// ShutdownContext returns a context bounded by timeout, used by main on SIGTERM.
func ShutdownContext(timeout time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), timeout)
}
