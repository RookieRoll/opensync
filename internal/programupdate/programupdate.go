// Package programupdate is the Go peer of service/system/programUpdate: the
// release catalog behind /svr/settings/update, the digest check that only
// trusts a published latest.json entry, and the install that a supervisor picks
// up. Nothing here contacts a manifest endpoint: the only remote documents are
// the static latest.json / auth.json / auth-dev.json a release publishes.
package programupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"taosync/internal/releasemeta"
)

// Limits and origins are programUpdate's constants.
const (
	MaxBytes         = 256 << 20
	ManifestTimeout  = 20 * time.Second
	DownloadTimeout  = 260 * time.Second
	MaxManifestBytes = 32 << 20
)

// TrustOrigins are the two release hosts a client may trust.
var TrustOrigins = []string{"https://taoapi.dr34m.cn", "https://dr34m-cn.github.io/taosync"}

// legacyStableSources list the historical stable mirrors used when a release
// publishes no downloads catalog.
var legacyStableSources = []string{"github", "taoapi"}

// Error carries a locale key to the HTTP layer.
type Error struct{ Key string }

func (e *Error) Error() string { return e.Key }

// LocaleKey lets httpapi resolve the message in the request language.
func (e *Error) LocaleKey() string { return e.Key }

func fail(key string) error { return &Error{Key: key} }

// Options configure the service.
type Options struct {
	BeginInstall  func() error
	CancelInstall func()
	Restart       func()
	// Version is the running build's version (version.txt).
	Version string
	// Target overrides platform_target; empty means the build target.
	Target string
	// UpdateDir is TAO_UPDATE_DIR: where a downloaded executable is staged.
	UpdateDir string
	// ChannelDir is TAO_UPDATE_CHANNEL: where the request/result markers live.
	ChannelDir string
	// Sources is the published mirror catalogue; nil loads the embedded copy.
	Sources *releasemeta.DownloadSources
	// Client is the HTTP client used for downloads.
	Client *http.Client
	// Fetch retrieves one trust document; tests replace it.
	Fetch func(ctx context.Context, url string) ([]byte, error)
}

// Service is the update use-case layer.
type Service struct {
	options Options

	mutex         sync.Mutex
	state         *OnlineState
	attemptCancel context.CancelFunc
}

// New returns the service.
func New(options Options) *Service { return &Service{options: options} }

// SetFetch replaces the trust-document transport; tests point it at fixtures.
func (s *Service) SetFetch(fetch func(ctx context.Context, url string) ([]byte, error)) {
	s.options.Fetch = fetch
}

// UpdateDir is TAO_UPDATE_DIR: where a staged executable is written.
func (s *Service) UpdateDir() string { return s.options.UpdateDir }

// Version reports the running build's version.
func (s *Service) Version() string {
	if s.options.Version != "" {
		return s.options.Version
	}
	return "dev"
}

// Target is programUpdate.platform_target: the build's own release target.
func (s *Service) Target() string {
	if s.options.Target != "" {
		return s.options.Target
	}
	if raw, err := os.ReadFile("build-target.txt"); err == nil {
		if value := strings.TrimSpace(string(raw)); value != "" {
			return strings.ReplaceAll(value, "/", "-")
		}
	}
	return runtime.GOOS + "-" + archName(runtime.GOARCH)
}

func archName(arch string) string {
	switch arch {
	case "386":
		return "386"
	case "arm64":
		return "arm64"
	}
	return arch
}

// Supported is programUpdate.supported: only a packaged build that was given an
// update directory and channel can replace itself.
func (s *Service) Supported() bool {
	return s.options.UpdateDir != "" && s.options.ChannelDir != ""
}

// Info is programUpdate.info.
func (s *Service) Info() map[string]any {
	supported := s.Supported()
	mode := "unsupported"
	if supported {
		mode = "executable"
	}
	return map[string]any{
		"architecture":    runtime.GOARCH,
		"target":          s.Target(),
		"version":         s.Version(),
		"supported":       supported,
		"onlineSupported": supported,
		"manualSupported": supported,
		"mode":            mode,
		"maxBytes":        MaxBytes,
		"container":       InContainer(),
		"result":          s.readResult(),
	}
}

// InContainer mirrors programUpdate._is_container.
func InContainer() bool {
	for _, path := range []string{"/.dockerenv", "/run/.containerenv"} {
		if _, err := os.Stat(path); err == nil {
			return true
		}
	}
	return false
}

// readResult returns the supervisor's result marker, if any.
func (s *Service) readResult() map[string]any {
	if s.options.ChannelDir == "" {
		return map[string]any{}
	}
	raw, err := os.ReadFile(filepath.Join(s.options.ChannelDir, "result"))
	if err != nil {
		return map[string]any{}
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil || decoded == nil {
		return map[string]any{}
	}
	return decoded
}

// Check is programUpdate.check_latest_version.
func (s *Service) Check(ctx context.Context) map[string]any {
	current := s.Version()
	doc, err := s.firstLatest(ctx)
	if err != nil {
		return map[string]any{
			"currentVersion": current,
			"latestVersion":  nil,
			"hasUpdate":      false,
			"checked":        false,
		}
	}
	return map[string]any{
		"currentVersion": current,
		"latestVersion":  doc.version,
		"hasUpdate":      doc.version != "" && current != "" && releasemeta.IsNewerVersion(doc.version, current),
		"checked":        true,
	}
}

// Releases is programUpdate.get_online_releases. A failure to reach any trust
// origin is reported as update_trust_unavailable (HTTP 503).
func (s *Service) Releases(ctx context.Context) (map[string]any, error) {
	doc, err := s.firstLatest(ctx)
	if err != nil {
		return nil, fail("update_trust_unavailable")
	}
	return s.BuildCatalog(doc.version, doc.rows, doc.downloads), nil
}

// BuildCatalog is programUpdate.build_online_releases.
func (s *Service) BuildCatalog(latestVersion string, latestRows []releasemeta.Build, downloads *releasemeta.DownloadsCatalog) map[string]any {
	target := s.Target()
	current := s.Version()
	versions := make([]map[string]any, 0, 4)
	switch {
	case downloads != nil && len(downloads.Versions) > 0:
		for _, item := range downloads.Versions {
			if !releasemeta.IsNewerVersion(item.Version, current) {
				continue
			}
			filename := item.Assets[target]
			if filename == "" {
				continue
			}
			sources := resolveSources(item.Version, filename, target, item.Sources)
			if len(sources) == 0 {
				continue
			}
			versions = append(versions, map[string]any{
				"version":        item.Version,
				"channel":        item.Channel,
				"isLatestStable": latestVersion != "" && item.Version == latestVersion && item.Channel == "stable",
				"publishedAt":    nilIfBlank(item.PublishedAt),
				"filename":       filename,
				"sources":        sources,
			})
		}
	default:
		matches := false
		for _, row := range latestRows {
			if row.Arch == target {
				matches = true
				break
			}
		}
		if latestVersion != "" && releasemeta.IsNewerVersion(latestVersion, current) && matches {
			if filename := releasemeta.ArtifactFilename(latestVersion, target); filename != "" {
				published := s.sources().Stable
				legacy := make([]releasemeta.DownloadSource, 0, len(legacyStableSources))
				for _, source := range published {
					for _, id := range legacyStableSources {
						if source.ID == id {
							legacy = append(legacy, source)
						}
					}
				}
				versions = append(versions, map[string]any{
					"version":        latestVersion,
					"channel":        "stable",
					"isLatestStable": true,
					"publishedAt":    nil,
					"filename":       filename,
					"sources":        resolveSources(latestVersion, filename, target, legacy),
				})
			}
		}
	}
	latestAvailable := false
	for _, item := range versions {
		if item["isLatestStable"] == true {
			latestAvailable = true
			break
		}
	}
	return map[string]any{
		"currentVersion":  current,
		"latestVersion":   nilIfBlank(latestVersion),
		"latestAvailable": latestAvailable,
		"target":          target,
		"versions":        versions,
	}
}

// resolveSources is programUpdate._resolve_version_sources.
func resolveSources(version, filename, target string, sources []releasemeta.DownloadSource) []map[string]any {
	resolved := make([]map[string]any, 0, len(sources))
	for _, source := range sources {
		endpoint, err := releasemeta.RenderDownloadURL(source.URLTemplate, version, filename, target)
		if err != nil {
			continue
		}
		entry := map[string]any{"id": source.ID, "name": source.Name, "url": endpoint}
		if len(source.Labels) > 0 {
			entry["labels"] = source.Labels
		}
		resolved = append(resolved, entry)
	}
	return resolved
}

// Select is programUpdate.resolve_online_selection.
func Select(catalog map[string]any, versionChoice, sourceChoice string) (map[string]any, []map[string]any, bool, error) {
	versionKey := strings.TrimSpace(versionChoice)
	if versionKey == "" {
		versionKey = "latest"
	}
	sourceKey := strings.TrimSpace(sourceChoice)
	if sourceKey == "" {
		sourceKey = "auto"
	}
	versions, _ := catalog["versions"].([]map[string]any)
	current := strings.TrimSpace(stringOf(catalog["currentVersion"]))
	latest := strings.TrimSpace(stringOf(catalog["latestVersion"]))

	checkVersion := func(candidate string) error {
		if current == "" || candidate == "" {
			return nil
		}
		comparison, known := releasemeta.CompareVersions(candidate, current)
		if candidate == current || (known && comparison == 0) {
			return fail("update_already_running")
		}
		if known && comparison < 0 {
			return fail("update_downgrade_not_allowed")
		}
		return nil
	}
	var selected map[string]any
	if versionKey == "latest" {
		if err := checkVersion(latest); err != nil {
			return nil, nil, false, err
		}
		for _, item := range versions {
			if item["isLatestStable"] == true {
				selected = item
				break
			}
		}
	} else {
		if err := checkVersion(versionKey); err != nil {
			return nil, nil, false, err
		}
		for _, item := range versions {
			if stringOf(item["version"]) == versionKey {
				selected = item
				break
			}
		}
	}
	if selected == nil {
		return nil, nil, false, fail("update_version_unavailable")
	}
	if err := checkVersion(stringOf(selected["version"])); err != nil {
		return nil, nil, false, err
	}
	sources, _ := selected["sources"].([]map[string]any)
	if len(sources) == 0 {
		return nil, nil, false, fail("update_source_unavailable")
	}
	if sourceKey == "auto" {
		return selected, sources, true, nil
	}
	for _, source := range sources {
		if stringOf(source["id"]) == sourceKey {
			return selected, []map[string]any{source}, false, nil
		}
	}
	return nil, nil, false, fail("update_source_unavailable")
}

// VerifyDigest is programUpdate.verify_digest: the digest must appear in
// latest.json (or in auth.json / auth-dev.json) for this build's target.
func (s *Service) VerifyDigest(ctx context.Context, digest string, expectedVersion *string) error {
	target := s.Target()
	doc, err := s.firstLatest(ctx)
	if err != nil {
		return fail("update_trust_unavailable")
	}
	packages := map[string]bool{}
	otherVersions := map[string]bool{}
	collect := func(rows []releasemeta.Build) {
		for _, row := range rows {
			if !strings.EqualFold(row.SHA256, digest) {
				continue
			}
			if expectedVersion == nil || row.Version == *expectedVersion {
				packages[row.Arch] = true
				continue
			}
			otherVersions[row.Version] = true
		}
	}
	collect(doc.rows)
	if packages[target] {
		return nil
	}
	incomplete := false
	manifests := []string{"auth.json", "auth-dev.json"}
	if expectedVersion != nil {
		switch {
		case *expectedVersion == doc.version:
			manifests = nil
		case releasemeta.IsStableVersion(*expectedVersion):
			manifests = []string{"auth.json"}
		default:
			manifests = []string{"auth-dev.json"}
		}
	}
	for _, name := range manifests {
		raw, err := s.fetch(ctx, strings.TrimSuffix(doc.origin, "/")+"/"+name)
		if err != nil {
			incomplete = true
			continue
		}
		extra, err := releasemeta.ParseManifest(raw)
		if err != nil {
			incomplete = true
			continue
		}
		collect(extra)
		if packages[target] {
			return nil
		}
	}
	if len(packages) > 0 {
		names := make([]string, 0, len(packages))
		for arch := range packages {
			names = append(names, arch)
		}
		sortStrings(names)
		return &Error{Key: "update_wrong_arch"}
	}
	if len(otherVersions) > 0 {
		return fail("update_version_mismatch")
	}
	if incomplete {
		return fail("update_trust_unavailable")
	}
	return fail("update_not_trusted")
}

// --- trust documents -------------------------------------------------------

// latestDoc is one successfully parsed latest.json.
type latestDoc struct {
	origin    string
	version   string
	rows      []releasemeta.Build
	downloads *releasemeta.DownloadsCatalog
}

// firstLatest races latest.json across the trust origins and returns the first
// valid answer, preferring the configured order.
func (s *Service) firstLatest(ctx context.Context) (latestDoc, error) {
	type result struct {
		index     int
		origin    string
		version   string
		rows      []releasemeta.Build
		downloads *releasemeta.DownloadsCatalog
		err       error
	}
	results := make([]result, len(TrustOrigins))
	var wait sync.WaitGroup
	ctx, cancel := context.WithTimeout(ctx, ManifestTimeout)
	defer cancel()
	for index, origin := range TrustOrigins {
		wait.Add(1)
		go func(index int, origin string) {
			defer wait.Done()
			raw, err := s.fetch(ctx, strings.TrimSuffix(origin, "/")+"/latest.json")
			if err != nil {
				results[index] = result{index: index, err: err}
				return
			}
			version, rows, downloads, err := releasemeta.ParseLatestDetails(raw)
			results[index] = result{index: index, origin: origin, version: version, rows: rows, downloads: downloads, err: err}
		}(index, origin)
	}
	wait.Wait()
	for _, item := range results {
		if item.err == nil {
			return latestDoc{origin: item.origin, version: item.version, rows: item.rows, downloads: item.downloads}, nil
		}
	}
	return latestDoc{}, fail("update_trust_unavailable")
}

// fetch downloads one trust document through the injectable transport.
func (s *Service) fetch(ctx context.Context, endpoint string) ([]byte, error) {
	if s.options.Fetch != nil {
		return s.options.Fetch(ctx, endpoint)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept-Encoding", "identity")
	response, err := s.client().Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, fmt.Errorf("manifest unavailable")
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, MaxManifestBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > MaxManifestBytes {
		return nil, errors.New("manifest too large")
	}
	return raw, nil
}

func (s *Service) client() *http.Client {
	if s.options.Client != nil {
		return s.options.Client
	}
	return &http.Client{Timeout: DownloadTimeout}
}

// sources returns the published mirror catalogue, loading the embedded copy on
// first use.
func (s *Service) sources() releasemeta.DownloadSources {
	if s.options.Sources != nil {
		return *s.options.Sources
	}
	loaded, err := releasemeta.DefaultDownloadSources()
	if err != nil {
		return releasemeta.DownloadSources{}
	}
	return loaded
}

// --- install ---------------------------------------------------------------

// InstallVerified is programUpdate.install_verified: move the verified payload
// into the update slot and leave a request marker for the supervisor. Any write
// failure removes the slot again so a stale executable can never be launched.
func (s *Service) InstallVerified(upload string, digest, requestID string) error {
	if !s.Supported() {
		return fail("update_unsupported")
	}
	name, err := slotName(digest)
	if err != nil {
		return err
	}
	destination := filepath.Join(s.options.UpdateDir, name)
	if current, err := os.Executable(); err == nil && samePath(current, destination) {
		return fail("update_already_running")
	}
	committed := false
	if s.options.BeginInstall != nil {
		if err := s.options.BeginInstall(); err != nil {
			return fail("update_busy")
		}
		defer func() {
			if !committed && s.options.CancelInstall != nil {
				s.options.CancelInstall()
			}
		}()
	}
	if err := os.Chmod(upload, 0o700); err != nil {
		return fail("update_write_failed")
	}
	if err := os.Rename(upload, destination); err != nil {
		return fail("update_write_failed")
	}
	marker := map[string]any{"id": requestID, "digest": digest}
	if err := writeMarker(filepath.Join(s.options.ChannelDir, "request"), marker); err != nil {
		_ = os.Remove(destination)
		return fail("update_write_failed")
	}
	committed = true
	if s.options.Restart != nil {
		s.options.Restart()
	}
	return nil
}

func samePath(left, right string) bool {
	if absolute, err := filepath.Abs(left); err == nil {
		left = absolute
	}
	if absolute, err := filepath.Abs(right); err == nil {
		right = absolute
	}
	if runtime.GOOS == "windows" {
		return strings.EqualFold(filepath.Clean(left), filepath.Clean(right))
	}
	return filepath.Clean(left) == filepath.Clean(right)
}

// DigestFile hashes one file.
func DigestFile(path string) (string, error) {
	handle, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer handle.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, handle); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func nilIfBlank(value string) any {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	return value
}

func stringOf(value any) string {
	if typed, ok := value.(string); ok {
		return typed
	}
	return ""
}

func sortStrings(values []string) {
	for i := 1; i < len(values); i++ {
		for j := i; j > 0 && values[j] < values[j-1]; j-- {
			values[j], values[j-1] = values[j-1], values[j]
		}
	}
}
