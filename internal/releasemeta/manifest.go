package trustmanifest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Build is one manifest entry together with its optional first-publication date.
type Build struct {
	Version     string
	Arch        string
	SHA256      string
	PublishedAt string // RFC3339 UTC stamp, empty when unknown
}

var (
	stampRegexp    = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z$`)
	manifestFields = []string{"version", "arch", "sha256"}
)

// ChannelBuilds is the per-version grouping used by the catalogs.
type ChannelBuilds struct {
	PublishedAt string
	Assets      map[string]string
}

// EncodeOptions are the optional manifest sections.
type EncodeOptions struct {
	Version         *string
	DownloadSources *DownloadSources
	VersionSources  map[string][]string
	Downloads       *DownloadsCatalog
}

type manifestEntry struct {
	Version string `json:"version"`
	Arch    string `json:"arch"`
	SHA256  string `json:"sha256"`
}

type manifestDoc struct {
	Schema          int                 `json:"schema"`
	Version         string              `json:"version,omitempty"`
	Entries         []manifestEntry     `json:"entries"`
	PublishedAt     map[string]string   `json:"publishedAt"`
	DownloadSources *DownloadSources    `json:"downloadSources,omitempty"`
	VersionSources  map[string][]string `json:"versionSources,omitempty"`
	Downloads       *DownloadsCatalog   `json:"downloads,omitempty"`
}

// ParseBuilds decodes a manifest document into build rows, validating every entry.
func ParseBuilds(raw []byte) ([]Build, error) {
	if len(raw) > MaxManifestBytes {
		return nil, fmt.Errorf("manifest too large")
	}
	value, err := decodeJSON(raw)
	if err != nil {
		return nil, fmt.Errorf("invalid manifest")
	}
	doc, ok := value.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("invalid manifest")
	}
	schema, ok := doc["schema"].(json.Number)
	if !ok || schema.String() != "1" {
		return nil, fmt.Errorf("invalid manifest")
	}
	entries, ok := doc["entries"].([]any)
	if !ok {
		return nil, fmt.Errorf("invalid manifest")
	}
	published := map[string]any{}
	if rawPublished, present := doc["publishedAt"]; present {
		typed, ok := rawPublished.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("invalid publication dates")
		}
		published = typed
	}
	rows := make([]Build, 0, len(entries))
	for _, rawItem := range entries {
		item, ok := rawItem.(map[string]any)
		if !ok || len(item) != len(manifestFields) {
			return nil, fmt.Errorf("invalid manifest entry")
		}
		texts := make([]string, len(manifestFields))
		for index, field := range manifestFields {
			text, ok := item[field].(string)
			if !ok {
				return nil, fmt.Errorf("invalid manifest entry")
			}
			texts[index] = text
		}
		row := Build{Version: texts[0], Arch: texts[1], SHA256: texts[2]}
		if !IsLabel(row.Version) || !IsLabel(row.Arch) || !sha256Regexp.MatchString(row.SHA256) {
			return nil, fmt.Errorf("invalid manifest entry")
		}
		key := row.Version + "/" + row.Arch + "/" + row.SHA256
		if stamp, present := published[key]; present {
			text, ok := stamp.(string)
			if !ok {
				return nil, fmt.Errorf("invalid publication date")
			}
			if _, err := validateStamp(text); err != nil {
				return nil, err
			}
			row.PublishedAt = text
		}
		rows = append(rows, row)
	}
	return rows, nil
}

// ParseManifest decodes a manifest into the public three-field entries.
func ParseManifest(raw []byte) ([]Build, error) {
	rows, err := ParseBuilds(raw)
	if err != nil {
		return nil, err
	}
	for index := range rows {
		rows[index].PublishedAt = ""
	}
	return rows, nil
}

// EncodeManifest renders a manifest document.
func EncodeManifest(rows []Build, options EncodeOptions) ([]byte, error) {
	order := make([]string, 0, len(rows))
	stamps := map[string]string{}
	for _, row := range rows {
		key := row.Version + "/" + row.Arch + "/" + row.SHA256
		existing, seen := stamps[key]
		if !seen {
			order = append(order, key)
			stamps[key] = row.PublishedAt
			continue
		}
		if existing == "" && row.PublishedAt != "" {
			stamps[key] = row.PublishedAt
		}
	}
	doc := manifestDoc{
		Schema:      1,
		Entries:     make([]manifestEntry, 0, len(order)),
		PublishedAt: map[string]string{},
	}
	for _, key := range order {
		parts := splitManifestKey(key)
		doc.Entries = append(doc.Entries, manifestEntry{Version: parts[0], Arch: parts[1], SHA256: parts[2]})
		if stamp := stamps[key]; stamp != "" {
			doc.PublishedAt[key] = stamp
		}
	}
	if options.Version != nil {
		if !IsLabel(*options.Version) {
			return nil, fmt.Errorf("invalid manifest version")
		}
		doc.Version = *options.Version
	}
	if options.DownloadSources != nil {
		doc.DownloadSources = options.DownloadSources
	}
	if options.VersionSources != nil {
		doc.VersionSources = options.VersionSources
	}
	if options.Downloads != nil {
		doc.Downloads = options.Downloads
	}
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(doc); err != nil {
		return nil, err
	}
	if buffer.Len() > MaxManifestBytes {
		return nil, fmt.Errorf("manifest too large")
	}
	return buffer.Bytes(), nil
}

// SplitBuilds deduplicates builds and splits them into stable, dev and latest windows.
func SplitBuilds(rows []Build) (stable, dev []Build, latestVersion string, latest []Build) {
	order := make([]string, 0, len(rows))
	builds := map[string]Build{}
	for _, row := range rows {
		key := row.Version + "/" + row.Arch + "/" + row.SHA256
		existing, seen := builds[key]
		if !seen {
			order = append(order, key)
			builds[key] = row
			continue
		}
		if existing.PublishedAt == "" && row.PublishedAt != "" {
			existing.PublishedAt = row.PublishedAt
			builds[key] = existing
		}
	}
	stable = []Build{}
	dev = []Build{}
	for _, key := range order {
		row := builds[key]
		if IsStableVersion(row.Version) {
			stable = append(stable, row)
		} else {
			dev = append(dev, row)
		}
	}
	latest = []Build{}
	if len(stable) > 0 {
		best := StableVersionKey(stable[0].Version)
		for _, row := range stable {
			if key := StableVersionKey(row.Version); key.Compare(best) > 0 {
				best = key
			}
		}
		for _, row := range stable {
			if StableVersionKey(row.Version).Compare(best) == 0 {
				latestVersion = row.Version
			}
		}
		for _, row := range stable {
			if row.Version == latestVersion {
				latest = append(latest, row)
			}
		}
	}
	return stable, dev, latestVersion, latest
}

// GroupChannelBuilds groups rows per version and orders them newest first.
func GroupChannelBuilds(rows []Build, channel string) ([]string, map[string]ChannelBuilds) {
	grouped := map[string]ChannelBuilds{}
	order := []string{}
	for _, row := range rows {
		entry, seen := grouped[row.Version]
		if !seen {
			entry = ChannelBuilds{Assets: map[string]string{}}
			grouped[row.Version] = entry
			order = append(order, row.Version)
		}
		if row.PublishedAt != "" && row.PublishedAt > entry.PublishedAt {
			entry.PublishedAt = row.PublishedAt
		}
		if filename := ArtifactFilename(row.Version, row.Arch); filename != "" {
			entry.Assets[row.Arch] = filename
		}
		grouped[row.Version] = entry
	}
	ordered := make([]string, len(order))
	copy(ordered, order)
	sort.SliceStable(ordered, func(i, j int) bool {
		left, right := ordered[i], ordered[j]
		if channel == "stable" {
			if result := StableVersionKey(left).Compare(StableVersionKey(right)); result != 0 {
				return result > 0
			}
			if grouped[left].PublishedAt != grouped[right].PublishedAt {
				return grouped[left].PublishedAt > grouped[right].PublishedAt
			}
			return left > right
		}
		if grouped[left].PublishedAt != grouped[right].PublishedAt {
			return grouped[left].PublishedAt > grouped[right].PublishedAt
		}
		if result := NaturalVersionKey(left).Compare(NaturalVersionKey(right)); result != 0 {
			return result > 0
		}
		return left > right
	})
	return ordered, grouped
}

// ParseDownloadSources returns the downloadSources section, nil when absent.
func ParseDownloadSources(raw []byte) (*DownloadSources, error) {
	value, present, err := optionalSection(raw, "downloadSources")
	if err != nil || !present {
		return nil, err
	}
	sources, err := NormalizeDownloadSources(value)
	if err != nil {
		return nil, err
	}
	return &sources, nil
}

// ParseVersionSources returns the versionSources section, nil when absent.
func ParseVersionSources(raw []byte) (map[string][]string, error) {
	value, present, err := optionalSection(raw, "versionSources")
	if err != nil || !present {
		return nil, err
	}
	return NormalizeVersionSources(value)
}

// ParseLatestDetails decodes a latest.json document, including its download catalog.
func ParseLatestDetails(raw []byte) (string, []Build, *DownloadsCatalog, error) {
	rows, err := ParseBuilds(raw)
	if err != nil {
		return "", nil, nil, err
	}
	value, err := decodeJSON(raw)
	if err != nil {
		return "", nil, nil, fmt.Errorf("invalid manifest")
	}
	doc, ok := value.(map[string]any)
	if !ok {
		return "", nil, nil, fmt.Errorf("invalid manifest")
	}
	version := ""
	if rawVersion, present := doc["version"]; present && rawVersion != nil {
		text, ok := rawVersion.(string)
		if !ok || !IsLabel(text) {
			return "", nil, nil, fmt.Errorf("invalid latest version")
		}
		if len(rows) == 0 {
			return "", nil, nil, fmt.Errorf("latest version does not match entries")
		}
		for _, row := range rows {
			if row.Version != text {
				return "", nil, nil, fmt.Errorf("latest version does not match entries")
			}
		}
		version = text
	} else if len(rows) > 0 {
		unique := map[string]bool{}
		for _, row := range rows {
			unique[row.Version] = true
		}
		if len(unique) == 1 {
			for candidate := range unique {
				version = candidate
			}
		} else {
			best := StableKey(nil)
			found := false
			for candidate := range unique {
				if !IsStableVersion(candidate) {
					continue
				}
				key := StableVersionKey(candidate)
				if !found || key.Compare(best) > 0 {
					best = key
					version = candidate
					found = true
				}
			}
			if !found {
				return "", nil, nil, fmt.Errorf("ambiguous latest manifest")
			}
		}
	}
	var downloads *DownloadsCatalog
	if rawDownloads, present := doc["downloads"]; present && rawDownloads != nil {
		catalog, err := NormalizeDownloadsCatalog(rawDownloads)
		if err != nil {
			return "", nil, nil, err
		}
		downloads = &catalog
	}
	for index := range rows {
		rows[index].PublishedAt = ""
	}
	return version, rows, downloads, nil
}

// ParseLatest decodes a latest.json document without its download catalog.
func ParseLatest(raw []byte) (string, []Build, error) {
	version, rows, _, err := ParseLatestDetails(raw)
	return version, rows, err
}

func optionalSection(raw []byte, key string) (any, bool, error) {
	if len(raw) > MaxManifestBytes {
		return nil, false, fmt.Errorf("manifest too large")
	}
	value, err := decodeJSON(raw)
	if err != nil {
		return nil, false, fmt.Errorf("invalid manifest")
	}
	doc, ok := value.(map[string]any)
	if !ok {
		return nil, false, nil
	}
	section, present := doc[key]
	if !present {
		return nil, false, nil
	}
	return section, true, nil
}

func decodeJSON(raw []byte) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, fmt.Errorf("invalid manifest")
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return nil, fmt.Errorf("invalid manifest")
	}
	return value, nil
}

func validateStamp(stamp string) (string, error) {
	if !stampRegexp.MatchString(stamp) {
		return "", fmt.Errorf("invalid publication date")
	}
	if _, err := time.Parse("2006-01-02T15:04:05Z", stamp); err != nil {
		return "", fmt.Errorf("invalid publication date")
	}
	return stamp, nil
}

func splitManifestKey(key string) [3]string {
	parts := strings.SplitN(key, "/", 3)
	if len(parts) != 3 {
		return [3]string{key, "", ""}
	}
	return [3]string{parts[0], parts[1], parts[2]}
}
