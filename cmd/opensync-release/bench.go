package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"opensync/internal/bench"
)

// runBench is the transfer benchmark: local pipe to HTTP, no credentials.
func runBench(args []string) error {
	flags := flag.NewFlagSet("bench", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	sizeMiB := flags.Int("size-mib", 64, "size of each transferred file in MiB")
	workers := flags.Int("workers", 5, "concurrent transfers")
	rate := flags.Float64("rate-mib-per-second", 0, "source and sink rate limit in MiB/s (0 = unlimited)")
	rounds := flags.Int("rounds", 5, "rounds to run; the median is reported")
	version := flags.String("version", "working-tree", "label recorded in the metrics")
	if err := flags.Parse(args); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	metrics, err := bench.Run(ctx, bench.Options{
		SizeMiB: *sizeMiB,
		Workers: *workers,
		RateMiB: *rate,
		Rounds:  *rounds,
	}, *version)
	if err != nil {
		return err
	}
	fmt.Println(metrics.JSON())
	return nil
}
