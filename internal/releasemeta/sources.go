package trustmanifest

import (
	_ "embed"
	"fmt"
	"net/url"
	"os"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// MaxManifestBytes bounds both accepted and produced manifests.
	MaxManifestBytes = 16 * 1024 * 1024
	// StableDownloadRetention and DevDownloadRetention are the published catalogs' lengths.
	StableDownloadRetention = 3
	DevDownloadRetention    = 2
	MaxDownloadSources      = 32
	MaxVersionSources       = 512
)

// Channels are the manifest channels in output order.
var Channels = []string{"stable", "dev"}

// LegacyStableFallbackSources are the only mirrors historical stable releases may advertise.
var LegacyStableFallbackSources = map[string]bool{"github": true}

//go:embed download_sources.json
var embeddedDownloadSources []byte

// DownloadSource describes one published mirror of a release artifact.
type DownloadSource struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	URLTemplate string            `json:"urlTemplate"`
	Labels      map[string]string `json:"labels,omitempty"`
}

// DownloadSources lists the mirrors per channel; both channels are always present.
type DownloadSources struct {
	Stable []DownloadSource `json:"stable"`
	Dev    []DownloadSource `json:"dev"`
}

// Channels returns the sources of the given channel.
func (d DownloadSources) Channel(channel string) []DownloadSource {
	if channel == "dev" {
		return d.Dev
	}
	return d.Stable
}

func withChannel(current DownloadSources, channel string, items []DownloadSource) DownloadSources {
	if channel == "dev" {
		current.Dev = items
	} else {
		current.Stable = items
	}
	return current
}

// LoadDownloadSources reads a download source file; an empty path uses the embedded catalog.
func LoadDownloadSources(path string) (DownloadSources, error) {
	if path == "" {
		return NormalizeDownloadSourcesJSON(embeddedDownloadSources)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return DownloadSources{}, err
	}
	return NormalizeDownloadSourcesJSON(raw)
}

// DefaultDownloadSources returns the catalog embedded in this package.
func DefaultDownloadSources() (DownloadSources, error) { return LoadDownloadSources("") }

// NormalizeDownloadSourcesJSON decodes and validates a download source document.
func NormalizeDownloadSourcesJSON(raw []byte) (DownloadSources, error) {
	value, err := decodeJSON(raw)
	if err != nil {
		return DownloadSources{}, err
	}
	return NormalizeDownloadSources(value)
}

// NormalizeDownloadSources validates a decoded JSON object of channel sources.
func NormalizeDownloadSources(value any) (DownloadSources, error) {
	raw, ok := value.(map[string]any)
	if !ok {
		return DownloadSources{}, fmt.Errorf("invalid download sources")
	}
	for key := range raw {
		if key != "stable" && key != "dev" {
			return DownloadSources{}, fmt.Errorf("invalid download sources")
		}
	}
	result := DownloadSources{}
	for _, channel := range Channels {
		items := []DownloadSource{}
		if rawItems, present := raw[channel]; present {
			list, ok := rawItems.([]any)
			if !ok || len(list) > MaxDownloadSources {
				return DownloadSources{}, fmt.Errorf("invalid download sources")
			}
			seen := map[string]bool{}
			for _, item := range list {
				source, err := NormalizeDownloadSource(item)
				if err != nil {
					return DownloadSources{}, err
				}
				if seen[source.ID] {
					return DownloadSources{}, fmt.Errorf("duplicate download source id")
				}
				seen[source.ID] = true
				items = append(items, source)
			}
		}
		result = withChannel(result, channel, items)
	}
	return result, nil
}

// NormalizeDownloadSource validates a single decoded JSON download source.
func NormalizeDownloadSource(value any) (DownloadSource, error) {
	item, ok := value.(map[string]any)
	if !ok {
		return DownloadSource{}, fmt.Errorf("invalid download source")
	}
	sourceID, _ := item["id"].(string)
	if !IsLabel(sourceID) || strings.EqualFold(sourceID, "auto") {
		return DownloadSource{}, fmt.Errorf("invalid download source id")
	}
	name, ok := validText(item["name"], 128)
	if !ok {
		return DownloadSource{}, fmt.Errorf("invalid download source name")
	}
	template, ok := item["urlTemplate"].(string)
	if !ok || len(template) > 512 {
		return DownloadSource{}, fmt.Errorf("invalid download source template")
	}
	placeholders := placeholderRegexp.FindAllStringSubmatch(template, -1)
	if len(placeholders) == 0 {
		return DownloadSource{}, fmt.Errorf("invalid download source template")
	}
	hasFile := false
	for _, placeholder := range placeholders {
		if placeholder[1] != "version" && placeholder[1] != "filename" && placeholder[1] != "arch" {
			return DownloadSource{}, fmt.Errorf("invalid download source template")
		}
		if placeholder[1] != "version" {
			hasFile = true
		}
	}
	if !hasFile {
		return DownloadSource{}, fmt.Errorf("invalid download source template")
	}
	if _, err := RenderDownloadURL(template, "v1.0.0", "taoSync-v1.0.0-linux-amd64.tar.gz", "linux-amd64"); err != nil {
		return DownloadSource{}, fmt.Errorf("invalid download source template")
	}
	normalized := DownloadSource{ID: sourceID, Name: name, URLTemplate: template}
	if rawLabels, present := item["labels"]; present && rawLabels != nil {
		labels, ok := rawLabels.(map[string]any)
		if !ok || len(labels) > 16 {
			return DownloadSource{}, fmt.Errorf("invalid download source labels")
		}
		clean := map[string]string{}
		for key, rawValue := range labels {
			if !localeKeyPattern.MatchString(key) {
				return DownloadSource{}, fmt.Errorf("invalid download source labels")
			}
			text, ok := validText(rawValue, 128)
			if !ok {
				return DownloadSource{}, fmt.Errorf("invalid download source labels")
			}
			clean[key] = text
		}
		if len(clean) > 0 {
			normalized.Labels = clean
		}
	}
	return normalized, nil
}

// NormalizeVersionSources validates the per-version list of mirrors that really received uploads.
func NormalizeVersionSources(value any) (map[string][]string, error) {
	raw, ok := value.(map[string]any)
	if !ok || len(raw) > MaxVersionSources {
		return nil, fmt.Errorf("invalid version sources")
	}
	versions := make([]string, 0, len(raw))
	for version := range raw {
		versions = append(versions, version)
	}
	sort.Strings(versions)
	result := make(map[string][]string, len(raw))
	for _, version := range versions {
		if !IsLabel(version) {
			return nil, fmt.Errorf("invalid version sources")
		}
		list, ok := raw[version].([]any)
		if !ok || len(list) > MaxDownloadSources {
			return nil, fmt.Errorf("invalid version sources")
		}
		cleaned := []string{}
		seen := map[string]bool{}
		for _, rawID := range list {
			sourceID, ok := rawID.(string)
			if !ok || !IsLabel(sourceID) || strings.EqualFold(sourceID, "auto") {
				return nil, fmt.Errorf("invalid version sources")
			}
			if !seen[sourceID] {
				seen[sourceID] = true
				cleaned = append(cleaned, sourceID)
			}
		}
		sort.Strings(cleaned)
		result[version] = cleaned
	}
	return result, nil
}

// RenderDownloadURL expands a source template with percent-encoded substitutions.
func RenderDownloadURL(template, version, filename, arch string) (string, error) {
	values := map[string]string{
		"version":  quotePython(version),
		"filename": quotePython(filename),
		"arch":     quotePython(arch),
	}
	var failure error
	rendered := placeholderRegexp.ReplaceAllStringFunc(template, func(match string) string {
		key := match[1 : len(match)-1]
		value, ok := values[key]
		if !ok {
			failure = fmt.Errorf("invalid url template placeholder")
			return match
		}
		return value
	})
	if failure != nil {
		return "", failure
	}
	if strings.ContainsAny(rendered, "{}") {
		return "", fmt.Errorf("invalid url template")
	}
	return validateHTTPSURL(rendered, 1024)
}

// ArtifactFilename is the release asset name for a version/arch pair, empty when unknown.
func ArtifactFilename(version, arch string) string {
	if !IsLabel(version) || !IsLabel(arch) {
		return ""
	}
	switch {
	case strings.HasPrefix(arch, "windows-"), strings.HasPrefix(arch, "linux-StaticX-"):
		return "taoSync-" + version + "-" + arch + ".zip"
	case strings.HasPrefix(arch, "darwin-"), strings.HasPrefix(arch, "linux-"):
		return "taoSync-" + version + "-" + arch + ".tar.gz"
	case arch == "android-arm64-v8a+armeabi-v7a":
		return "taoSync-" + version + "-android-debug.apk"
	}
	return ""
}

// DownloadedCatalog is the /latest.json download catalog.
type DownloadsCatalog struct {
	Sources  DownloadSources    `json:"sources"`
	Versions []DownloadsVersion `json:"versions"`
}

// DownloadsVersion is one retained release with its assets and mirrors.
type DownloadsVersion struct {
	Version     string            `json:"version"`
	Channel     string            `json:"channel"`
	Assets      map[string]string `json:"assets"`
	Sources     []DownloadSource  `json:"sources"`
	PublishedAt string            `json:"publishedAt,omitempty"`
}

// BuildDownloadsCatalog groups retained releases per channel with their mirrors.
func BuildDownloadsCatalog(stable, dev []Build, downloadSources *DownloadSources, versionSources map[string][]string) DownloadsCatalog {
	sources := DownloadSources{}
	if downloadSources != nil {
		sources = *downloadSources
	}
	versions := append(
		groupChannelVersions(stable, "stable", sources.Channel("stable"), StableDownloadRetention, versionSources),
		groupChannelVersions(dev, "dev", sources.Channel("dev"), DevDownloadRetention, versionSources)...,
	)
	if versions == nil {
		versions = []DownloadsVersion{}
	}
	return DownloadsCatalog{Sources: sources, Versions: versions}
}

func groupChannelVersions(rows []Build, channel string, sources []DownloadSource, limit int, versionSources map[string][]string) []DownloadsVersion {
	ordered, grouped := GroupChannelBuilds(rows, channel)
	items := []DownloadsVersion{}
	for _, version := range ordered {
		info := grouped[version]
		if len(info.Assets) == 0 {
			continue
		}
		matched := resolveSourcesForVersion(version, channel, sources, versionSources)
		if len(matched) == 0 {
			continue
		}
		assets := make(map[string]string, len(info.Assets))
		for arch, filename := range info.Assets {
			assets[arch] = filename
		}
		item := DownloadsVersion{Version: version, Channel: channel, Assets: assets, Sources: matched}
		item.PublishedAt = info.PublishedAt
		items = append(items, item)
		if len(items) >= limit {
			break
		}
	}
	return items
}

func resolveSourcesForVersion(version, channel string, channelSources []DownloadSource, versionSources map[string][]string) []DownloadSource {
	matched := []DownloadSource{}
	if allowed, ok := versionSources[version]; ok {
		allowedIDs := map[string]bool{}
		for _, id := range allowed {
			allowedIDs[id] = true
		}
		for _, source := range channelSources {
			if allowedIDs[source.ID] {
				matched = append(matched, cloneSource(source))
			}
		}
		return matched
	}
	// Unrecorded historical versions must never advertise R2 or custom mirrors without
	// proof; legacy stable releases were published to GitHub Releases only.
	if channel == "stable" {
		for _, source := range channelSources {
			if LegacyStableFallbackSources[source.ID] {
				matched = append(matched, cloneSource(source))
			}
		}
	}
	return matched
}

func cloneSource(source DownloadSource) DownloadSource {
	if source.Labels == nil {
		return source
	}
	labels := make(map[string]string, len(source.Labels))
	for key, value := range source.Labels {
		labels[key] = value
	}
	source.Labels = labels
	return source
}

// NormalizeDownloadsCatalog validates a decoded JSON downloads catalog.
func NormalizeDownloadsCatalog(value any) (DownloadsCatalog, error) {
	raw, ok := value.(map[string]any)
	if !ok {
		return DownloadsCatalog{}, fmt.Errorf("invalid downloads catalog")
	}
	rawVersions, ok := raw["versions"].([]any)
	if !ok || len(rawVersions) > 64 {
		return DownloadsCatalog{}, fmt.Errorf("invalid downloads catalog")
	}
	catalog := DownloadsCatalog{Versions: []DownloadsVersion{}}
	if rawSources, present := raw["sources"]; present {
		sources, err := NormalizeDownloadSources(rawSources)
		if err != nil {
			return DownloadsCatalog{}, fmt.Errorf("invalid downloads catalog")
		}
		catalog.Sources = sources
	}
	seenVersions := map[string]bool{}
	for _, rawItem := range rawVersions {
		item, ok := rawItem.(map[string]any)
		if !ok {
			return DownloadsCatalog{}, fmt.Errorf("invalid downloads version")
		}
		version, _ := item["version"].(string)
		channel, _ := item["channel"].(string)
		if !IsLabel(version) || seenVersions[version] || (channel != "stable" && channel != "dev") {
			return DownloadsCatalog{}, fmt.Errorf("invalid downloads version")
		}
		seenVersions[version] = true
		rawAssets, ok := item["assets"].(map[string]any)
		if !ok || len(rawAssets) > 64 {
			return DownloadsCatalog{}, fmt.Errorf("invalid downloads assets")
		}
		assets := make(map[string]string, len(rawAssets))
		for arch, rawFilename := range rawAssets {
			filename, _ := rawFilename.(string)
			if !IsLabel(arch) || !IsLabel(filename) || strings.Contains(filename, "..") {
				return DownloadsCatalog{}, fmt.Errorf("invalid downloads assets")
			}
			assets[arch] = filename
		}
		rawSources, ok := item["sources"].([]any)
		if !ok || len(rawSources) > MaxDownloadSources {
			return DownloadsCatalog{}, fmt.Errorf("invalid downloads sources")
		}
		itemSources := []DownloadSource{}
		seenIDs := map[string]bool{}
		for _, rawSource := range rawSources {
			source, err := NormalizeDownloadSource(rawSource)
			if err != nil {
				return DownloadsCatalog{}, fmt.Errorf("invalid downloads sources")
			}
			if seenIDs[source.ID] {
				return DownloadsCatalog{}, fmt.Errorf("duplicate download source id")
			}
			seenIDs[source.ID] = true
			itemSources = append(itemSources, source)
		}
		entry := DownloadsVersion{Version: version, Channel: channel, Assets: assets, Sources: itemSources}
		if stamp, present := item["publishedAt"]; present && stamp != nil {
			text, ok := stamp.(string)
			if !ok {
				return DownloadsCatalog{}, fmt.Errorf("invalid publication date")
			}
			if _, err := validateStamp(text); err != nil {
				return DownloadsCatalog{}, err
			}
			entry.PublishedAt = text
		}
		catalog.Versions = append(catalog.Versions, entry)
	}
	return catalog, nil
}

func validText(value any, limit int) (string, bool) {
	text, ok := value.(string)
	if !ok {
		return "", false
	}
	cleaned := strings.TrimSpace(text)
	if cleaned == "" || utf8.RuneCountInString(cleaned) > limit {
		return "", false
	}
	for _, char := range cleaned {
		if char < 32 || char == 127 {
			return "", false
		}
	}
	return cleaned, true
}

func validateHTTPSURL(value string, limit int) (string, error) {
	if value == "" || len(value) > limit {
		return "", fmt.Errorf("invalid download url")
	}
	for _, char := range value {
		if unicode.IsSpace(char) || char < 32 || char == 127 {
			return "", fmt.Errorf("invalid download url")
		}
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" ||
		parsed.User != nil || parsed.Fragment != "" {
		return "", fmt.Errorf("invalid download url")
	}
	return value, nil
}

func quotePython(value string) string {
	var builder strings.Builder
	for _, char := range []byte(value) {
		switch {
		case char >= 'A' && char <= 'Z', char >= 'a' && char <= 'z', char >= '0' && char <= '9',
			char == '_', char == '.', char == '-', char == '~':
			builder.WriteByte(char)
		default:
			fmt.Fprintf(&builder, "%%%02X", char)
		}
	}
	return builder.String()
}
