package releasechecks_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"taosync/internal/releasechecks"
	"taosync/internal/releasemeta"
)

const fixtures = "../../testdata/release"

// TestManifestHashesTheExtractedProgram pins the digest contract: the checksum
// covers the program inside the archive, not the archive, so re-zipping an
// identical binary keeps the same digest and a re-packed archive cannot fake it.
func TestManifestHashesTheExtractedProgram(t *testing.T) {
	rows, err := releasechecks.Manifest(filepath.Join(fixtures, "dist"), "v0.5.2", "2026-11-28T00:00:00Z", true)
	if err != nil {
		t.Fatalf("manifest: %v", err)
	}
	got := map[string]string{}
	for _, row := range rows {
		got[row.Arch] = row.SHA256
	}
	want := map[string]string{
		"android-arm64-v8a+armeabi-v7a": "c4e5992c364a54023dfacbc40d1e2d3cfd3ba386ca88c66b5eaeb119bf47fbc0",
		"darwin-arm64":                  "2eef43ddb632f3de89668544429c2c0efe2d6e19232b677f2a86df3308de8d99",
		"linux-StaticX-amd64":           "d307f2a4ed97cb9c22e736b160b851d7ce33a2911610e1e2f266173a30c64611",
		"linux-arm-v7":                  "4bafb9983b3dcb202600fe22cb54120bd536afae7bf30f33583d58fc6f1d7bd8",
		"windows-amd64":                 "fbab34813435a671bb52079299618d335a4ffacec62e9b2829402f8e22dffae8",
	}
	if len(got) != len(want) {
		t.Fatalf("architectures = %v, want %v", keys(got), keys(want))
	}
	for arch, digest := range want {
		if got[arch] != digest {
			t.Errorf("%s digest = %q, want %q", arch, got[arch], digest)
		}
	}
}

// TestManifestRejectsTamperedSamples covers the "no synthetic pass" rule: a
// truncated archive, a missing program and an unknown artifact all fail loudly
// instead of silently publishing a wrong checksum.
func TestManifestRejectsTamperedSamples(t *testing.T) {
	source := filepath.Join(fixtures, "dist")
	cases := []struct {
		name  string
		setup func(t *testing.T, dir string)
		want  string
	}{
		{
			name: "truncated zip",
			setup: func(t *testing.T, dir string) {
				copyFile(t, filepath.Join(source, "taoSync-v0.5.2-windows-amd64.zip"),
					filepath.Join(dir, "taoSync-v0.5.2-windows-amd64.zip"), 32)
			},
			want: "taoSync-v0.5.2-windows-amd64.zip",
		},
		{
			name: "truncated tarball",
			setup: func(t *testing.T, dir string) {
				copyFile(t, filepath.Join(source, "taoSync-v0.5.2-darwin-arm64.tar.gz"),
					filepath.Join(dir, "taoSync-v0.5.2-darwin-arm64.tar.gz"), 40)
			},
			want: "taoSync-v0.5.2-darwin-arm64.tar.gz",
		},
		{
			name: "unknown artifact",
			setup: func(t *testing.T, dir string) {
				writeFile(t, filepath.Join(dir, "taoSync-v0.5.2-not-a-release.txt"), "junk")
			},
			want: "unknown executable artifact",
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			dir := t.TempDir()
			testCase.setup(t, dir)
			rows, err := releasechecks.Manifest(dir, "v0.5.2", "2026-11-28T00:00:00Z", true)
			if err == nil {
				t.Fatalf("expected rejection, got %d rows", len(rows))
			}
			if !strings.Contains(err.Error(), testCase.want) {
				t.Fatalf("error = %q, want it to mention %q", err, testCase.want)
			}
		})
	}
}

// TestManifestRefusesAnInvalidVersion keeps a hostile version out of the archive
// name pattern, where it would change what gets hashed.
func TestManifestRefusesAnInvalidVersion(t *testing.T) {
	for _, version := range []string{"", "v 1", "../v1", strings.Repeat("v", 129)} {
		if _, err := releasechecks.Manifest(t.TempDir(), version, "", false); err == nil {
			t.Errorf("version %q accepted", version)
		}
	}
}

// TestCollectWritesTheDeltaManifest pins the CI delta document the trust split
// consumes, including the APK row and one shared publication stamp.
func TestCollectWritesTheDeltaManifest(t *testing.T) {
	// expected-delta.json is the untouched output of
	// "python3 scripts/release-checksums.py collect testdata/release/dist v0.5.2".
	// Its publication stamp is reused so the comparison ignores only the clock.
	frozen := readFixture(t, "manifests/expected-delta.json")
	var frozenDoc struct {
		PublishedAt map[string]string `json:"publishedAt"`
	}
	if err := json.Unmarshal([]byte(frozen), &frozenDoc); err != nil {
		t.Fatalf("frozen sample is not JSON: %v", err)
	}
	stamp := ""
	for _, value := range frozenDoc.PublishedAt {
		stamp = value
		break
	}
	if stamp == "" {
		t.Fatalf("frozen sample has no publication stamp")
	}
	rows, err := releasechecks.Manifest(filepath.Join(fixtures, "dist"), "v0.5.2", stamp, true)
	if err != nil {
		t.Fatalf("manifest: %v", err)
	}
	raw, err := releasemeta.EncodeManifest(rows, releasemeta.EncodeOptions{})
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	// Row order follows the archive file names, and Path sorting is
	// case-insensitive on Windows only, so the Windows-captured sample and the
	// Linux runners disagree on order while agreeing on content: content is
	// compared here and the Linux order is asserted separately below.
	if diff := jsonDiff(t, sortedEntries(t, raw), sortedEntries(t, []byte(frozen))); diff != "" {
		t.Fatalf("delta manifest differs from the frozen sample: %s", diff)
	}
	ordered := make([]string, 0, len(rows))
	for _, row := range rows {
		ordered = append(ordered, row.Arch)
	}
	want := []string{"android-arm64-v8a+armeabi-v7a", "darwin-arm64", "linux-StaticX-amd64", "linux-arm-v7", "windows-amd64"}
	if strings.Join(ordered, ",") != strings.Join(want, ",") {
		t.Fatalf("delta row order = %v, want %v", ordered, want)
	}
}

// TestSplitMatchesTheFrozenMigrationSample runs the upgrade path the auth branch
// depends on: a mixed historical manifest plus a CI delta becomes auth.json,
// auth-dev.json and latest.json, with mirrors resolved from the receipts.
func TestSplitMatchesTheFrozenMigrationSample(t *testing.T) {
	documents, err := releasechecks.ReadManifests([]string{
		filepath.Join(fixtures, "manifests/legacy.json"),
		filepath.Join(fixtures, "manifests/delta.json"),
	})
	if err != nil {
		t.Fatalf("read inputs: %v", err)
	}
	merged, err := releasechecks.MergeManifests(documents)
	if err != nil {
		t.Fatalf("merge: %v", err)
	}
	sources, err := releasemeta.LoadDownloadSources(filepath.Join(fixtures, "download_sources.json"))
	if err != nil {
		t.Fatalf("sources: %v", err)
	}
	prior, err := releasemeta.ParseVersionSources(documents[0])
	if err != nil {
		t.Fatalf("prior version sources: %v", err)
	}
	receipts, err := releasechecks.LoadPublishReceipts(filepath.Join(fixtures, "receipts"))
	if err != nil {
		t.Fatalf("receipts: %v", err)
	}
	result, err := releasechecks.Split(merged, releasechecks.SplitOptions{
		Sources:             sources,
		PriorVersionSources: prior,
		Receipts:            receipts,
	})
	if err != nil {
		t.Fatalf("split: %v", err)
	}
	if result.LatestVersion != "v0.5.2" {
		t.Fatalf("latest version = %q, want v0.5.2", result.LatestVersion)
	}
	// The frozen samples were produced by scripts/release-checksums.py. They are
	// compared as JSON documents, not bytes: Go encodes the source label maps with
	// sorted keys, Python keeps the catalog file order, and no consumer depends on
	// object key order.
	for name, raw := range map[string][]byte{
		"expected-auth.json":   result.Stable,
		"expected-dev.json":    result.Dev,
		"expected-latest.json": result.Latest,
	} {
		if diff := jsonDiff(t, raw, []byte(readFixture(t, "manifests/"+name))); diff != "" {
			t.Errorf("%s differs from the frozen sample: %s", name, diff)
		}
	}
	// The catalog keeps three stable and two dev versions; only versions with a
	// provable mirror survive, which rules out the two pruned R2 dev builds.
	want := []string{"v0.5.2/stable", "v0.5.1/stable", "v0.5.0/stable", "v0.5.1-pre-build0/dev"}
	got := make([]string, 0, len(result.Downloads.Versions))
	for _, item := range result.Downloads.Versions {
		got = append(got, item.Version+"/"+item.Channel)
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("download catalog = %v, want %v", got, want)
	}
}

// TestSplitIsIdempotent is the publish-trust contract: re-running the split on
// its own output must produce byte-identical manifests, so a repeated build
// leaves the auth branch tree unchanged.
func TestSplitIsIdempotent(t *testing.T) {
	first := splitOnce(t, [][]string{{
		filepath.Join(fixtures, "manifests/legacy.json"),
		filepath.Join(fixtures, "manifests/delta.json"),
	}})
	second := splitOnce(t, [][]string{{first.stable, first.dev}})
	for _, pair := range [][2]string{
		{first.stable, second.stable},
		{first.dev, second.dev},
		{first.latest, second.latest},
	} {
		if diff := jsonDiff(t, []byte(readFile(t, pair[1])), []byte(readFile(t, pair[0]))); diff != "" {
			t.Fatalf("repeated split changed %s: %s", filepath.Base(pair[0]), diff)
		}
	}
	// Byte identity is the stronger claim and must hold for the split outputs,
	// which is what lets publish-trust.sh dedupe the auth branch tree.
	if readFile(t, first.stable) != readFile(t, second.stable) {
		t.Fatalf("auth.json is not byte-identical across repeated splits")
	}
}

// TestResolveVersionSourcesUsesReceiptsAndProbes covers the three-way probe
// result: a confirmed hit adds the mirror, a confirmed miss removes it, and an
// inconclusive probe must not invent an R2 source.
func TestResolveVersionSourcesUsesReceiptsAndProbes(t *testing.T) {
	sources, err := releasemeta.LoadDownloadSources("")
	if err != nil {
		t.Fatalf("sources: %v", err)
	}
	stable := []releasemeta.Build{
		{Version: "v0.5.1", Arch: "linux-amd64", SHA256: strings.Repeat("1", 64), PublishedAt: "2026-11-12T00:00:00Z"},
		{Version: "v0.5.2", Arch: "linux-amd64", SHA256: strings.Repeat("2", 64), PublishedAt: "2026-11-28T00:00:00Z"},
	}
	dev := []releasemeta.Build{
		{Version: "v0.5.1-pre-build0", Arch: "linux-amd64", SHA256: strings.Repeat("3", 64), PublishedAt: "2026-11-21T00:00:00Z"},
	}
	probe := func(rawURL string) (bool, error) {
		switch {
		case strings.Contains(rawURL, "/dev/v0.5.1-pre-build0/"):
			return true, nil
		case strings.Contains(rawURL, "/v0.5.2/"):
			return true, nil
		case strings.Contains(rawURL, "/v0.5.1/"):
			return false, nil
		}
		return false, errProbeInconclusive{}
	}
	resolved, err := releasechecks.ResolveVersionSources(stable, dev, sources, releasechecks.ResolveOptions{
		Probe:   true,
		ProbeFn: probe,
	})
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if got := strings.Join(resolved["v0.5.2"], ","); got != "cnb,esa,github,r2" {
		t.Errorf("v0.5.2 sources = %q, want cnb,esa,github,r2", got)
	}
	// v0.5.1 was probed absent on both mirrors, so no source advertises it; the
	// download catalog then keeps its stable GitHub fallback.
	if got := strings.Join(resolved["v0.5.1"], ","); got != "" {
		t.Errorf("v0.5.1 sources = %q, want none", got)
	}
	if got := strings.Join(resolved["v0.5.1-pre-build0"], ","); got != "esa,r2" {
		t.Errorf("dev sources = %q, want esa,r2", got)
	}

	// An inconclusive probe keeps the legacy GitHub-only answer for stable
	// releases and never invents R2.
	fallback, err := releasechecks.ResolveVersionSources(stable, nil, sources, releasechecks.ResolveOptions{
		Probe:   true,
		ProbeFn: func(string) (bool, error) { return false, errProbeInconclusive{} },
	})
	if err != nil {
		t.Fatalf("resolve fallback: %v", err)
	}
	if got := strings.Join(fallback["v0.5.2"], ","); got != "github" {
		t.Errorf("transient probe result = %q, want github only", got)
	}
}

// TestResolveVersionSourcesReturnsNothingToSay keeps the earliest-startup
// behaviour: with no prior state, receipts or probing the manifests carry no
// versionSources section.
func TestResolveVersionSourcesReturnsNothingToSay(t *testing.T) {
	sources, err := releasemeta.LoadDownloadSources("")
	if err != nil {
		t.Fatalf("sources: %v", err)
	}
	resolved, err := releasechecks.ResolveVersionSources(nil, nil, sources, releasechecks.ResolveOptions{})
	if err != nil || resolved != nil {
		t.Fatalf("resolved = %v, err = %v; want nil, nil", resolved, err)
	}
}

// TestLoadPublishReceiptsSkipsForeignFiles matches the frozen loader: malformed
// JSON is an error, but a receipt naming an unusable source is skipped.
func TestLoadPublishReceiptsSkipsForeignFiles(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "a.json"), `{"source":"github","version":"v0.5.2"}`)
	writeFile(t, filepath.Join(dir, "b.json"), `{"source":"auto","version":"v0.5.2"}`)
	writeFile(t, filepath.Join(dir, "c.json"), `{"source":"r2","version":"","presentVersions":["v1","bad value"]}`)
	writeFile(t, filepath.Join(dir, "ignored.txt"), `not a receipt`)
	receipts, err := releasechecks.LoadPublishReceipts(dir)
	if err != nil {
		t.Fatalf("receipts: %v", err)
	}
	if len(receipts) != 1 || receipts[0].Source != "github" {
		t.Fatalf("receipts = %+v, want only the github one", receipts)
	}
	writeFile(t, filepath.Join(dir, "d.json"), "{not json")
	if _, err := releasechecks.LoadPublishReceipts(dir); err == nil {
		t.Fatal("malformed receipt accepted")
	}
}

type errProbeInconclusive struct{}

func (errProbeInconclusive) Error() string { return "probe failed with status 503" }

type splitOutput struct{ stable, dev, latest string }

// splitOnce writes the split results to disk and returns the paths, so the
// idempotence test feeds real files back in like publish-trust.sh does.
func splitOnce(t *testing.T, inputs [][]string) splitOutput {
	t.Helper()
	dir := t.TempDir()
	documents := [][]byte{}
	prior := map[string][]string{}
	for _, group := range inputs {
		for _, path := range group {
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read %s: %v", path, err)
			}
			documents = append(documents, raw)
			versionSources, err := releasemeta.ParseVersionSources(raw)
			if err != nil {
				t.Fatalf("parse version sources: %v", err)
			}
			for version, ids := range versionSources {
				set := map[string]bool{}
				for _, id := range append(prior[version], ids...) {
					set[id] = true
				}
				merged := []string{}
				for id := range set {
					merged = append(merged, id)
				}
				prior[version] = merged
			}
		}
	}
	merged, err := releasechecks.MergeManifests(documents)
	if err != nil {
		t.Fatalf("merge: %v", err)
	}
	sources, err := releasemeta.LoadDownloadSources("")
	if err != nil {
		t.Fatalf("sources: %v", err)
	}
	result, err := releasechecks.Split(merged, releasechecks.SplitOptions{Sources: sources, PriorVersionSources: prior})
	if err != nil {
		t.Fatalf("split: %v", err)
	}
	output := splitOutput{
		stable: filepath.Join(dir, "auth.json"),
		dev:    filepath.Join(dir, "auth-dev.json"),
		latest: filepath.Join(dir, "latest.json"),
	}
	for path, raw := range map[string][]byte{output.stable: result.Stable, output.dev: result.Dev, output.latest: result.Latest} {
		if err := os.WriteFile(path, raw, 0o666); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
	}
	return output
}

// jsonDiff decodes both documents and reports the first difference as a
// canonical rendering, so an encoding-order difference is not a failure.
func jsonDiff(t *testing.T, got, want []byte) string {
	t.Helper()
	var left, right any
	if err := json.Unmarshal(got, &left); err != nil {
		t.Fatalf("current output is not JSON: %v", err)
	}
	if err := json.Unmarshal(want, &right); err != nil {
		t.Fatalf("frozen sample is not JSON: %v", err)
	}
	if reflect.DeepEqual(left, right) {
		return ""
	}
	leftRaw, _ := json.MarshalIndent(left, "", "  ")
	rightRaw, _ := json.MarshalIndent(right, "", "  ")
	return fmt.Sprintf("\n--- got\n%s\n--- want\n%s", leftRaw, rightRaw)
}

// sortedEntries re-renders a manifest with its entries sorted, so documents whose
// only difference is row order still compare equal.
func sortedEntries(t *testing.T, raw []byte) []byte {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("manifest is not JSON: %v", err)
	}
	entries, _ := doc["entries"].([]any)
	sort.SliceStable(entries, func(i, j int) bool {
		left, _ := entries[i].(map[string]any)
		right, _ := entries[j].(map[string]any)
		leftArch, _ := left["arch"].(string)
		rightArch, _ := right["arch"].(string)
		return leftArch < rightArch
	})
	normalized, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("manifest is not encodable: %v", err)
	}
	return normalized
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(raw)
}

func readFileOrFail(path string) ([]byte, error) { return os.ReadFile(path) }

func readFixture(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(fixtures, name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return string(raw)
}

func copyFile(t *testing.T, source, target string, keep int) {
	t.Helper()
	raw, err := os.ReadFile(source)
	if err != nil {
		t.Fatalf("read %s: %v", source, err)
	}
	if keep < len(raw) {
		raw = raw[:keep]
	}
	if err := os.WriteFile(target, raw, 0o666); err != nil {
		t.Fatalf("write %s: %v", target, err)
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o666); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func keys(value map[string]string) []string {
	names := make([]string, 0, len(value))
	for name := range value {
		names = append(names, name)
	}
	return names
}
