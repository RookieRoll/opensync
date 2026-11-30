package releasechecks

import (
	"encoding/json"
	"os"
	"path/filepath"

	"taosync/internal/trustmanifest"
)

// SplitOptions drive Split.
type SplitOptions struct {
	Sources             trustmanifest.DownloadSources
	PriorVersionSources map[string][]string
	Receipts            []Receipt
	Probe               bool
	ProbeFn             ProbeFunc
}

// SplitResult is the three manifests publish-trust.sh commits.
type SplitResult struct {
	Stable         []byte
	Dev            []byte
	Latest         []byte
	LatestVersion  string
	VersionSources map[string][]string
	Downloads      trustmanifest.DownloadsCatalog
}

// Split partitions merged builds into the stable, dev and latest manifests the
// auth branch publishes, resolving which mirrors really hold each version.
func Split(merged []trustmanifest.Build, options SplitOptions) (SplitResult, error) {
	sources := options.Sources
	stable, dev, latestVersion, latest := trustmanifest.SplitBuilds(merged)
	versionSources, err := ResolveVersionSources(stable, dev, sources, ResolveOptions{
		PriorVersionSources: options.PriorVersionSources,
		Receipts:            options.Receipts,
		Probe:               options.Probe,
		ProbeFn:             options.ProbeFn,
	})
	if err != nil {
		return SplitResult{}, err
	}
	downloads := trustmanifest.BuildDownloadsCatalog(stable, dev, &sources, versionSources)
	result := SplitResult{LatestVersion: latestVersion, VersionSources: versionSources, Downloads: downloads}
	if result.Stable, err = trustmanifest.EncodeManifest(stable, trustmanifest.EncodeOptions{
		DownloadSources: &sources,
		VersionSources:  versionSources,
	}); err != nil {
		return SplitResult{}, err
	}
	if result.Dev, err = trustmanifest.EncodeManifest(dev, trustmanifest.EncodeOptions{
		DownloadSources: &sources,
		VersionSources:  versionSources,
	}); err != nil {
		return SplitResult{}, err
	}
	// latest.json keeps its version field only when a stable release exists; until
	// then it is an empty document so the published file is never missing.
	var version *string
	if latestVersion != "" {
		version = &latestVersion
	}
	if result.Latest, err = trustmanifest.EncodeManifest(latest, trustmanifest.EncodeOptions{
		Version:   version,
		Downloads: &downloads,
	}); err != nil {
		return SplitResult{}, err
	}
	return result, nil
}

// MergeManifests concatenates the builds of the given manifest documents.
func MergeManifests(documents [][]byte) ([]trustmanifest.Build, error) {
	merged := []trustmanifest.Build{}
	for _, document := range documents {
		rows, err := trustmanifest.ParseBuilds(document)
		if err != nil {
			return nil, err
		}
		merged = append(merged, rows...)
	}
	return merged, nil
}

// ReadManifests loads manifest files, where "-" stands for "no document".
func ReadManifests(paths []string) ([][]byte, error) {
	documents := [][]byte{}
	for _, path := range paths {
		if path == "-" {
			continue
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		documents = append(documents, raw)
	}
	return documents, nil
}

// WriteReceipt renders the JSON receipt a publish job uploads as an artifact.
// presentVersions is omitted for sources that never prune versions.
func WriteReceipt(path, source, version string, present []string) error {
	receipt := map[string]any{"source": source, "version": version}
	if present != nil {
		receipt["presentVersions"] = present
	}
	raw, err := json.MarshalIndent(receipt, "", "  ")
	if err != nil {
		return err
	}
	if directory := filepath.Dir(path); directory != "." {
		if err := os.MkdirAll(directory, 0o777); err != nil {
			return err
		}
	}
	return os.WriteFile(path, append(raw, '\n'), 0o666)
}
