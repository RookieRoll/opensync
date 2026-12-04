package repository

// TaskItemSummary aggregates in SQLite; its result is bounded by the number of
// item statuses, regardless of how many files a task contains.
func (s *Store) TaskItemSummary(taskID int64) ([]map[string]any, error) {
	return s.QueryRows(`select status, count(*) as num,
		coalesce(sum(case when type!=1 then coalesce(fileSize,0) else 0 end),0) as bytes,
		coalesce(sum(case when status=2 and type!=1 and rapidUpload!=0 then coalesce(fileSize,0) else 0 end),0) as rapidBytes,
		coalesce(sum(case when status=1 and type!=1 then coalesce(fileSize,0)*min(100,max(0,coalesce(progress,0)))/100.0 else 0 end),0) as runningDone
		from job_task_item where taskId=? group by status`, taskID)
}
