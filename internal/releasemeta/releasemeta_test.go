package releasemeta

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestCompareAndClassifyVersions(t *testing.T) {
	cases := []struct {
		left, right string
		want        int
	}{
		{"v0.5.2", "v0.5.1", 1},
		{"v0.5.10", "v0.5.9", 1},
		{"v0.5.2", "v0.5.2-dev-build1", 1},
		{"v0.5.2-dev-build2", "v0.5.2-dev-build1", 1},
		{"v0.5.3-dev1", "v0.5.3-dev2", -1},
		{"v0.5.3-pre.beta1", "v0.5.3-pre.beta2", -1},
		{"v1.0", "v1.0.0", 0},
	}
	for _, item := range cases {
		got, ok := CompareVersions(item.left, item.right)
		if !ok || got != item.want {
			t.Fatalf("CompareVersions(%q, %q) = %d, %v; want %d", item.left, item.right, got, ok, item.want)
		}
	}
	if _, ok := CompareVersions("not-a-version", "v0.5.1"); ok {
		t.Fatal("unparseable versions must not compare")
	}
	for version, want := range map[string]bool{
		"v0.5.2": true, "v0.5.2-dev-build1": false, "v0.5.2-beta": false, "nightly": false,
	} {
		if got := IsStableVersion(version); got != want {
			t.Fatalf("IsStableVersion(%q) = %v; want %v", version, got, want)
		}
	}
	if !IsNewerVersion("v0.5.3", "v0.5.2") || IsNewerVersion("v0.5.2", "v0.5.2") || !IsNewerVersion("v0.5.3", "") {
		t.Fatal("IsNewerVersion ordering is wrong")
	}
	if IsNewerVersion("garbage", "v0.5.2") {
		t.Fatal("an unparseable candidate must never be newer")
	}
}

func TestArtifactFilename(t *testing.T) {
	cases := map[[2]string]string{
		{"v0.5.3", "linux-amd64"}:                   "opensync-v0.5.3-linux-amd64.tar.gz",
		{"v0.5.3", "windows-amd64"}:                 "opensync-v0.5.3-windows-amd64.zip",
		{"v0.5.3", "linux-StaticX-amd64"}:           "opensync-v0.5.3-linux-StaticX-amd64.zip",
		{"v0.5.3", "darwin-arm64"}:                  "opensync-v0.5.3-darwin-arm64.tar.gz",
		{"v0.5.3", "freebsd-amd64"}:                 "",
	}
	for input, want := range cases {
		if got := ArtifactFilename(input[0], input[1]); got != want {
			t.Fatalf("ArtifactFilename(%v) = %q; want %q", input, got, want)
		}
	}
}

func TestEncodeAndParseManifestRoundTrip(t *testing.T) {
	version := "v0.5.10"
	sources, err := LoadDownloadSources("../../testdata/release/download_sources.json")
	if err != nil {
		t.Fatal(err)
	}
	versionSources := map[string][]string{"v0.5.10": {"github", "r2"}}
	rows := []Build{
		{Version: version, Arch: "linux-amd64", SHA256: strings.Repeat("e", 64), PublishedAt: "2026-11-20T09:54:33Z"},
		{Version: version, Arch: "windows-amd64", SHA256: strings.Repeat("f", 64)},
		{Version: "v0.5.9", Arch: "linux-amd64", SHA256: strings.Repeat("d", 64)},
	}
	stable, dev, latestVersion, latest := SplitBuilds(rows)
	downloads := BuildDownloadsCatalog(stable, dev, &sources, versionSources)
	if latestVersion != version || len(latest) != 2 || len(dev) != 0 {
		t.Fatalf("unexpected split: latest=%q rows=%d dev=%d", latestVersion, len(latest), len(dev))
	}
	if len(downloads.Versions) != 2 {
		t.Fatalf("catalog must keep the two stable releases, got %d", len(downloads.Versions))
	}
	if ids := strings.Join(sourceIDs(downloads.Versions[0].Sources), ","); ids != "github,r2" {
		t.Fatalf("recorded sources must win, got %v", ids)
	}
	if ids := strings.Join(sourceIDs(downloads.Versions[1].Sources), ","); ids != "github" {
		t.Fatalf("unrecorded legacy releases fall back to GitHub only, got %v", ids)
	}

	stableRaw, err := EncodeManifest(stable, EncodeOptions{
		DownloadSources: &sources,
		VersionSources:  versionSources,
	})
	if err != nil {
		t.Fatal(err)
	}
	latestRaw, err := EncodeManifest(latest, EncodeOptions{Version: &latestVersion, Downloads: &downloads})
	if err != nil {
		t.Fatal(err)
	}
	parsedVersion, parsedRows, parsedDownloads, err := ParseLatestDetails(latestRaw)
	if err != nil {
		t.Fatal(err)
	}
	if parsedVersion != version || len(parsedRows) != len(latest) {
		t.Fatalf("round trip lost data: %q %d", parsedVersion, len(parsedRows))
	}
	if parsedRows[0].PublishedAt != "" {
		t.Fatal("public entries must stay three fields")
	}
	stamps, err := ParseBuilds(stableRaw)
	if err != nil {
		t.Fatal(err)
	}
	if stamps[0].PublishedAt != "2026-11-20T09:54:33Z" {
		t.Fatalf("publication date lost: %q", stamps[0].PublishedAt)
	}
	if parsedDownloads == nil || len(parsedDownloads.Versions) != 2 {
		t.Fatal("downloads catalog lost")
	}
	if parsedDownloads.Versions[0].Assets["windows-amd64"] != "opensync-v0.5.10-windows-amd64.zip" {
		t.Fatalf("asset naming is wrong: %v", parsedDownloads.Versions[0].Assets)
	}
	if parsedDownloads.Versions[0].Sources[1].Labels["zh-CN"] != "Cloudflare R2" {
		t.Fatalf("labels lost: %v", parsedDownloads.Versions[0].Sources[1])
	}
}

func TestLatestCatalogRetentionAndRecordedSources(t *testing.T) {
	rows := []Build{
		{Version: "v0.5.0", Arch: "linux-amd64", SHA256: strings.Repeat("1", 64), PublishedAt: "2026-11-10T00:00:00Z"},
		{Version: "v0.5.1", Arch: "linux-amd64", SHA256: strings.Repeat("2", 64), PublishedAt: "2026-11-12T00:00:00Z"},
		{Version: "v0.5.2", Arch: "linux-amd64", SHA256: strings.Repeat("3", 64), PublishedAt: "2026-11-14T00:00:00Z"},
		{Version: "v0.5.2", Arch: "windows-amd64", SHA256: strings.Repeat("4", 64), PublishedAt: "2026-11-14T00:00:00Z"},
		{Version: "v0.5.3", Arch: "linux-amd64", SHA256: strings.Repeat("5", 64), PublishedAt: "2026-11-16T00:00:00Z"},
		{Version: "v0.5.3", Arch: "linux-StaticX-amd64", SHA256: strings.Repeat("6", 64), PublishedAt: "2026-11-16T00:00:00Z"},
		{Version: "v0.5.4-dev-build1", Arch: "linux-amd64", SHA256: strings.Repeat("7", 64), PublishedAt: "2026-11-17T00:00:00Z"},
		{Version: "v0.5.4-beta.1", Arch: "linux-amd64", SHA256: strings.Repeat("8", 64), PublishedAt: "2026-11-18T00:00:00Z"},
		{Version: "v0.5.4-pre-build2", Arch: "linux-amd64", SHA256: strings.Repeat("9", 64), PublishedAt: "2026-11-19T00:00:00Z"},
	}
	sources, err := LoadDownloadSources("../../testdata/release/download_sources.json")
	if err != nil {
		t.Fatal(err)
	}
	stable, dev, latestVersion, latest := SplitBuilds(rows)
	if latestVersion != "v0.5.3" || len(latest) != 2 {
		t.Fatalf("latest window = %q (%d rows)", latestVersion, len(latest))
	}
	catalog := BuildDownloadsCatalog(stable, dev, &sources, nil)
	want := "v0.5.3/stable/github v0.5.2/stable/github v0.5.1/stable/github"
	if got := strings.Join(catalogSummary(catalog), " "); got != want {
		t.Fatalf("legacy catalog = %v", got)
	}

	recorded := map[string][]string{
		"v0.5.3":            {"github", "r2"},
		"v0.5.2":            {"github", "r2"},
		"v0.5.1":            {"github"},
		"v0.5.4-pre-build2": {"r2"},
		"v0.5.4-beta.1":     {"r2"},
		"v0.5.4-dev-build1": {},
	}
	catalog = BuildDownloadsCatalog(stable, dev, &sources, recorded)
	want = "v0.5.3/stable/github,r2 v0.5.2/stable/github,r2 v0.5.1/stable/github " +
		"v0.5.4-pre-build2/dev/r2 v0.5.4-beta.1/dev/r2"
	if got := strings.Join(catalogSummary(catalog), " "); got != want {
		t.Fatalf("recorded catalog = %v", got)
	}
	if catalog.Versions[0].Assets["linux-StaticX-amd64"] != "opensync-v0.5.3-linux-StaticX-amd64.zip" {
		t.Fatalf("assets = %v", catalog.Versions[0].Assets)
	}
}

func TestParseBuildsRejectsInvalidManifests(t *testing.T) {
	sha := strings.Repeat("a", 64)
	valid, err := EncodeManifest([]Build{{Version: "v0.5.1", Arch: "linux-amd64", SHA256: sha}}, EncodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	bad := map[string][]byte{
		"not json":        []byte("not-json"),
		"array":           []byte("[]"),
		"schema bool":     []byte("{\"schema\":true,\"entries\":[]}"),
		"schema float":    []byte("{\"schema\":1.0,\"entries\":[]}"),
		"missing entries": []byte("{\"schema\":1}"),
		"bad sha":         []byte("{\"schema\":1,\"entries\":[{\"version\":\"v1\",\"arch\":\"linux-amd64\",\"sha256\":\"bad\"}]}"),
		"extra field":     []byte("{\"schema\":1,\"entries\":[{\"version\":\"v1\",\"arch\":\"linux-amd64\",\"sha256\":\"" + sha + "\",\"note\":\"x\"}]}"),
		"bad stamp":       []byte("{\"schema\":1,\"entries\":[{\"version\":\"v1\",\"arch\":\"linux-amd64\",\"sha256\":\"" + sha + "\"}],\"publishedAt\":{\"v1/linux-amd64/" + sha + "\":\"2026-13-45T99:00:00Z\"}}"),
		"empty body":      {},
	}
	for name, raw := range bad {
		if _, err := ParseBuilds(raw); err == nil {
			t.Fatalf("%s: invalid manifest was accepted", name)
		}
	}
	if _, err := ParseBuilds(valid); err != nil {
		t.Fatalf("valid manifest rejected: %v", err)
	}

	invalidSources := []string{
		"{\"schema\":1,\"entries\":[],\"downloadSources\":{\"stable\":[{\"id\":\"auto\",\"name\":\"Reserved\",\"urlTemplate\":\"https://a.example/{filename}\"}],\"dev\":[]}}",
		"{\"schema\":1,\"entries\":[],\"downloadSources\":{\"stable\":[{\"id\":\"http\",\"name\":\"Insecure\",\"urlTemplate\":\"http://a.example/{filename}\"}],\"dev\":[]}}",
		"{\"schema\":1,\"entries\":[],\"downloadSources\":{\"stable\":[{\"id\":\"bad\",\"name\":\"Missing\",\"urlTemplate\":\"https://a.example/static.zip\"}],\"dev\":[]}}",
		"{\"schema\":1,\"entries\":[],\"downloadSources\":{\"stable\":[{\"id\":\"dup\",\"name\":\"A\",\"urlTemplate\":\"https://a.example/{filename}\"},{\"id\":\"dup\",\"name\":\"B\",\"urlTemplate\":\"https://b.example/{filename}\"}],\"dev\":[]}}",
		"{\"schema\":1,\"entries\":[],\"versionSources\":{\"../bad\":[\"github\"]}}",
		"{\"schema\":1,\"entries\":[],\"versionSources\":{\"v0.5.3\":\"github\"}}",
		"{\"schema\":1,\"entries\":[],\"versionSources\":{\"v0.5.3\":[\"auto\"]}}",
	}
	for _, payload := range invalidSources {
		sourcesErr := error(nil)
		if _, err := ParseDownloadSources([]byte(payload)); err != nil {
			sourcesErr = err
		}
		versionErr := error(nil)
		if _, err := ParseVersionSources([]byte(payload)); err != nil {
			versionErr = err
		}
		if sourcesErr == nil && versionErr == nil {
			t.Fatalf("invalid sources accepted: %s", payload)
		}
	}
}

func TestDownloadsCatalogRejectsTamperedAssets(t *testing.T) {
	cases := []string{
		"{\"sources\":\"nope\",\"versions\":[]}",
		"{\"versions\":[{\"version\":\"v1\",\"channel\":\"beta\",\"assets\":{},\"sources\":[]}]}",
		"{\"versions\":[{\"version\":\"v1\",\"channel\":\"stable\",\"assets\":{\"linux-amd64\":\"../evil.tar.gz\"},\"sources\":[]}]}",
		"{\"versions\":[{\"version\":\"v1\",\"channel\":\"stable\",\"assets\":{},\"sources\":[{\"id\":\"a\",\"name\":\"A\",\"urlTemplate\":\"https://a.example/{filename}\"},{\"id\":\"a\",\"name\":\"A\",\"urlTemplate\":\"https://a.example/{filename}\"}]}]}",
		"{\"versions\":[{\"version\":\"v1\",\"channel\":\"stable\",\"assets\":{},\"sources\":[],\"publishedAt\":\"yesterday\"}]}",
	}
	for _, payload := range cases {
		var decoded any
		if err := json.Unmarshal([]byte(payload), &decoded); err != nil {
			t.Fatal(err)
		}
		if _, err := NormalizeDownloadsCatalog(decoded); err == nil {
			t.Fatalf("invalid downloads catalog accepted: %s", payload)
		}
	}
}

func TestRenderDownloadURLEncodesSubstitutions(t *testing.T) {
	rendered, err := RenderDownloadURL("https://cdn.example/{version}/{filename}", "v0.5.3", "opensync-v0.5.3-linux amd64.tar.gz", "")
	if err != nil {
		t.Fatal(err)
	}
	if rendered != "https://cdn.example/v0.5.3/opensync-v0.5.3-linux%20amd64.tar.gz" {
		t.Fatalf("rendered = %q", rendered)
	}
	for _, template := range []string{
		"https://cdn.example/{unknown}/{filename}",
		"https://cdn.example/{version}/{filename",
		"http://cdn.example/{version}/{filename}",
	} {
		if _, err := RenderDownloadURL(template, "v1", "file.zip", ""); err == nil {
			t.Fatalf("invalid template accepted: %s", template)
		}
	}
}

func sourceIDs(sources []DownloadSource) []string {
	ids := make([]string, len(sources))
	for index, source := range sources {
		ids[index] = source.ID
	}
	return ids
}

func catalogSummary(catalog DownloadsCatalog) []string {
	items := make([]string, 0, len(catalog.Versions))
	for _, version := range catalog.Versions {
		items = append(items, version.Version+"/"+version.Channel+"/"+strings.Join(sourceIDs(version.Sources), ","))
	}
	return items
}
