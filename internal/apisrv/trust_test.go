package apisrv

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"taosync/internal/trustmanifest"
)

func pushManifest(t *testing.T, client *http.Client, target, key, contentType string, payload []byte) *http.Response {
	t.Helper()
	request, err := http.NewRequest(http.MethodPost, target, strings.NewReader(string(payload)))
	if err != nil {
		t.Fatal(err)
	}
	if key != "" {
		request.Header.Set("Authorization", "Bearer "+key)
	}
	if contentType != "" {
		request.Header.Set("Content-Type", contentType)
	}
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	return response
}

func manifestRows(t *testing.T, body string) []trustmanifest.Build {
	t.Helper()
	rows, err := trustmanifest.ParseBuilds([]byte(body))
	if err != nil {
		t.Fatalf("manifest did not parse: %v", err)
	}
	return rows
}

func catalogSummary(catalog *trustmanifest.DownloadsCatalog) string {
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

func TestTrustPushAuthorisationAndManifests(t *testing.T) {
	fake := newFakeAliyun(t)
	config := testConfig(t, fake)
	_, httpServer := newTestServer(t, config)
	client := httpServer.Client()
	target := httpServer.URL + "/v1/trust/manifest"

	sources, err := trustmanifest.DefaultDownloadSources()
	if err != nil {
		t.Fatal(err)
	}
	rows := []trustmanifest.Build{
		{Version: "v0.5.10", Arch: "linux-amd64", SHA256: strings.Repeat("e", 64), PublishedAt: "2026-11-20T09:54:33Z"},
		{Version: "v0.5.10", Arch: "windows-amd64", SHA256: strings.Repeat("f", 64)},
		{Version: "v0.5.9", Arch: "linux-amd64", SHA256: strings.Repeat("d", 64)},
		{Version: "v0.5.11-dev-build2", Arch: "linux-amd64", SHA256: strings.Repeat("7", 64)},
	}
	payload, err := trustmanifest.EncodeManifest(rows, trustmanifest.EncodeOptions{
		DownloadSources: &sources,
		VersionSources:  map[string][]string{"v0.5.9": {"github", "r2"}},
	})
	if err != nil {
		t.Fatal(err)
	}

	if rejected := pushManifest(t, client, target, "wrong-key", "application/json", payload); rejected.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong key = %d", rejected.StatusCode)
	}
	if rejected := pushManifest(t, client, target, "", "application/json", payload); rejected.StatusCode != http.StatusUnauthorized {
		t.Fatalf("missing key = %d", rejected.StatusCode)
	}
	if _, err := os.Stat(config.TrustDatabase); err == nil {
		t.Fatal("a rejected push must not create the registry")
	}

	unconfigured := config
	unconfigured.Trust.APIKey = ""
	unconfigured.TrustDatabase = filepath.Join(t.TempDir(), "trust.db")
	_, unconfiguredServer := newTestServer(t, unconfigured)
	if rejected := pushManifest(t, unconfiguredServer.Client(), unconfiguredServer.URL+"/v1/trust/manifest", "any-key", "application/json", payload); rejected.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unconfigured key = %d", rejected.StatusCode)
	}
	if _, err := os.Stat(unconfigured.TrustDatabase); err == nil {
		t.Fatal("an unconfigured key must disable writes entirely")
	}

	if rejected := pushManifest(t, client, target, testPushKey, "text/plain", payload); rejected.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("wrong content type = %d", rejected.StatusCode)
	}
	if pushed := pushManifest(t, client, target, testPushKey, "Application/JSON; charset=utf-8", payload); pushed.StatusCode != http.StatusNoContent {
		t.Fatalf("push = %d: %s", pushed.StatusCode, readBody(t, pushed))
	}

	stable := manifestRows(t, readBody(t, do(t, client, http.MethodGet, httpServer.URL+"/auth.json", "", nil)))
	if len(stable) != 3 || stable[0].Version != "v0.5.10" || stable[0].PublishedAt != "2026-11-20T09:54:33Z" {
		t.Fatalf("stable manifest = %+v", stable)
	}
	dev := manifestRows(t, readBody(t, do(t, client, http.MethodGet, httpServer.URL+"/auth-dev.json", "", nil)))
	if len(dev) != 1 || dev[0].Version != "v0.5.11-dev-build2" {
		t.Fatalf("dev manifest = %+v", dev)
	}
	version, latestRows, downloads, err := trustmanifest.ParseLatestDetails(
		[]byte(readBody(t, do(t, client, http.MethodGet, httpServer.URL+"/latest.json", "", nil))))
	if err != nil {
		t.Fatal(err)
	}
	if version != "v0.5.10" || len(latestRows) != 2 || downloads == nil {
		t.Fatalf("latest manifest = %q %d", version, len(latestRows))
	}
	if got := catalogSummary(downloads); got != "v0.5.10/stable/github v0.5.9/stable/github,r2" {
		t.Fatalf("catalog = %s", got)
	}

	// Replaying the same push is idempotent, and a later publication date never overwrites
	// the first one the release was published with.
	if replayed := pushManifest(t, client, target, testPushKey, "application/json", payload); replayed.StatusCode != http.StatusNoContent {
		t.Fatalf("replayed push = %d", replayed.StatusCode)
	}
	restamped, err := trustmanifest.EncodeManifest([]trustmanifest.Build{
		{Version: "v0.5.10", Arch: "linux-amd64", SHA256: strings.Repeat("e", 64), PublishedAt: "2027-01-01T00:00:00Z"},
	}, trustmanifest.EncodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if pushed := pushManifest(t, client, target, testPushKey, "application/json", restamped); pushed.StatusCode != http.StatusNoContent {
		t.Fatalf("restamped push = %d", pushed.StatusCode)
	}
	stable = manifestRows(t, readBody(t, do(t, client, http.MethodGet, httpServer.URL+"/auth.json", "", nil)))
	if len(stable) != 3 || stable[0].PublishedAt != "2026-11-20T09:54:33Z" {
		t.Fatalf("stable manifest after replay = %+v", stable)
	}

	for _, invalid := range []string{"not-json", `{"schema":1,"entries":[{"version":"v2","arch":"arm","sha256":"bad"}]}`} {
		if rejected := pushManifest(t, client, target, testPushKey, "application/json", []byte(invalid)); rejected.StatusCode != http.StatusBadRequest {
			t.Fatalf("invalid push (%s) = %d", invalid, rejected.StatusCode)
		}
	}
	if stable = manifestRows(t, readBody(t, do(t, client, http.MethodGet, httpServer.URL+"/auth.json", "", nil))); len(stable) != 3 {
		t.Fatalf("an invalid push must not change the registry: %+v", stable)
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
	logo := do(t, client, http.MethodGet, httpServer.URL+"/logo.ico", "", nil)
	expectedLogo, err := os.ReadFile(filepath.Join("..", "..", "logo.ico"))
	if err != nil {
		t.Fatal(err)
	}
	if readBody(t, logo) != string(expectedLogo) {
		t.Fatal("logo bytes differ from the frozen icon")
	}
}

func TestLegacyRegistryAndStatisticsFixtures(t *testing.T) {
	fake := newFakeAliyun(t)
	config := testConfig(t, fake)
	config.TrustDatabase = copyFixture(t, "legacy-trust.db")
	config.StatsDatabase = copyFixture(t, "legacy-sync-stats.db")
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

	stable := manifestRows(t, readBody(t, do(t, client, http.MethodGet, httpServer.URL+"/auth.json", "", nil)))
	if len(stable) != 3 {
		t.Fatalf("legacy stable manifest = %+v", stable)
	}
	version, latestRows, downloads, err := trustmanifest.ParseLatestDetails(
		[]byte(readBody(t, do(t, client, http.MethodGet, httpServer.URL+"/latest.json", "", nil))))
	if err != nil {
		t.Fatal(err)
	}
	if version != "v0.5.2" || len(latestRows) != 2 {
		t.Fatalf("legacy latest = %q %d", version, len(latestRows))
	}
	if got := catalogSummary(downloads); got != "v0.5.2/stable/github,r2,mirror v0.5.1/stable/github v0.5.3-dev-build1/dev/r2" {
		t.Fatalf("legacy catalog = %s", got)
	}
	if downloads.Versions[0].Assets["windows-amd64"] != "taoSync-v0.5.2-windows-amd64.zip" {
		t.Fatalf("legacy assets = %v", downloads.Versions[0].Assets)
	}

	// The legacy registry has no published_at column; a push upgrades it in place.
	upgrade, err := trustmanifest.EncodeManifest(nil, trustmanifest.EncodeOptions{
		VersionSources: map[string][]string{"v0.5.2": {"github"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if pushed := pushManifest(t, client, httpServer.URL+"/v1/trust/manifest", testPushKey, "application/json", upgrade); pushed.StatusCode != http.StatusNoContent {
		t.Fatalf("push into the legacy registry = %d", pushed.StatusCode)
	}
	_, _, upgraded, err := trustmanifest.ParseLatestDetails(
		[]byte(readBody(t, do(t, client, http.MethodGet, httpServer.URL+"/latest.json", "", nil))))
	if err != nil {
		t.Fatal(err)
	}
	// A push replaces the recorded upload map, exactly like the frozen publisher contract.
	if got := catalogSummary(upgraded); got != "v0.5.2/stable/github v0.5.1/stable/github" {
		t.Fatalf("catalog after upgrade = %s", got)
	}
}

func TestStatsEndpointValidation(t *testing.T) {
	fake := newFakeAliyun(t)
	config := testConfig(t, fake)
	_, httpServer := newTestServer(t, config)
	client := httpServer.Client()
	target := httpServer.URL + "/v1/stats"
	jsonHeaders := map[string]string{"Content-Type": "application/json"}

	if query := do(t, client, http.MethodGet, target+"?page=1", "", nil); query.StatusCode != http.StatusBadRequest {
		t.Fatalf("query string = %d", query.StatusCode)
	}
	if wrongType := do(t, client, http.MethodPost, target, `{"files":1,"bytes":2}`, map[string]string{"Content-Type": "text/plain"}); wrongType.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("content type = %d", wrongType.StatusCode)
	}

	invalidBodies := []string{
		`{}`,
		`[]`,
		`{"files":true,"bytes":0}`,
		`{"files":-1,"bytes":0}`,
		`{"files":1,"bytes":"1"}`,
		`{"files":1,"bytes":1,"name":"extra"}`,
		`{"files":0,"bytes":5}`,
		`{"files":1,"bytes":9223372036854775808}`,
		`{"files":1.5,"bytes":2}`,
		"",
	}
	for _, body := range invalidBodies {
		if rejected := do(t, client, http.MethodPost, target, body, jsonHeaders); rejected.StatusCode != http.StatusBadRequest {
			t.Fatalf("invalid report %q = %d", body, rejected.StatusCode)
		}
	}
	if totals := readBody(t, do(t, client, http.MethodGet, target, "", nil)); !strings.Contains(totals, `"files":"0"`) {
		t.Fatalf("invalid reports moved the totals: %s", totals)
	}

	if accepted := do(t, client, http.MethodPost, target, `{"files":3,"bytes":1234567890123}`, jsonHeaders); accepted.StatusCode != http.StatusNoContent {
		t.Fatalf("valid report = %d", accepted.StatusCode)
	}
	totals := map[string]string{}
	if err := json.Unmarshal([]byte(readBody(t, do(t, client, http.MethodGet, target, "", nil))), &totals); err != nil {
		t.Fatal(err)
	}
	if totals["files"] != "3" || totals["bytes"] != "1234567890123" {
		t.Fatalf("totals = %v", totals)
	}

	oversized := `{"files":1,"bytes":1,"pad":"` + strings.Repeat("x", 300) + `"}`
	if rejected := do(t, client, http.MethodPost, target, oversized, jsonHeaders); rejected.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized report = %d", rejected.StatusCode)
	}
	if totals := readBody(t, do(t, client, http.MethodGet, target, "", nil)); !strings.Contains(totals, `"files":"3"`) {
		t.Fatalf("oversized report moved the totals: %s", totals)
	}
}
