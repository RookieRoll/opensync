package httpapi

// buildVersion is injected by the build script from version.txt.
var buildVersion = ""

// version reports the embedded program version.
func (s *Server) version() string {
	if buildVersion == "" {
		return "dev"
	}
	return buildVersion
}
