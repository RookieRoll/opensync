package repository

import (
	"database/sql"
	"errors"
)

const taskCanDelete = `status > 1 and not exists (
	select 1 from job_task_item i join job_task r on r.id=i.retryTaskId
	where i.taskId=job_task.id and r.status in (0,1)
)`

// DeleteTaskRecord removes a finished execution and its files in one transaction.
func (s *Store) DeleteTaskRecord(taskID int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var status int64
	var canDelete bool
	if err := tx.QueryRow("select status, ("+taskCanDelete+") from job_task where id=?", taskID).Scan(&status, &canDelete); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrTaskNotFound
		}
		return err
	}
	if !canDelete {
		return ErrTaskRunning
	}
	// Keep the effective retry outcome when removing its history entry.
	runs, err := fileRetryResults(tx, []int64{taskID})
	if err != nil {
		return err
	}
	run := runs[0]
	if _, err = tx.Exec(`update job_task_item set retryTaskId=null,
		lastRetryError=case when lastRetryStatus is null then ? else lastRetryError end,
		lastRetryReason=case when lastRetryStatus is null then ? else lastRetryReason end,
		lastRetryStatus=coalesce(lastRetryStatus,?) where retryTaskId=?`,
		run["errMsg"], run["retryReason"], status, taskID); err != nil {
		return err
	}
	if _, err = tx.Exec("delete from job_task_item where taskId=?", taskID); err != nil {
		return err
	}
	if _, err = tx.Exec("delete from job_task where id=?", taskID); err != nil {
		return err
	}
	return tx.Commit()
}
