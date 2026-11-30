package bench_test

import (
	"context"
	"encoding/json"
	"sort"
	"testing"
	"time"

	"taosync/internal/bench"
)

// TestRunReportsTheFrozenMetricShape pins the JSON document the comparison stage
// consumes: the same field names as scripts/benchmark-aliyun-transfer.py plus the
// median and peak-memory fields the design asks for.
func TestRunReportsTheFrozenMetricShape(t *testing.T) {
	metrics, err := bench.Run(context.Background(), bench.Options{SizeMiB: 1, Workers: 2, Rounds: 1}, "working-tree")
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	var document map[string]any
	if err := json.Unmarshal([]byte(metrics.JSON()), &document); err != nil {
		t.Fatalf("metrics are not JSON: %v", err)
	}
	for _, field := range []string{
		"version", "workers", "total_mib", "source_and_sink_rate_mib_s", "seconds",
		"mib_per_second", "first_byte_seconds", "hashes_verified",
		// Added by the Go benchmark.
		"rounds", "rounds_mib_per_second", "bytes_verified", "peak_memory_mib",
	} {
		if _, present := document[field]; !present {
			t.Errorf("metrics are missing %q", field)
		}
	}
	if metrics.TotalMiB != 2 || metrics.Workers != 2 || metrics.Rounds != 1 {
		t.Fatalf("metrics = %+v", metrics)
	}
	// Every transferred byte is counted, which is the byte-total check the design
	// requires of the comparison.
	wantBytes := int64(metrics.TotalMiB) << 20
	if metrics.BytesVerified != wantBytes {
		t.Fatalf("bytes_verified = %d, want %d", metrics.BytesVerified, wantBytes)
	}
	if !metrics.HashesVerified {
		t.Fatal("hashes_verified = false: the sink saw unexpected bytes")
	}
	if metrics.MiBPerSecond <= 0 || metrics.PeakMemoryMiB <= 0 {
		t.Fatalf("throughput = %v MiB/s, peak = %v MiB", metrics.MiBPerSecond, metrics.PeakMemoryMiB)
	}
}

// TestRunReturnsTheMedianOfFiveRounds is the "at least five rounds, report the
// median" rule: a single slow round must not decide the number.
func TestRunReturnsTheMedianOfFiveRounds(t *testing.T) {
	metrics, err := bench.Run(context.Background(), bench.Options{SizeMiB: 2, Workers: 2, Rounds: 5}, "working-tree")
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if len(metrics.RoundsMiBPerSecond) != 5 {
		t.Fatalf("rounds = %d, want 5", len(metrics.RoundsMiBPerSecond))
	}
	sorted := append([]float64(nil), metrics.RoundsMiBPerSecond...)
	sort.Float64s(sorted)
	// The reported number is the median of the per-round throughputs, computed
	// from the unrounded rates (so it can differ from the rounded list by a cent).
	median := sorted[len(sorted)/2]
	if metrics.MiBPerSecond < sorted[0]-0.05 || metrics.MiBPerSecond > sorted[len(sorted)-1]+0.05 {
		t.Fatalf("mib_per_second = %v is outside the measured rounds %v", metrics.MiBPerSecond, sorted)
	}
	if metrics.MiBPerSecond != median {
		t.Fatalf("mib_per_second = %v, want the median %v", metrics.MiBPerSecond, median)
	}
}

// TestRunAppliesTheRateLimit proves the limit is real rather than decorative: a
// 1 MiB/s limit on 1 MiB costs about a second.
func TestRunAppliesTheRateLimit(t *testing.T) {
	started := time.Now()
	metrics, err := bench.Run(context.Background(),
		bench.Options{SizeMiB: 1, Workers: 1, RateMiB: 1, Rounds: 1}, "working-tree")
	elapsed := time.Since(started)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	// The source and the sink each take turns sleeping, so one round of 1 MiB at
	// 1 MiB/s costs roughly two seconds.
	if elapsed < 900*time.Millisecond {
		t.Fatalf("rate-limited run finished in %v, too fast for 1 MiB/s", elapsed)
	}
	if metrics.SourceAndSinkRateMiB != 1 {
		t.Fatalf("rate = %v", metrics.SourceAndSinkRateMiB)
	}
}

// TestRunStopsWhenCancelled keeps the benchmark usable in a supervised run.
func TestRunStopsWhenCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	started := time.Now()
	if _, err := bench.Run(ctx, bench.Options{SizeMiB: 64, Workers: 5, Rounds: 1}, "working-tree"); err == nil {
		t.Fatal("cancelled benchmark reported success")
	}
	if time.Since(started) > 10*time.Second {
		t.Fatalf("cancellation took %v", time.Since(started))
	}
}

// TestRunRejectsInvalidParameters matches the frozen argument checks.
func TestRunRejectsInvalidParameters(t *testing.T) {
	cases := []bench.Options{
		{SizeMiB: 0, Workers: 1, Rounds: 1},
		{SizeMiB: 1, Workers: 0, Rounds: 1},
		{SizeMiB: 1, Workers: 101, Rounds: 1},
		{SizeMiB: 1, Workers: 1, RateMiB: -1, Rounds: 1},
		{SizeMiB: 1, Workers: 1, Rounds: 0},
	}
	for _, options := range cases {
		if _, err := bench.Run(context.Background(), options, "working-tree"); err == nil {
			t.Errorf("accepted %+v", options)
		}
	}
}
