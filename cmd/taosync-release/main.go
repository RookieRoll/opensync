// Command taosync-release is the release tooling: it hashes the published
// programs, splits the auth manifests, uploads to the R2 mirror and runs the
// transfer benchmark. Every subcommand replaces one frozen Python script and
// keeps its arguments, output and exit codes so the workflows keep working.
package main

import (
	"fmt"
	"os"
	"strings"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "dist":
		err = runDist(os.Args[2:])
	case "collect":
		err = runCollect(os.Args[2:])
	case "merge":
		err = runMerge(os.Args[2:])
	case "split":
		err = runSplit(os.Args[2:])
	case "r2":
		err = runR2(os.Args[2:])
	case "bench":
		err = runBench(os.Args[2:])
	case "-h", "--help", "help":
		usage()
		return
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n", os.Args[1])
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, strings.Join([]string{
		"usage: taosync-release <command> [arguments]",
		"",
		"  dist [directory] <version>                 print \"<sha256> <arch>\" per program",
		"  collect <directory> <version> <output>     write the CI delta manifest (APK included)",
		"  merge <previous|-> <addition> <output>     concatenate two manifests",
		"  split [--probe] [--sources f] [--receipts d] <stable> <dev> <latest> [input...]",
		"  r2 <directory> <version> [--receipt f]     upload to the R2 mirror and prune old releases",
		"  bench [--size-mib n] [--workers n] [--rate-mib-per-second r] [--rounds n]",
		"",
	}, "\n"))
}
