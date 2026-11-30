// Command taosync-testrun runs the repository's Go test packages the way the
// retired scripts/run-backend-tests.py ran the Python suites: one isolated temp
// working directory per unit, no empty green, no leftover files.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type options struct {
	packages multiFlag
	race     bool
	shuffle  string
}

type multiFlag []string

func (m *multiFlag) String() string { return strings.Join(*m, ",") }

func (m *multiFlag) Set(v string) error {
	for _, part := range strings.Split(v, ",") {
		if part = strings.TrimSpace(part); part != "" {
			*m = append(*m, part)
		}
	}
	return nil
}

// testEvent mirrors the subset of "go test -json" we use.
type testEvent struct {
	Action  string
	Package string
	Test    string
	Elapsed float64
	Output  string
}

type packageResult struct {
	pkg       string
	hasTests  bool
	tests     int
	executed  int
	skipped   int
	failed    int
	elapsed   time.Duration
	err       error
	leaked    []string
	output    []string
	anomalies []string
}

func main() {
	os.Exit(run())
}

func run() int {
	var opts options
	flag.Var(&opts.packages, "packages", "Go package pattern to test, repeatable or comma separated (default ./...)")
	flag.BoolVar(&opts.race, "race", false, "run with the Go race detector (needs cgo)")
	flag.StringVar(&opts.shuffle, "shuffle", "", "shuffle test order; 'on' or an integer seed")
	flag.StringVar(&opts.shuffle, "shuffle-seed", "", "alias of --shuffle (compatibility)")
	flag.Parse()

	// Positional arguments are package patterns, mirroring "go test". The retired
	// Python runner's suite names map onto the old test directories.
	for _, arg := range flag.Args() {
		switch arg {
		case "test", "tests":
			opts.packages = append(opts.packages, "./"+arg+"/...")
		default:
			opts.packages = append(opts.packages, arg)
		}
	}
	if len(opts.packages) == 0 {
		opts.packages = multiFlag{"./..."}
	}

	if opts.race {
		if err := probeRace(); err != nil {
			fmt.Fprintf(os.Stderr, "FAIL: --race is not usable on this machine: %v\n", err)
			fmt.Fprintln(os.Stderr, "Race detection needs cgo and a working C compiler; run without --race or install one.")
			return 2
		}
	}

	pkgs, err := listPackages(opts.packages)
	if err != nil {
		fmt.Fprintf(os.Stderr, "FAIL: cannot enumerate packages %v: %v\n", opts.packages, err)
		return 1
	}
	if len(pkgs) == 0 {
		fmt.Fprintf(os.Stderr, "FAIL: no Go packages matched %v\n", opts.packages)
		return 1
	}

	results := make([]*packageResult, 0, len(pkgs))
	for _, pkg := range pkgs {
		r := runPackage(pkg, opts)
		printPackage(r)
		results = append(results, r)
	}
	return summarize(results)
}

// packageInfo is the part of "go list -json" output this tool needs.
type packageInfo struct {
	ImportPath   string
	TestGoFiles  []string
	XTestGoFiles []string
}

func listPackages(patterns []string) ([]packageInfo, error) {
	args := append([]string{"list", "-json"}, patterns...)
	cmd := exec.Command("go", args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return nil, errors.New(msg)
	}
	var pkgs []packageInfo
	dec := json.NewDecoder(&stdout)
	for {
		var info packageInfo
		if err := dec.Decode(&info); err != nil {
			break
		}
		pkgs = append(pkgs, info)
	}
	return pkgs, nil
}

// probeRace builds and runs one real test with -race in a throwaway module, so
// a missing C compiler is reported up front instead of as a confusing package
// failure.
func probeRace() error {
	dir, err := os.MkdirTemp("", "taosync-race-probe-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	files := map[string]string{
		"go.mod":        "module raceprobe\n\ngo 1.21\n",
		"probe_test.go": "package raceprobe\n\nimport \"testing\"\n\nfunc TestProbe(t *testing.T) {}\n",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			return err
		}
	}
	cmd := exec.Command("go", "test", "-race", "-count=1", "./...")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOFLAGS=", "GOWORK=off")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return errors.New(firstLines(msg, 5))
	}
	return nil
}

func runPackage(info packageInfo, opts options) *packageResult {
	pkg := info.ImportPath
	r := &packageResult{pkg: pkg, hasTests: len(info.TestGoFiles)+len(info.XTestGoFiles) > 0}
	tmp, err := os.MkdirTemp("", "taosync-tests-")
	if err != nil {
		r.err = err
		r.anomalies = append(r.anomalies, "cannot create temp work dir: "+err.Error())
		return r
	}
	defer os.RemoveAll(tmp)

	args := []string{"test", "-json", "-count=1"}
	if opts.race {
		args = append(args, "-race")
	}
	if opts.shuffle != "" {
		args = append(args, "-shuffle="+opts.shuffle)
	}
	args = append(args, pkg)

	cmd := exec.Command("go", args...)
	cmd.Env = append(os.Environ(), "TMPDIR="+tmp, "TEMP="+tmp, "TMP="+tmp)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		r.err = err
		return r
	}
	start := time.Now()
	if err := cmd.Start(); err != nil {
		r.err = err
		return r
	}
	parseEvents(stdout, r)
	waitErr := cmd.Wait()
	r.elapsed = time.Since(start)

	if waitErr != nil {
		if _, ok := waitErr.(*exec.ExitError); !ok {
			r.err = waitErr
		} else if r.tests == 0 {
			// Build failure: no test ever ran.
			r.err = errors.New("package did not build or start")
		}
	}
	if tail := strings.TrimSpace(stderr.String()); tail != "" {
		r.output = append(r.output, strings.Split(tail, "\n")...)
	}

	leaked, walkErr := walkLeaks(tmp)
	if walkErr != nil {
		r.anomalies = append(r.anomalies, "cannot inspect temp work dir: "+walkErr.Error())
	}
	r.leaked = leaked

	// Packages without test files are not anomalies (nothing to run). A package
	// WITH test files that still ran nothing is the empty-green case this tool
	// exists to reject.
	if r.hasTests && r.tests == 0 && r.err == nil {
		r.anomalies = append(r.anomalies, "no tests ran (test files present but zero test functions executed)")
	}
	if r.tests > 0 && r.executed == 0 {
		r.anomalies = append(r.anomalies, fmt.Sprintf("no test executed (%d skipped, 0 passed or failed)", r.skipped))
	}
	if len(r.leaked) > 0 {
		r.anomalies = append(r.anomalies, "leaked files into the temp work dir: "+strings.Join(r.leaked, ", "))
	}
	return r
}

func parseEvents(stdout io.Reader, r *packageResult) {
	dec := json.NewDecoder(stdout)
	for {
		var ev testEvent
		if err := dec.Decode(&ev); err != nil {
			return
		}
		if ev.Test == "" || strings.Contains(ev.Test, "/") {
			// Package-level events, or subtests counted under their parent.
			if ev.Test == "" && (ev.Action == "pass" || ev.Action == "fail") && ev.Elapsed > 0 {
				r.elapsed = time.Duration(ev.Elapsed * float64(time.Second))
			}
			continue
		}
		switch ev.Action {
		case "run":
			r.tests++
		case "pass":
			r.executed++
		case "fail":
			r.executed++
			r.failed++
		case "skip":
			r.skipped++
		}
	}
}

func walkLeaks(root string) ([]string, error) {
	var leaked []string
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if path == root {
			return nil
		}
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return relErr
		}
		leaked = append(leaked, filepath.ToSlash(rel))
		if info.IsDir() {
			return filepath.SkipDir
		}
		return nil
	})
	sort.Strings(leaked)
	return leaked, err
}

func printPackage(r *packageResult) {
	status := "OK"
	if r.err != nil || len(r.anomalies) > 0 || r.failed > 0 {
		status = "FAIL"
	}
	note := ""
	if !r.hasTests {
		note = "  (no test files)"
	}
	fmt.Printf("%-4s %s  tests=%d executed=%d skipped=%d failed=%d %.2fs%s\n",
		status, r.pkg, r.tests, r.executed, r.skipped, r.failed, r.elapsed.Seconds(), note)
	if status == "OK" {
		return
	}
	if r.err != nil {
		fmt.Printf("     error: %v\n", r.err)
	}
	for _, a := range r.anomalies {
		fmt.Printf("     anomaly: %s\n", a)
	}
	if len(r.output) > 0 {
		fmt.Printf("     output:\n%s\n", indent(r.output, "       "))
	}
}

func summarize(results []*packageResult) int {
	var tests, executed, skipped, failed int
	var failedPkgs []string
	var anomalies []string
	var elapsed time.Duration
	for _, r := range results {
		tests += r.tests
		executed += r.executed
		skipped += r.skipped
		failed += r.failed
		elapsed += r.elapsed
		if r.failed > 0 || r.err != nil {
			failedPkgs = append(failedPkgs, r.pkg)
		}
		for _, a := range r.anomalies {
			anomalies = append(anomalies, r.pkg+": "+a)
		}
	}
	// Global zero check: the retired Python runner aborted with "No tests were
	// discovered." A run that exercised nothing must never be green.
	if tests == 0 {
		anomalies = append(anomalies, "no test functions discovered in any package")
	}
	fmt.Printf("\nsummary: packages=%d tests=%d executed=%d skipped=%d failed=%d elapsed=%.2fs\n",
		len(results), tests, executed, skipped, failed, elapsed.Seconds())
	if len(failedPkgs) == 0 && len(anomalies) == 0 {
		return 0
	}
	if len(failedPkgs) > 0 {
		fmt.Printf("failed packages: %s\n", strings.Join(failedPkgs, " "))
	}
	for _, a := range anomalies {
		fmt.Printf("anomaly: %s\n", a)
	}
	return 1
}

func indent(lines []string, prefix string) string {
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		out = append(out, prefix+line)
	}
	return strings.Join(out, "\n")
}

func firstLines(text string, n int) string {
	lines := strings.Split(text, "\n")
	if len(lines) > n {
		lines = lines[:n]
	}
	return strings.Join(lines, "\n")
}
