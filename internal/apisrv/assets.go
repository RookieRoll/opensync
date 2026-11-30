package apisrv

import (
	"fmt"
	"os"
	"path/filepath"

	"taosync/internal/releasemeta"
)

var errNoMetadata = fmt.Errorf("release metadata is not configured")

// ReleaseMetadata serves the three published update-manifest channels that the release
// publisher writes to <data>/release-metadata. This service never produces them; the
// retired trust registry's trust.db is no longer read or written here.
type ReleaseMetadata struct {
	stable, dev, latest []byte
}

// LoadReleaseMetadata reads and validates the three channels once at start-up, so a
// broken deployment fails loudly instead of serving half a registry.
func LoadReleaseMetadata(directory string) (*ReleaseMetadata, error) {
	stable, err := readManifest(directory, "auth.json")
	if err != nil {
		return nil, err
	}
	dev, err := readManifest(directory, "auth-dev.json")
	if err != nil {
		return nil, err
	}
	latest, err := readManifest(directory, "latest.json")
	if err != nil {
		return nil, err
	}
	return &ReleaseMetadata{stable: stable, dev: dev, latest: latest}, nil
}

// Channel returns the bytes of one channel: "stable", "dev" or "latest".
func (m *ReleaseMetadata) Channel(kind string) ([]byte, error) {
	switch kind {
	case "stable":
		return m.stable, nil
	case "dev":
		return m.dev, nil
	case "latest":
		return m.latest, nil
	}
	return nil, fmt.Errorf("invalid manifest kind %q", kind)
}

func readManifest(directory, name string) ([]byte, error) {
	raw, err := os.ReadFile(filepath.Join(directory, name))
	if err != nil {
		return nil, err
	}
	if len(raw) > releasemeta.MaxManifestBytes {
		return nil, fmt.Errorf("%s exceeds %d bytes", name, releasemeta.MaxManifestBytes)
	}
	return raw, nil
}
