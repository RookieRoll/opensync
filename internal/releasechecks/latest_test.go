package releasechecks_test

import (
	"encoding/json"
	"strings"
	"testing"

	"taosync/internal/releasechecks"
	"taosync/internal/trustmanifest"
)

// latestFromArchives reproduces what "taosync-release split" writes into
// latest.json when the CI delta was collected from archives that really exist:
// the rows come from the digests of the extracted programs, so this is the
// document a client updater is entitled to trust.
func latestFromArchives(t *testing.T) ([]trustmanifest.Build, []byte, trustmanifest.DownloadsCatalog) {
	t.Helper()
	built, err := releasechecks.Manifest(fixtures+"/dist", "v0.5.2", "2026-11-28T00:00:00Z", false)
	if err != nil {
		t.Fatalf("manifest: %v", err)
	}
	if len(built) == 0 {
		t.Fatal("no archives were hashed")
	}
	delta, err := trustmanifest.EncodeManifest(built, trustmanifest.EncodeOptions{})
	if err != nil {
		t.Fatalf("encode delta: %v", err)
	}
	legacy, err := readFileOrFail(fixtures + "/manifests/legacy.json")
	if err != nil {
		t.Fatalf("read legacy: %v", err)
	}
	merged, err := releasechecks.MergeManifests([][]byte{legacy, delta})
	if err != nil {
		t.Fatalf("merge: %v", err)
	}
	sources, err := trustmanifest.LoadDownloadSources("")
	if err != nil {
		t.Fatalf("sources: %v", err)
	}
	result, err := releasechecks.Split(merged, releasechecks.SplitOptions{Sources: sources})
	if err != nil {
		t.Fatalf("split: %v", err)
	}
	return built, result.Latest, result.Downloads
}

// tamperedLatest rewrites one field of a latest.json row, the way a broken or
// hostile release step would.
func tamperedLatest(t *testing.T, raw []byte, field, value string) []byte {
	t.Helper()
	var document map[string]any
	if err := json.Unmarshal(raw, &document); err != nil {
		t.Fatalf("latest.json is not JSON: %v", err)
	}
	entries, _ := document["entries"].([]any)
	target, _ := entries[0].(map[string]any)
	target[field] = value
	rewritten, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		t.Fatalf("re-encode: %v", err)
	}
	return append(rewritten, '\n')
}

// TestLatestManifestIntegrity is the check the client updater actually depends on:
// latest.json must carry the exact version/arch/sha256 rows of the archives that
// were built, and any change to a row must be rejected rather than accepted.
func TestLatestManifestIntegrity(t *testing.T) {
	built, raw, downloads := latestFromArchives(t)
	version, rows, catalog, err := trustmanifest.ParseLatestDetails(raw)
	if err != nil {
		t.Fatalf("parse latest: %v", err)
	}
	if version != "v0.5.2" {
		t.Fatalf("latest version = %q, want v0.5.2", version)
	}
	// The genuine document must pass, otherwise the tamper cases below prove
	// nothing: they would be rejected for the wrong reason.
	if err := releasechecks.VerifyRows("latest.json", rows, built); err != nil {
		t.Fatalf("genuine latest.json rejected: %v", err)
	}
	if catalog == nil || len(catalog.Versions) != len(downloads.Versions) {
		t.Fatalf("latest catalog = %+v", catalog)
	}
	if len(rows) != len(built) {
		t.Fatalf("latest.json has %d rows, the archives produced %d", len(rows), len(built))
	}

	cases := []struct {
		name    string
		payload []byte
	}{
		// A wrong architecture makes the client look for an asset that is not there.
		{"wrong arch", tamperedLatest(t, raw, "arch", "linux-amd64-wrong")},
		// A wrong digest is the dangerous one: it would make a good binary look
		// corrupted, or let a different binary pass.
		{"wrong sha256", tamperedLatest(t, raw, "sha256", strings.Repeat("9", 64))},
		// A truncated digest is refused outright rather than compared loosely.
		{"short sha256", tamperedLatest(t, raw, "sha256", "5555")},
		// A missing row means the platform silently gets no update, or an older
		// version masquerading as the latest one.
		{"missing row", dropFirstEntry(t, raw)},
		// A row for another version cannot hide inside a latest.json naming v0.5.2.
		{"wrong version row", tamperedLatest(t, raw, "version", "v0.5.1")},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			_, tamperedRows, _, err := trustmanifest.ParseLatestDetails(testCase.payload)
			if err != nil {
				// Rejected by the parser itself (bad label, short digest): also a
				// rejection, and the stronger one.
				return
			}
			if err := releasechecks.VerifyRows("latest.json", tamperedRows, built); err == nil {
				t.Fatalf("tampered latest.json was accepted")
			}
		})
	}
}

// dropFirstEntry removes one entry row instead of editing it.
func dropFirstEntry(t *testing.T, raw []byte) []byte {
	t.Helper()
	var document map[string]any
	if err := json.Unmarshal(raw, &document); err != nil {
		t.Fatalf("latest.json is not JSON: %v", err)
	}
	entries, _ := document["entries"].([]any)
	if len(entries) < 2 {
		t.Fatalf("latest.json has %d entries; the fixture needs at least 2", len(entries))
	}
	document["entries"] = entries[1:]
	rewritten, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		t.Fatalf("re-encode: %v", err)
	}
	return append(rewritten, '\n')
}
