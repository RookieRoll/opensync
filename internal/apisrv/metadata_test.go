package apisrv

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"taosync/internal/releasemeta"
)

// releaseMetadataDir writes the three published documents the publisher produces and
// returns the directory the service reads them from.
func releaseMetadataDir(t *testing.T, stable, dev, latest string) string {
	t.Helper()
	directory := t.TempDir()
	for name, body := range map[string]string{"auth.json": stable, "auth-dev.json": dev, "latest.json": latest} {
		if body == "" {
			continue
		}
		if err := os.WriteFile(filepath.Join(directory, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return directory
}

// publishedMetadata builds the three channels exactly like the frozen publisher did and
// returns them in the order releaseMetadataDir expects.
func publishedMetadata(t *testing.T) (stable, dev, latest string) {
	t.Helper()
	sources, err := releasemeta.DefaultDownloadSources()
	if err != nil {
		t.Fatal(err)
	}
	stableRows := []releasemeta.Build{
		{Version: "v0.5.9", Arch: "linux-amd64", SHA256: strings.Repeat("a", 64)},
		{Version: "v0.5.10", Arch: "linux-amd64", SHA256: strings.Repeat("b", 64)},
		{Version: "v0.5.10", Arch: "windows-amd64", SHA256: strings.Repeat("c", 64)},
	}
	devRows := []releasemeta.Build{
		{Version: "v0.5.11-dev-build1", Arch: "linux-amd64", SHA256: strings.Repeat("d", 64)},
	}
	versionSources := map[string][]string{"v0.5.9": {"github"}, "v0.5.10": {"github", "r2"}, "v0.5.11-dev-build1": {"r2"}}

	stableBytes, err := releasemeta.EncodeManifest(stableRows, releasemeta.EncodeOptions{
		DownloadSources: &sources, VersionSources: versionSources,
	})
	if err != nil {
		t.Fatal(err)
	}
	devBytes, err := releasemeta.EncodeManifest(devRows, releasemeta.EncodeOptions{
		DownloadSources: &sources, VersionSources: versionSources,
	})
	if err != nil {
		t.Fatal(err)
	}
	channelStable, channelDev, latestVersion, latestRows := releasemeta.SplitBuilds(append(append([]releasemeta.Build{}, stableRows...), devRows...))
	downloads := releasemeta.BuildDownloadsCatalog(channelStable, channelDev, &sources, versionSources)
	latestBytes, err := releasemeta.EncodeManifest(latestRows, releasemeta.EncodeOptions{
		Version: &latestVersion, Downloads: &downloads,
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(stableBytes), string(devBytes), string(latestBytes)
}

func manifestRows(t *testing.T, body string) []releasemeta.Build {
	t.Helper()
	rows, err := releasemeta.ParseBuilds([]byte(body))
	if err != nil {
		t.Fatalf("manifest did not parse: %v", err)
	}
	return rows
}

func catalogSummary(catalog *releasemeta.DownloadsCatalog) string {
	items := make([]string, 0, len(catalog.Versions))
	for _, version := range catalog.Versions {
		ids := make([]string, 0, len(version.Sources))
		for _, source := range version.Sources {
			ids = append(ids, source.ID)
		}
		items = append(items, version.Version+"/"+version.Channel+"/"+strings.Join(ids, ","))
	}
	return strings.Join(items, " ")
}

// TestPublishedMetadataChannels covers the served documents: every channel comes back
// verbatim from disk, the retirement of the push endpoint is a 404, and the landing page
// links the three files without listing any registry contents.
func TestPublishedMetadataChannels(t *testing.T) {
	stable, dev, latest := publishedMetadata(t)
	fake := newFakeAliyun(t)
	config := testConfig(t, fake)
	config.ReleaseMetadataPath = releaseMetadataDir(t, stable, dev, latest)
	_, httpServer := newTestServer(t, config)
	client := httpServer.Client()

	for target, want := range map[string]string{
		"/auth.json":     stable,
		"/auth-dev.json": dev,
		"/latest.json":   latest,
	} {
		response := do(t, client, http.MethodGet, httpServer.URL+target, "", nil)
		if response.StatusCode != http.StatusOK || response.Header.Get("Cache-Control") != "no-store" {
			t.Fatalf("%s = %d", target, response.StatusCode)
		}
		if body := readBody(t, response); body != want {
			t.Fatalf("%s differs from the published bytes", target)
		}
	}

	// The retired registry endpoints must be gone.
	for _, retired := range []struct{ method, target string }{
		{http.MethodGet, "/v1/trust/manifest"},
		{http.MethodPost, "/v1/trust/manifest"},
	} {
		response := do(t, client, retired.method, httpServer.URL+retired.target, "{\"entries\":[]}", map[string]string{"Content-Type": "application/json"})
		if response.StatusCode != http.StatusNotFound {
			t.Fatalf("%s %s = %d, want 404", retired.method, retired.target, response.StatusCode)
		}
		response.Body.Close()
	}

	index := do(t, client, http.MethodGet, httpServer.URL+"/", "", nil)
	indexBody := readBody(t, index)
	explicit := readBody(t, do(t, client, http.MethodGet, httpServer.URL+"/index.html", "", nil))
	if indexBody != explicit || index.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal("the landing page must be served identically for / and /index.html")
	}
	for _, link := range []string{"./auth.json", "./auth-dev.json", "./latest.json"} {
		if !strings.Contains(indexBody, link) {
			t.Fatalf("landing page lost %s", link)
		}
	}
	if strings.Contains(indexBody, "构建授信列表") {
		t.Fatal("the retired registry listing page is still served")
	}
}

// TestRetiredRegistryLeavesLegacyDatabaseAlone proves the service never opens trust.db:
// the legacy fixture keeps its exact bytes across a start-up and every read endpoint.
func TestRetiredRegistryLeavesLegacyDatabaseAlone(t *testing.T) {
	stable, dev, latest := publishedMetadata(t)
	fake := newFakeAliyun(t)
	config := testConfig(t, fake)
	config.StatsDatabase = copyFixture(t, "legacy-sync-stats.db")
	config.ReleaseMetadataPath = releaseMetadataDir(t, stable, dev, latest)
	legacyRegistry := copyFixture(t, "legacy-trust.db")
	before, err := os.ReadFile(legacyRegistry)
	if err != nil {
		t.Fatal(err)
	}
	_, httpServer := newTestServer(t, config)
	client := httpServer.Client()

	stats := do(t, client, http.MethodGet, httpServer.URL+"/v1/stats", "", nil)
	if stats.StatusCode != http.StatusOK || stats.Header.Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("stats = %d", stats.StatusCode)
	}
	totals := map[string]string{}
	if err := json.Unmarshal([]byte(readBody(t, stats)), &totals); err != nil {
		t.Fatal(err)
	}
	if totals["files"] != "123456789012345678901234567890" ||
		totals["bytes"] != "98765432109876543210987654321098765" {
		t.Fatalf("legacy totals = %v", totals)
	}
	if rows := manifestRows(t, readBody(t, do(t, client, http.MethodGet, httpServer.URL+"/auth.json", "", nil))); len(rows) != 3 {
		t.Fatalf("stable manifest = %+v", rows)
	}
	version, latestRows, downloads, err := releasemeta.ParseLatestDetails(
		[]byte(readBody(t, do(t, client, http.MethodGet, httpServer.URL+"/latest.json", "", nil))))
	if err != nil {
		t.Fatal(err)
	}
	if version != "v0.5.10" || len(latestRows) != 2 {
		t.Fatalf("latest = %q %d", version, len(latestRows))
	}
	if got := catalogSummary(downloads); got != "v0.5.10/stable/github,r2 v0.5.9/stable/github v0.5.11-dev-build1/dev/r2" {
		t.Fatalf("catalog = %s", got)
	}

	// Nothing in the service may create, migrate or rewrite the retired registry.
	after, err := os.ReadFile(legacyRegistry)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatal("the retired trust.db was modified")
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(config.ReleaseMetadataPath), "trust.db")); err == nil {
		t.Fatal("the service created a trust.db next to its config")
	}
}

// TestMetadataMissingFailsLoudly keeps a broken deployment a start-up error.
func TestMetadataMissingFailsLoudly(t *testing.T) {
	if _, err := LoadReleaseMetadata(t.TempDir()); err == nil {
		t.Fatal("an empty metadata directory must not start")
	}
	partial := releaseMetadataDir(t, "{\"entries\":[]}", "", "")
	if _, err := LoadReleaseMetadata(partial); err == nil {
		t.Fatal("a missing channel must not start")
	}
}
