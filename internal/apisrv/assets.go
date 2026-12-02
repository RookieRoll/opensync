package apisrv

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"opensync/internal/releasemeta"
)

var errNoMetadata = fmt.Errorf("release metadata is not configured")

// managedChannels are the three published documents, in the order the frozen service
// rendered them.
var managedChannels = []struct{ kind, file string }{
	{kind: "stable", file: "auth.json"},
	{kind: "dev", file: "auth-dev.json"},
	{kind: "latest", file: "latest.json"},
}

// ReleaseMetadata serves the three published update-manifest channels that the release
// publisher writes to <data>/release-metadata. The service never produces them; the
// retired trust registry's trust.db is not read or written here.
//
// A channel with no published document is served as the frozen empty manifest, exactly
// like the Python service answered an empty registry with 200 and "entries": [] — a fresh
// deployment must start without copying anything in. A document that exists but does not
// decode is still a hard start-up error: that is a broken deployment, not emptiness.
type ReleaseMetadata struct {
	channels map[string][]byte
	missing  []string
}

// LoadReleaseMetadata reads the three channels once at start-up. Missing files (or a
// missing directory) fall back to the frozen empty manifest and are reported through
// Warnings; malformed content aborts the start-up.
func LoadReleaseMetadata(directory string) (*ReleaseMetadata, error) {
	empty, err := emptyManifests()
	if err != nil {
		return nil, err
	}
	metadata := &ReleaseMetadata{channels: make(map[string][]byte, len(managedChannels))}
	for _, channel := range managedChannels {
		raw, err := os.ReadFile(filepath.Join(directory, channel.file))
		if errors.Is(err, fs.ErrNotExist) {
			metadata.channels[channel.kind] = empty[channel.kind]
			metadata.missing = append(metadata.missing, channel.file)
			continue
		}
		if err != nil {
			return nil, err
		}
		if err := validateManifest(channel, raw); err != nil {
			return nil, err
		}
		metadata.channels[channel.kind] = raw
	}
	return metadata, nil
}

// Warnings lists the documents that were not found and are served empty instead.
func (m *ReleaseMetadata) Warnings() []string { return m.missing }

// Channel returns the bytes of one channel: "stable", "dev" or "latest".
func (m *ReleaseMetadata) Channel(kind string) ([]byte, error) {
	raw, ok := m.channels[kind]
	if !ok {
		return nil, fmt.Errorf("invalid manifest kind %q", kind)
	}
	return raw, nil
}

func validateManifest(channel struct{ kind, file string }, raw []byte) error {
	if len(raw) > releasemeta.MaxManifestBytes {
		return fmt.Errorf("%s exceeds %d bytes", channel.file, releasemeta.MaxManifestBytes)
	}
	var err error
	if channel.kind == "latest" {
		_, _, _, err = releasemeta.ParseLatestDetails(raw)
	} else {
		_, err = releasemeta.ParseBuilds(raw)
	}
	if err != nil {
		return fmt.Errorf("%s is not a valid release manifest: %w", channel.file, err)
	}
	return nil
}

// emptyManifests renders the frozen empty documents once per process. They are the exact
// shapes the Python service produced from an empty registry: no entries, an empty
// publishedAt map and the default download sources.
func emptyManifests() (map[string][]byte, error) {
	sources, err := releasemeta.DefaultDownloadSources()
	if err != nil {
		return nil, err
	}
	versionSources := map[string][]string{}
	stable, err := releasemeta.EncodeManifest(nil, releasemeta.EncodeOptions{
		DownloadSources: &sources, VersionSources: versionSources,
	})
	if err != nil {
		return nil, err
	}
	dev, err := releasemeta.EncodeManifest(nil, releasemeta.EncodeOptions{
		DownloadSources: &sources, VersionSources: versionSources,
	})
	if err != nil {
		return nil, err
	}
	downloads := releasemeta.BuildDownloadsCatalog(nil, nil, &sources, versionSources)
	latest, err := releasemeta.EncodeManifest(nil, releasemeta.EncodeOptions{Downloads: &downloads})
	if err != nil {
		return nil, err
	}
	return map[string][]byte{"stable": stable, "dev": dev, "latest": latest}, nil
}
