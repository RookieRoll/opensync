package releasechecks

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"taosync/internal/objstore"
	"taosync/internal/trustmanifest"
)

// Retention and layout constants of the R2 mirror, unchanged from the frozen
// publish-r2.py: the bucket keeps the three newest stable and two newest dev
// releases under one base prefix.
const (
	BasePrefix   = "taosync-release"
	KeepStable   = 3
	KeepDev      = 2
	CacheControl = "public, max-age=3600"
)

// ClassifyVersion splits a release version into its channel, refusing anything
// that could escape the release prefix.
func ClassifyVersion(version string) (string, error) {
	if !trustmanifest.IsLabel(version) || strings.EqualFold(version, "dev") ||
		strings.Contains(version, "..") {
		return "", fmt.Errorf("invalid release version: %q", version)
	}
	if trustmanifest.IsStableVersion(version) {
		return "stable", nil
	}
	return "dev", nil
}

// TargetPrefix is the object prefix a version publishes under.
func TargetPrefix(version, base string) (string, error) {
	channel, err := ClassifyVersion(version)
	if err != nil {
		return "", err
	}
	base = strings.Trim(base, "/")
	if channel == "stable" {
		return base + "/" + version + "/", nil
	}
	return base + "/dev/" + version + "/", nil
}

// RetentionState is the pruning decision for one listing: which version
// prefixes to delete and which versions the bucket now provably holds.
type RetentionState struct {
	Pruned          []string
	PresentVersions []string
}

// SelectRetention chooses what to prune from a listing of object keys, keeping
// the current version no matter what the listing says.
func SelectRetention(objects []objstore.Object, currentVersion string, keepStable, keepDev int, base string) RetentionState {
	base = strings.Trim(base, "/")
	root := base + "/"
	stableStamps := map[string]string{}
	devStamps := map[string]string{}
	for _, item := range objects {
		if !strings.HasPrefix(item.Key, root) {
			continue
		}
		parts := strings.Split(strings.TrimPrefix(item.Key, root), "/")
		switch {
		case parts[0] == "dev":
			if len(parts) >= 3 && parts[1] != "" {
				if existing, ok := devStamps[parts[1]]; !ok || item.LastModified > existing {
					devStamps[parts[1]] = item.LastModified
				}
			}
		case len(parts) >= 2 && parts[0] != "" && trustmanifest.IsStableVersion(parts[0]):
			if existing, ok := stableStamps[parts[0]]; !ok || item.LastModified > existing {
				stableStamps[parts[0]] = item.LastModified
			}
		}
	}
	if currentVersion != "" {
		if trustmanifest.IsStableVersion(currentVersion) {
			if _, ok := stableStamps[currentVersion]; !ok {
				stableStamps[currentVersion] = ""
			}
		} else if _, ok := devStamps[currentVersion]; !ok {
			devStamps[currentVersion] = ""
		}
	}
	stableOrder := make([]string, 0, len(stableStamps))
	for version := range stableStamps {
		stableOrder = append(stableOrder, version)
	}
	sort.SliceStable(stableOrder, func(i, j int) bool {
		left, right := stableStamps[stableOrder[i]], stableStamps[stableOrder[j]]
		if result := trustmanifest.StableVersionKey(stableOrder[i]).Compare(trustmanifest.StableVersionKey(stableOrder[j])); result != 0 {
			return result > 0
		}
		if left != right {
			return left > right
		}
		return stableOrder[i] > stableOrder[j]
	})
	devOrder := make([]string, 0, len(devStamps))
	for version := range devStamps {
		devOrder = append(devOrder, version)
	}
	sort.SliceStable(devOrder, func(i, j int) bool {
		left, right := devOrder[i], devOrder[j]
		// The version being published wins ties so a fresh dev build is never
		// pruned by an older one sharing its timestamp.
		if currentVersion != "" && !trustmanifest.IsStableVersion(currentVersion) {
			if (left == currentVersion) != (right == currentVersion) {
				return left == currentVersion
			}
		}
		if devStamps[left] != devStamps[right] {
			return devStamps[left] > devStamps[right]
		}
		if result := trustmanifest.NaturalVersionKey(left).Compare(trustmanifest.NaturalVersionKey(right)); result != 0 {
			return result > 0
		}
		return left > right
	})
	keptStable := firstVersions(stableOrder, keepStable)
	keptDev := firstVersions(devOrder, keepDev)
	pruned := []string{}
	for _, version := range stableOrder[min(keepStable, len(stableOrder)):] {
		if version == currentVersion {
			// The version being published is never deleted, even when older
			// releases already fill the window (the frozen script could prune it).
			continue
		}
		pruned = append(pruned, base+"/"+version+"/")
	}
	for _, version := range devOrder[min(keepDev, len(devOrder)):] {
		if version == currentVersion {
			continue
		}
		pruned = append(pruned, base+"/dev/"+version+"/")
	}
	// The receipt must describe reality: the version being published survived,
	// whether or not it fits inside the retention window.
	present := append(keptStable, keptDev...)
	if currentVersion != "" && !containsName(present, currentVersion) {
		present = append([]string{currentVersion}, present...)
	}
	return RetentionState{Pruned: pruned, PresentVersions: present}
}

func firstVersions(values []string, limit int) []string {
	if len(values) <= limit {
		return values
	}
	return values[:limit]
}

// PublishOptions describe one R2 publish run.
type PublishOptions struct {
	DistDir     string
	Version     string
	Client      *objstore.Client
	BasePrefix  string
	KeepStable  int
	KeepDev     int
	ReceiptPath string
	// Out receives the human-readable progress lines the frozen script printed.
	Out io.Writer
}

// PublishResult reports what was uploaded, deleted and recorded.
type PublishResult struct {
	Prefix          string
	Uploaded        []string
	Pruned          []string
	PresentVersions []string
}

// Publish mirrors the dist directory to the version prefix, prunes old releases
// outside the retention window and writes the publish receipt.
func Publish(ctx context.Context, options PublishOptions) (PublishResult, error) {
	files, err := os.ReadDir(options.DistDir)
	if err != nil || len(files) == 0 {
		return PublishResult{}, fmt.Errorf("no release files found in %s", options.DistDir)
	}
	prefix, err := TargetPrefix(options.Version, options.BasePrefix)
	if err != nil {
		return PublishResult{}, err
	}
	names := make([]string, 0, len(files))
	for _, entry := range files {
		if !entry.IsDir() {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)
	result := PublishResult{Prefix: prefix}
	if options.Out != nil {
		fmt.Fprintf(options.Out, "Uploading %s -> s3://%s/%s\n", options.DistDir, options.Client.Bucket, prefix)
	}
	for _, name := range names {
		path := filepath.Join(options.DistDir, name)
		file, err := os.Open(path)
		if err != nil {
			return result, err
		}
		info, statErr := file.Stat()
		if statErr != nil {
			file.Close()
			return result, statErr
		}
		uploadErr := options.Client.PutObject(ctx, prefix+name, file, info.Size(), CacheControl)
		file.Close()
		if uploadErr != nil {
			return result, uploadErr
		}
		result.Uploaded = append(result.Uploaded, name)
	}
	// Mirror semantics: keys under the version prefix that no longer exist
	// locally are removed, exactly like "aws s3 sync --delete".
	existing, err := options.Client.ListObjects(ctx, prefix)
	if err != nil {
		return result, err
	}
	stale := []string{}
	for _, object := range existing {
		if !containsName(names, strings.TrimPrefix(object.Key, prefix)) {
			stale = append(stale, object.Key)
		}
	}
	if err := options.Client.DeleteObjects(ctx, stale); err != nil {
		return result, err
	}
	base := strings.Trim(options.BasePrefix, "/")
	objects, err := options.Client.ListObjects(ctx, base+"/")
	if err != nil {
		return result, err
	}
	state := SelectRetention(objects, options.Version, options.KeepStable, options.KeepDev, options.BasePrefix)
	for _, oldPrefix := range state.Pruned {
		if options.Out != nil {
			fmt.Fprintf(options.Out, "Pruning old R2 release prefix: s3://%s/%s\n", options.Client.Bucket, oldPrefix)
		}
		if err := options.Client.DeletePrefix(ctx, oldPrefix); err != nil {
			return result, err
		}
	}
	result.Pruned = state.Pruned
	result.PresentVersions = state.PresentVersions
	if options.ReceiptPath != "" {
		if err := WriteReceipt(options.ReceiptPath, "r2", options.Version, state.PresentVersions); err != nil {
			return result, err
		}
	}
	return result, nil
}

func containsName(names []string, candidate string) bool {
	for _, name := range names {
		if name == candidate {
			return true
		}
	}
	return false
}
