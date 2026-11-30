package main

import (
	"fmt"
	"os"
	"time"

	"taosync/internal/releasechecks"
	"taosync/internal/trustmanifest"
)

// utcStamp is the first-publication stamp collect records.
func utcStamp() string { return time.Now().UTC().Format("2006-01-02T15:04:05Z") }

// runDist prints "<sha256> <arch>" for every release archive in directory. It is
// the diagnostic form of the frozen script's hash mode and stays line-oriented so
// it can be diffed against a Python baseline.
func runDist(args []string) error {
	// The create-release job runs above the repository root where the artifacts
	// were downloaded into ./dist, so the directory defaults to "dist" and the
	// two-argument form stays available for other callers.
	directory, version := "dist", ""
	switch len(args) {
	case 1:
		version = args[0]
	case 2:
		directory, version = args[0], args[1]
	default:
		return fmt.Errorf("usage: taosync-release dist [directory] <version>")
	}
	rows, err := releasechecks.Manifest(directory, version, "", false)
	if err != nil {
		return err
	}
	for _, row := range rows {
		fmt.Printf("%s %s\n", row.SHA256, row.Arch)
	}
	return nil
}

// runCollect writes the CI delta manifest publish-auth feeds to the trust split.
func runCollect(args []string) error {
	if len(args) != 3 {
		return fmt.Errorf("usage: taosync-release collect <directory> <version> <output>")
	}
	rows, err := releasechecks.Manifest(args[0], args[1], utcStamp(), true)
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		// No archive matched: the workflow checks for the file, so leaving it
		// absent is the contract, not an error.
		return nil
	}
	raw, err := trustmanifest.EncodeManifest(rows, trustmanifest.EncodeOptions{})
	if err != nil {
		return err
	}
	return os.WriteFile(args[2], raw, 0o666)
}

// runMerge concatenates two manifests, keeping the older stamp when a row
// repeats, and unifies duplicate rows the way encode_manifest does.
func runMerge(args []string) error {
	if len(args) != 3 {
		return fmt.Errorf("usage: taosync-release merge <previous|-> <addition> <output>")
	}
	documents, err := releasechecks.ReadManifests([]string{args[0], args[1]})
	if err != nil {
		return err
	}
	rows, err := releasechecks.MergeManifests(documents)
	if err != nil {
		return err
	}
	raw, err := trustmanifest.EncodeManifest(rows, trustmanifest.EncodeOptions{})
	if err != nil {
		return err
	}
	return os.WriteFile(args[2], raw, 0o666)
}
