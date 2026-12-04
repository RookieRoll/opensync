package scheduler

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"opensync/internal/jobs"
	"opensync/internal/repository"
)

func TestRunAllQueuesJobsBeyondCapacity(t *testing.T) {
	runner := &fakeRunner{block: make(chan struct{}), started: make(chan int64, 3)}
	f := newFixture(t, runner)
	f.registry.maxRuns = 1
	var ids []int64
	for i := 0; i < 3; i++ {
		job := f.seedJob(t, func(values map[string]any) {
			values["srcPath"] = fmt.Sprintf("/src-%d/", i)
			values["dstPath"] = fmt.Sprintf("/dst-%d/", i)
		})
		ids = append(ids, job.ID)
	}
	t.Cleanup(func() {
		for _, id := range ids {
			f.registry.Abort(id)
		}
		waitForManualRuns(t, f.registry)
	})
	outcomes, err := jobs.New(f.store, f.registry).RunAll(context.Background(), nil)
	if err != nil || len(outcomes) != 3 {
		t.Fatalf("RunAll = %+v, %v", outcomes, err)
	}
	for i, outcome := range outcomes {
		want := int64(repository.TaskStatusWaiting)
		if i == 0 {
			want = repository.TaskStatusRunning
		}
		task, err := f.store.TaskByID(outcome.TaskID)
		if err != nil || task.Status != want {
			t.Fatalf("task %d = %+v, %v", i, task, err)
		}
	}
	if _, err := f.registry.Start(context.Background(), ids[1]); !errors.Is(err, ErrJobRunning) {
		t.Fatalf("queued job admitted twice: %v", err)
	}
	idle := make(chan bool, 1)
	waitCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	go func() { idle <- f.registry.WaitIdle(waitCtx) }()
	for i := 0; i < 3; i++ {
		select {
		case taskID := <-runner.started:
			task, err := f.store.TaskByID(taskID)
			if err != nil || task.Status != repository.TaskStatusRunning {
				t.Fatalf("started task = %+v, %v", task, err)
			}
		case <-waitCtx.Done():
			t.Fatal("queued job never started")
		}
		if runner.Calls() != i+1 {
			t.Fatal("global run limit was exceeded")
		}
		select {
		case runner.block <- struct{}{}:
		case <-waitCtx.Done():
			t.Fatal("runner did not release")
		}
	}
	if !<-idle {
		t.Fatal("WaitIdle missed the completion notification")
	}
	for _, outcome := range outcomes {
		task, err := f.store.TaskByID(outcome.TaskID)
		if err != nil || task.Status != repository.TaskStatusSuccess {
			t.Fatalf("completed task = %+v, %v", task, err)
		}
	}
}

func TestQueuedManualRunCanBeCancelled(t *testing.T) {
	for _, action := range []string{"abort", "disable", "delete", "shutdown"} {
		t.Run(action, func(t *testing.T) {
			runner := &fakeRunner{block: make(chan struct{}), started: make(chan int64, 2)}
			f := newFixture(t, runner)
			f.registry.maxRuns = 1
			first := f.seedJob(t, nil)
			second := f.seedJob(t, func(values map[string]any) { values["srcPath"] = "/queued/" })
			t.Cleanup(func() { f.registry.Abort(first.ID); f.registry.Abort(second.ID); waitForManualRuns(t, f.registry) })
			if _, err := f.registry.Start(context.Background(), first.ID); err != nil {
				t.Fatal(err)
			}
			select {
			case <-runner.started:
			case <-time.After(5 * time.Second):
				t.Fatal("first job did not start")
			}
			outcome, err := f.registry.Start(context.Background(), second.ID)
			if err != nil || outcome.Status != repository.TaskStatusWaiting {
				t.Fatalf("queued start = %+v, %v", outcome, err)
			}
			f.registry.mu.Lock()
			done := f.registry.running[second.ID].done
			f.registry.mu.Unlock()
			switch action {
			case "abort":
				f.registry.Abort(second.ID)
			case "disable":
				if err := f.registry.Pause(second.ID); err != nil {
					t.Fatal(err)
				}
			case "delete":
				f.registry.Unregister(second.ID)
			case "shutdown":
				f.registry.CancelAllRuns(ErrShuttingDown)
			}
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("queued cancellation did not finish")
			}
			if runner.Calls() != 1 {
				t.Fatal("cancelled queued job performed transfers")
			}
			task, err := f.store.TaskByID(outcome.TaskID)
			if action == "delete" {
				if !errors.Is(err, repository.ErrTaskNotFound) {
					t.Fatalf("deleted queued task remained: %v", err)
				}
			} else {
				want := int64(repository.TaskStatusManual)
				if action == "shutdown" {
					want = repository.TaskStatusAborted
				}
				if err != nil || task.Status != want {
					t.Fatalf("cancelled task = %+v, %v", task, err)
				}
			}
		})
	}
}

func waitForManualRuns(t *testing.T, registry *Registry) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for registry.ActiveRuns() != 0 {
		if time.Now().After(deadline) {
			t.Fatal("manual runs did not release their slots")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestManualStartReturnsBeforeTransferAndTracksAbort(t *testing.T) {
	runner := &fakeRunner{block: make(chan struct{}), started: make(chan int64, 1)}
	f := newFixture(t, runner)
	job := f.seedJob(t, nil)
	t.Cleanup(func() {
		f.registry.Abort(job.ID)
		waitForManualRuns(t, f.registry)
	})
	started := make(chan jobs.Outcome, 1)
	go func() {
		outcome, err := jobs.New(f.store, f.registry).RunJob(context.Background(), job.ID)
		if err != nil {
			t.Error(err)
		}
		started <- outcome
	}()
	var outcome jobs.Outcome
	select {
	case outcome = <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("manual start waited for the blocked transfer")
	}
	if outcome.TaskID == 0 || outcome.Status != repository.TaskStatusRunning {
		t.Fatalf("start result = %+v", outcome)
	}
	if taskID, ok := f.registry.RunningTaskID(job.ID); !ok || taskID != outcome.TaskID {
		t.Fatalf("run was not tracked before start returned: %d, %v", taskID, ok)
	}
	if _, err := f.registry.Start(context.Background(), job.ID); !errors.Is(err, ErrJobRunning) {
		t.Fatalf("duplicate start error = %v", err)
	}
	select {
	case <-runner.started:
	case <-time.After(5 * time.Second):
		t.Fatal("transfer did not begin")
	}
	if !f.registry.Abort(job.ID) {
		t.Fatal("new manual run could not be aborted")
	}
	waitForManualRuns(t, f.registry)
	task, err := f.store.TaskByID(outcome.TaskID)
	if err != nil || task.Status != repository.TaskStatusManual {
		t.Fatalf("aborted task = %+v, %v", task, err)
	}
}

func TestManualStartPersistenceFailureReleasesAdmission(t *testing.T) {
	f := newFixture(t, nil)
	job := f.seedJob(t, nil)
	if _, err := f.store.DB().Exec("CREATE TRIGGER reject_manual_task BEFORE INSERT ON job_task BEGIN SELECT RAISE(ABORT, 'task insert failed'); END"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.registry.Start(context.Background(), job.ID); err == nil {
		t.Fatal("task creation failure was not returned")
	}
	if f.registry.ActiveRuns() != 0 || f.runner.Calls() != 0 {
		t.Fatal("failed start retained a slot or began a transfer")
	}
}

func TestQueuedStartPersistenceFailures(t *testing.T) {
	for _, phase := range []string{"insert", "activate"} {
		t.Run(phase, func(t *testing.T) {
			runner := &fakeRunner{block: make(chan struct{}), started: make(chan int64, 2)}
			f := newFixture(t, runner)
			f.registry.maxRuns = 1
			first := f.seedJob(t, nil)
			second := f.seedJob(t, func(values map[string]any) { values["srcPath"] = "/queued/" })
			t.Cleanup(func() {
				f.registry.Abort(first.ID)
				f.registry.Abort(second.ID)
				waitForManualRuns(t, f.registry)
			})
			if _, err := f.registry.Start(context.Background(), first.ID); err != nil {
				t.Fatal(err)
			}
			select {
			case <-runner.started:
			case <-time.After(5 * time.Second):
				t.Fatal("first job did not start")
			}
			query := "CREATE TRIGGER reject_queued BEFORE INSERT ON job_task BEGIN SELECT RAISE(ABORT, 'insert failed'); END"
			if phase == "activate" {
				query = "CREATE TRIGGER reject_queued BEFORE UPDATE OF status ON job_task WHEN OLD.status = 0 AND NEW.status = 1 BEGIN SELECT RAISE(ABORT, 'activate failed'); END"
			}
			if _, err := f.store.DB().Exec(query); err != nil {
				t.Fatal(err)
			}
			outcome, err := f.registry.Start(context.Background(), second.ID)
			if phase == "insert" {
				if err == nil {
					t.Fatal("queued insertion failure was ignored")
				}
			} else if err != nil {
				t.Fatal(err)
			}
			f.registry.Abort(first.ID)
			waitForManualRuns(t, f.registry)
			if runner.Calls() != 1 {
				t.Fatal("failed queued start performed transfers")
			}
			if phase == "activate" {
				task, err := f.store.TaskByID(outcome.TaskID)
				if err != nil || task.Status != repository.TaskStatusFailed {
					t.Fatalf("failed queued task = %+v, %v", task, err)
				}
			}
			f.registry.mu.Lock()
			waiting := f.registry.waiting
			f.registry.mu.Unlock()
			if waiting != 0 {
				t.Fatalf("failed start retained %d queued reservations", waiting)
			}
		})
	}
}

func TestRunAllDoesNotWaitForEarlierTransfers(t *testing.T) {
	runner := &fakeRunner{block: make(chan struct{}), started: make(chan int64, 2)}
	f := newFixture(t, runner)
	first := f.seedJob(t, nil)
	second := f.seedJob(t, func(values map[string]any) {
		values["srcPath"] = "/src-two/"
		values["dstPath"] = "/dst-two/"
	})
	t.Cleanup(func() {
		f.registry.Abort(first.ID)
		f.registry.Abort(second.ID)
		waitForManualRuns(t, f.registry)
	})
	started := make(chan []jobs.Outcome, 1)
	go func() {
		outcomes, err := jobs.New(f.store, f.registry).RunAll(context.Background(), nil)
		if err != nil {
			t.Error(err)
		}
		started <- outcomes
	}()
	select {
	case outcomes := <-started:
		if len(outcomes) != 2 || outcomes[0].TaskID == 0 || outcomes[1].TaskID == 0 {
			t.Fatalf("started tasks = %+v", outcomes)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("run all waited for a blocked transfer")
	}
}
