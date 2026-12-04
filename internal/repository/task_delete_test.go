package repository

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestDeleteTaskRecordIsAtomic(t *testing.T) {
	store := openTestStore(t, filepath.Join(t.TempDir(), "delete.db"))
	if _, err := Migrate(store.DB(), "test", "RANDOM", func(string) (string, error) { return "hash", nil }); err != nil {
		t.Fatal(err)
	}
	taskID, err := store.InsertTask(1, 100, TaskStatusSuccess, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		"insert into job_task_item(taskId,fileName,status) values(1,'kept',2)",
		"create trigger fail_task_delete before delete on job_task begin select raise(abort,'delete failed'); end",
	} {
		if _, err := store.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.DeleteTaskRecord(taskID); err == nil {
		t.Fatal("expected the deletion to fail")
	}
	var count int
	if err := store.DB().QueryRow("select count(*) from job_task_item where taskId=?", taskID).Scan(&count); err != nil || count != 1 {
		t.Fatalf("files were deleted despite rollback: %d %v", count, err)
	}
	if _, err := store.Exec("drop trigger fail_task_delete"); err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteTaskRecord(taskID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.TaskByID(taskID); !errors.Is(err, ErrTaskNotFound) {
		t.Fatalf("task still exists: %v", err)
	}
	if err := store.DB().QueryRow("select count(*) from job_task_item where taskId=?", taskID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("files remain: %d %v", count, err)
	}
}
