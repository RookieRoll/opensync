// Package locales provides the language files shipped inside a release executable.
package locales

import "embed"

//go:embed *.yaml
var Files embed.FS
