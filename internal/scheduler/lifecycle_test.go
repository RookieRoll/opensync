package scheduler

import (
	"context"
	"errors"
	"testing"
	"time"

	"opensync/internal/jobs"
	"opensync/internal/repository"
)

func TestEditRunningJobLeavesStoredConfigurationUnchanged(t *testing.T) {
	f := newFixture(t, nil)
	job := f.seedJob(t, nil)
	if admission, _ := f.registry.Admit(job.ID); admission != Admitted {
		t.Fatal("could not reserve job")
	}
	defer f.registry.Release(job.ID)
	input := job.JobMap()
	input["srcPath"] = "/changed/"
	input["remark"] = "changed"
	_, err := jobs.New(f.store, f.registry).EditJob(input)
	if !errors.Is(err, ErrJobRunning) {
		t.Fatalf("edit error = %v", err)
	}
	stored, err := f.store.JobByID(job.ID)
	if err != nil || stored.SrcPath != job.SrcPath || *stored.Remark != *job.Remark {
		t.Fatalf("rejected edit changed stored job: %+v, %v", stored, err)
	}
}

func TestEditPersistenceFailureKeepsSchedule(t *testing.T) {
	f := newFixture(t, nil)
	job := f.seedJob(t, nil)
	if _, err := f.store.DB().Exec("CREATE TRIGGER reject_job_edit BEFORE UPDATE ON job BEGIN SELECT RAISE(ABORT, 'write failed'); END"); err != nil {
		t.Fatal(err)
	}
	input := job.JobMap()
	input["interval"] = int64(5)
	if _, err := jobs.New(f.store, f.registry).EditJob(input); err == nil {
		t.Fatal("expected persistence failure")
	}
	status, _ := f.registry.Status(job.ID)
	if *status.Snapshot().Interval != *job.Interval {
		t.Fatal("failed edit changed schedule")
	}
}

func TestEditIdleJobUpdatesStoredConfigurationAndSchedule(t *testing.T) {
	f := newFixture(t, nil)
	job := f.seedJob(t, nil)
	input := job.JobMap()
	input["interval"] = int64(5)
	input["srcPath"] = "/changed/"
	if _, err := jobs.New(f.store, f.registry).EditJob(input); err != nil {
		t.Fatal(err)
	}
	stored, err := f.store.JobByID(job.ID)
	if err != nil || *stored.Interval != 5 || stored.SrcPath != "/changed/" {
		t.Fatalf("stored edit = %+v, %v", stored, err)
	}
	status, _ := f.registry.Status(job.ID)
	if status.Snapshot().SrcPath != stored.SrcPath || status.Trigger().Interval != 5*time.Minute {
		t.Fatal("stored configuration and schedule disagree")
	}
}

func TestDeleteRunningJobCancelsTransferAndRemovesTasks(t *testing.T) {
	runner := &fakeRunner{block: make(chan struct{}), started: make(chan int64, 1)}
	f := newFixture(t, runner)
	job := f.seedJob(t, nil)
	done := make(chan RunOutcome, 1)
	go func() {
		outcome, err := f.registry.Trigger(context.Background(), job.ID)
		if err != nil {
			t.Error(err)
		}
		done <- outcome
	}()
	select {
	case <-runner.started:
	case <-time.After(5 * time.Second):
		t.Fatal("run did not start")
	}
	if err := jobs.New(f.store, f.registry).DeleteJob(job.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case outcome := <-done:
		if !outcome.Aborted || outcome.CommitErr != nil {
			t.Fatalf("deleted run outcome = %+v", outcome)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("deleted run kept transferring")
	}
	if _, err := f.store.JobByID(job.ID); !errors.Is(err, repository.ErrJobNotFound) {
		t.Fatalf("deleted job lookup = %v", err)
	}
	if rows := f.taskStatuses(t, job.ID); len(rows) != 0 {
		t.Fatalf("deleted job retained tasks: %v", rows)
	}
	if f.registry.ActiveRuns() != 0 {
		t.Fatal("deleted run retained a slot")
	}
}

func TestRemovedJobCannotStartAnAdmittedRun(t *testing.T) {
	f := newFixture(t, nil)
	job := f.seedJob(t, nil)
	f.registry.Admit(job.ID)
	defer f.registry.Release(job.ID)
	f.registry.Unregister(job.ID)
	if _, err := f.registry.StartRun(context.Background(), job.ID, job); !errors.Is(err, repository.ErrJobNotFound) {
		t.Fatalf("removed job run error = %v", err)
	}
	if f.runner.Calls() != 0 || len(f.taskStatuses(t, job.ID)) != 0 {
		t.Fatal("removed job started work")
	}
}
