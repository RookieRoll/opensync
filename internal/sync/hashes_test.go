package sync

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"taosync/internal/engine"
	"taosync/internal/openlist"
)

// TestHashesOnlyTrustWholeFileDigests covers the normalisation rule: only labelled
// digests of the right length are comparable, and a disagreement only counts on a
// shared algorithm.
func TestHashesOnlyTrustWholeFileDigests(t *testing.T) {
	sha1 := strings.Repeat("a", 40)
	valid := normalizeHashes(map[string]string{"SHA-1": sha1, "md5": "zz", "sha256": strings.Repeat("f", 64)})
	if len(valid) != 2 || valid["sha1"] != sha1 || valid["sha256"] == "" {
		t.Fatalf("normalized = %v", valid)
	}
	if hashesDiffer(map[string]string{"sha1": sha1}, map[string]string{"sha1": strings.Repeat("b", 40)}) != true {
		t.Fatal("a shared algorithm with a different digest means different content")
	}
	if hashesDiffer(map[string]string{"md5": strings.Repeat("a", 32)}, map[string]string{"sha1": sha1}) {
		t.Fatal("two different algorithms are not comparable")
	}
	if !compareHashesDiffer(map[string]string{"sha1": sha1}, map[string]string{"sha1": strings.Repeat("b", 40)}, false) == false {
		t.Fatal("an untrusted digest must never decide the copy")
	}
	if !compareHashesDiffer(map[string]string{"sha1": sha1}, map[string]string{"sha1": strings.Repeat("b", 40)}, true) {
		t.Fatal("a trusted digest disagreement must decide the copy")
	}
}

// externalEngine stands in for an OpenList instance: it reports whatever digests
// its backend produced and does not expose the built-in mount resolver.
type externalEngine struct {
	engine.Client
	sourceHash string
	targetHash string
}

func (e *externalEngine) FileListDetail(ctx context.Context, value string, useCache int, scanInterval time.Duration,
	spec openlist.Matcher, rootPath string) (map[string]openlist.Detail, error) {
	details, err := e.Client.FileListDetail(ctx, value, useCache, scanInterval, spec, rootPath)
	if err != nil {
		return nil, err
	}
	hash := e.targetHash
	if strings.HasPrefix(value, "/src") {
		hash = e.sourceHash
	}
	out := make(map[string]openlist.Detail, len(details))
	for key, detail := range details {
		if !detail.IsDir && hash != "" {
			detail.ContentHashes = map[string]string{"sha1": hash}
		}
		out[key] = detail
	}
	return out, nil
}

// TestUntrustedEngineHashesDoNotForceCopy is the architecture rule: digests from an
// external OpenList engine may feed source change detection, but they are never the
// same-algorithm certificate that decides a copy. Two files of equal size are
// therefore left alone even though the remote digests disagree.
func TestUntrustedEngineHashesDoNotForceCopy(t *testing.T) {
	source := t.TempDir()
	target := t.TempDir()
	writeFile(t, filepath.Join(source, "same.txt"), "abcd")
	writeFile(t, filepath.Join(target, "same.txt"), "abcd")
	built := newEngine(t, localMount(t, 1, "src", source), localMount(t, 2, "dst", target))
	external := &externalEngine{Client: built, sourceHash: strings.Repeat("a", 40), targetHash: strings.Repeat("b", 40)}
	runner, _ := testRunner(t, external, Job{ID: 7, SrcPath: "/src", DstPaths: []string{"/dst"}, Method: MethodFullSync})
	result, err := runner.Run(context.Background(), 50)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if copies := copiesOf(result.Items); copies != 0 {
		t.Fatalf("untrusted digests must not force a copy, copied %d: %v", copies, describe(result.Items))
	}
}

// TestTrustedHashesForceCopy is the other half: with the built-in engine, a shared
// algorithm that disagrees is enough to copy even when the sizes match.
func TestTrustedHashesForceCopy(t *testing.T) {
	source := t.TempDir()
	target := t.TempDir()
	writeFile(t, filepath.Join(source, "same.txt"), "abcd")
	writeFile(t, filepath.Join(target, "same.txt"), "abcd")
	built := newEngine(t, localMount(t, 1, "src", source), localMount(t, 2, "dst", target))
	injector := &hashInjector{spy: &spy{Client: built}, sourceHash: strings.Repeat("a", 40), targetHash: strings.Repeat("b", 40)}
	runner, _ := testRunner(t, injector, Job{ID: 8, SrcPath: "/src", DstPaths: []string{"/dst"}, Method: MethodFullSync})
	result, err := runner.Run(context.Background(), 51)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if copies := copiesOf(result.Items); copies != 1 {
		t.Fatalf("a trusted digest disagreement must copy, copied %d: %v", copies, describe(result.Items))
	}
}

// hashInjector keeps the built-in mount resolver (so its digests are trusted) and
// adds whole-file digests to every listing.
type hashInjector struct {
	*spy
	sourceHash string
	targetHash string
}

func (h *hashInjector) FileListDetail(ctx context.Context, value string, useCache int, scanInterval time.Duration,
	spec openlist.Matcher, rootPath string) (map[string]openlist.Detail, error) {
	details, err := h.spy.FileListDetail(ctx, value, useCache, scanInterval, spec, rootPath)
	if err != nil {
		return nil, err
	}
	hash := h.targetHash
	if strings.HasPrefix(value, "/src") {
		hash = h.sourceHash
	}
	out := make(map[string]openlist.Detail, len(details))
	for key, detail := range details {
		if !detail.IsDir && hash != "" {
			detail.ContentHashes = map[string]string{"sha1": hash}
		}
		out[key] = detail
	}
	return out, nil
}
