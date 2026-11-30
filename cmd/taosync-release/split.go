package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"taosync/internal/releasechecks"
	"taosync/internal/trustmanifest"
)

// splitArgs mirrors the frozen argument parser: --probe, --sources and
// --receipts may appear anywhere, everything else is positional.
type splitArgs struct {
	probe      bool
	sources    string
	receipts   string
	positional []string
}

func parseSplitArgs(args []string) splitArgs {
	parsed := splitArgs{}
	for index := 0; index < len(args); index++ {
		switch {
		case args[index] == "--probe":
			parsed.probe = true
		case args[index] == "--sources" && index+1 < len(args):
			parsed.sources = args[index+1]
			index++
		case args[index] == "--receipts" && index+1 < len(args):
			parsed.receipts = args[index+1]
			index++
		default:
			parsed.positional = append(parsed.positional, args[index])
		}
	}
	return parsed
}

// runSplit is the command publish-trust.sh runs: three manifests out of the union
// of every input manifest, recording the mirrors each version really holds.
func runSplit(args []string) error {
	parsed := parseSplitArgs(args)
	if len(parsed.positional) < 3 {
		return fmt.Errorf("usage: taosync-release split [--probe] [--sources f] [--receipts d] <stable> <dev> <latest> [input...]")
	}
	stablePath, devPath, latestPath := parsed.positional[0], parsed.positional[1], parsed.positional[2]
	inputs := parsed.positional[3:]

	sources, err := trustmanifest.LoadDownloadSources(parsed.sources)
	if err != nil {
		return err
	}
	prior := map[string]map[string]bool{}
	documents := [][]byte{}
	for _, path := range inputs {
		if path == "-" {
			continue
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		documents = append(documents, raw)
		// Prior version sources accumulate across inputs, unioned per version.
		versionSources, err := trustmanifest.ParseVersionSources(raw)
		if err != nil {
			return err
		}
		for version, ids := range versionSources {
			if prior[version] == nil {
				prior[version] = map[string]bool{}
			}
			for _, id := range ids {
				prior[version][id] = true
			}
		}
	}
	merged, err := releasechecks.MergeManifests(documents)
	if err != nil {
		return err
	}
	priorSources := map[string][]string{}
	for version, set := range prior {
		ids := make([]string, 0, len(set))
		for id := range set {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		priorSources[version] = ids
	}
	receipts, err := releasechecks.LoadPublishReceipts(parsed.receipts)
	if err != nil {
		return err
	}
	result, err := releasechecks.Split(merged, releasechecks.SplitOptions{
		Sources:             sources,
		PriorVersionSources: priorSources,
		Receipts:            receipts,
		Probe:               parsed.probe,
	})
	if err != nil {
		return err
	}
	outputs := []struct {
		path string
		raw  []byte
	}{
		{stablePath, result.Stable},
		{devPath, result.Dev},
		{latestPath, result.Latest},
	}
	for _, output := range outputs {
		if directory := filepath.Dir(output.path); directory != "." {
			if err := os.MkdirAll(directory, 0o777); err != nil {
				return err
			}
		}
		if err := os.WriteFile(output.path, output.raw, 0o666); err != nil {
			return err
		}
	}
	return nil
}
