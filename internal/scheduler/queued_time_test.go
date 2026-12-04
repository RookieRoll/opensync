package scheduler

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

func TestQueuedRunExcludesWaitingTime(t *testing.T) {
	runner := &fakeRunner{block: make(chan struct{}), started: make(chan int64, 2)}
	f := newFixture(t, runner)
	f.registry.maxRuns = 1
	t.Cleanup(func() { f.registry.CancelAllRuns(ErrShuttingDown); waitForManualRuns(t, f.registry) })
	first := f.seedJob(t, nil)
	second := f.seedJob(t, func(v map[string]any) { v["srcPath"] = "/second/" })
	if _, err := f.registry.Start(context.Background(), first.ID); err != nil {
		t.Fatal(err)
	}
	<-runner.started
	outcome, err := f.registry.Start(context.Background(), second.ID)
	if err != nil {
		t.Fatal(err)
	}
	f.clock.Advance(10 * time.Minute)
	actualStart := f.clock.Now().Unix()
	close(runner.block)
	waitForManualRuns(t, f.registry)
	task, err := f.store.TaskByID(outcome.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	if task.RunTime == nil {
		t.Fatal("missing execution start time")
	}
	if *task.RunTime != actualStart {
		t.Fatalf("queued job runTime=%d; actual execution starts=%d; task=%+v", *task.RunTime, actualStart, task)
	}
	if task.TaskNum == nil {
		t.Fatal("missing task counters")
	}
	var counters map[string]any
	if err := json.Unmarshal([]byte(*task.TaskNum), &counters); err != nil {
		t.Fatal(err)
	}
	if counters["duration"] != float64(0) {
		t.Fatalf("execution duration includes waiting: %v", counters)
	}
}
func TestCancelledQueuedRunHasNoExecutionTime(t *testing.T) {
	runner := &fakeRunner{block: make(chan struct{}), started: make(chan int64, 2)}
	f := newFixture(t, runner)
	f.registry.maxRuns = 1
	t.Cleanup(func() { f.registry.CancelAllRuns(ErrShuttingDown); waitForManualRuns(t, f.registry) })
	first := f.seedJob(t, nil)
	second := f.seedJob(t, func(values map[string]any) { values["srcPath"] = "/queued/" })
	if _, err := f.registry.Start(context.Background(), first.ID); err != nil {
		t.Fatal(err)
	}
	<-runner.started
	outcome, err := f.registry.Start(context.Background(), second.ID)
	if err != nil {
		t.Fatal(err)
	}
	f.clock.Advance(10 * time.Minute)
	f.registry.Abort(second.ID)
	f.registry.Abort(first.ID)
	waitForManualRuns(t, f.registry)
	task, err := f.store.TaskByID(outcome.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	if task.RunTime != nil {
		t.Fatal("cancelled waiting task has an execution start time")
	}
	if task.TaskNum == nil {
		t.Fatal("missing counters")
	}
	var counters map[string]any
	if err := json.Unmarshal([]byte(*task.TaskNum), &counters); err != nil {
		t.Fatal(err)
	}
	if counters["duration"] != float64(0) {
		t.Fatalf("never-started task has execution duration: %v", counters)
	}
}
