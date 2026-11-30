package sync

import (
	"context"
	"encoding/json"
	"time"

	"taosync/internal/repository"
)

// SQLStore implements Store and CacheStore on the frozen tables. Every method is
// one short statement or one short transaction, so no transfer ever waits on a
// database write lock. The only transaction it opens is the snapshot replace at
// the very end of a run, when nothing is in flight.
type SQLStore struct {
	store *repository.Store
}

// NewSQLStore binds the sync layer to the application database.
func NewSQLStore(store *repository.Store) *SQLStore { return &SQLStore{store: store} }

// AddTaskItems implements Store.
func (s *SQLStore) AddTaskItems(ctx context.Context, items []Item) error {
	for _, item := range items {
		if _, err := s.store.Exec("insert into job_task_item(taskId,srcPath,dstPath,isPath,fileName,fileSize,type,"+
			"alistTaskId,status,progress,rapidUpload,errMsg,retryReason,createTime) values(?,?,?,?,?,?,?,?,?,?,?,?,?,?)",
			itemValues(item)...); err != nil {
			return err
		}
	}
	return nil
}

// UpdateTaskStatus implements Store.
func (s *SQLStore) UpdateTaskStatus(ctx context.Context, taskID int64, status int, errMsg *string, counts Counts) error {
	encoded, err := json.Marshal(map[string]int64{
		"wait": counts.Wait, "running": counts.Running, "success": counts.Success,
		"fail": counts.Fail, "other": counts.Other,
	})
	if err != nil {
		return err
	}
	_, err = s.store.Exec("update job_task set status=?, errMsg=?, taskNum=? where id=?", status, errMsg, string(encoded), taskID)
	return err
}

// SourceSnapshot implements Store.
func (s *SQLStore) SourceSnapshot(ctx context.Context, jobID int64) (Snapshot, error) {
	rows, err := s.store.QueryRows("select initialized, fullScanTime from job_source_snapshot_meta where jobId=?", jobID)
	if err != nil {
		return Snapshot{}, err
	}
	out := Snapshot{}
	if len(rows) > 0 {
		out.Initialized = intValue(rows[0]["initialized"]) == 1
		out.FullScanTime = intValue(rows[0]["fullScanTime"])
	}
	entries, err := s.store.QueryRows("select path, isDir, size, fingerprint from job_source_snapshot where jobId=? order by path", jobID)
	if err != nil {
		return Snapshot{}, err
	}
	out.Entries = make([]Entry, 0, len(entries))
	for _, row := range entries {
		entry := Entry{Path: stringValue(row["path"]), IsDir: intValue(row["isDir"]) == 1,
			Fingerprint: stringValue(row["fingerprint"])}
		if !entry.IsDir {
			size := intValue(row["size"])
			entry.Size = &size
		}
		out.Entries = append(out.Entries, entry)
	}
	return out, nil
}

// ReplaceSourceSnapshot implements Store in one short transaction.
func (s *SQLStore) ReplaceSourceSnapshot(ctx context.Context, jobID int64, entries []Entry, identity string, fullScan bool) error {
	tx, err := s.store.DB().Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec("delete from job_source_snapshot where jobId=?", jobID); err != nil {
		return err
	}
	statement, err := tx.Prepare("insert or replace into job_source_snapshot(jobId,path,isDir,size,fingerprint) values(?,?,?,?,?)")
	if err != nil {
		return err
	}
	defer statement.Close()
	for _, entry := range entries {
		if _, err := statement.Exec(jobID, entry.Path, boolToInt(entry.IsDir), sizeValue(entry), entry.Fingerprint); err != nil {
			return err
		}
	}
	fullScanTime := any(nil)
	if fullScan {
		fullScanTime = time.Now().Unix()
	}
	if _, err := tx.Exec("insert into job_source_snapshot_meta(jobId, initialized, scanTime, entryCount, fullScanTime) "+
		"values(?,1,?,?,?) on conflict(jobId) do update set initialized=1, scanTime=excluded.scanTime, "+
		"entryCount=excluded.entryCount, fullScanTime=case when excluded.fullScanTime is null "+
		"then job_source_snapshot_meta.fullScanTime else excluded.fullScanTime end",
		jobID, time.Now().Unix(), len(entries), fullScanTime); err != nil {
		return err
	}
	return tx.Commit()
}

// CheckpointSourceFile implements Store as one short statement.
func (s *SQLStore) CheckpointSourceFile(ctx context.Context, jobID int64, entry Entry, identity string, dirs []Entry) error {
	if _, err := s.store.Exec("insert or replace into job_source_snapshot(jobId,path,isDir,size,fingerprint) "+
		"values(?,?,?,?,?)", jobID, entry.Path, boolToInt(entry.IsDir), sizeValue(entry), entry.Fingerprint); err != nil {
		return err
	}
	for _, dir := range dirs {
		if _, err := s.store.Exec("insert or replace into job_source_snapshot(jobId,path,isDir,size,fingerprint) "+
			"values(?,?,1,NULL,NULL)", jobID, dir.Path); err != nil {
			return err
		}
	}
	_, err := s.store.Exec("update job_source_snapshot_meta set scanTime=? where jobId=?", time.Now().Unix(), jobID)
	return err
}

// SaveRetryResult implements Store: the retry outcome stays on the item row.
func (s *SQLStore) SaveRetryResult(ctx context.Context, taskID, itemID int64, status int, reason *Error) error {
	stored, err := storeReason(reason)
	if err != nil {
		return err
	}
	detail := ""
	if reason != nil {
		detail = message(reason)
	}
	_, err = s.store.Exec("update job_task_item set lastRetryStatus=?, lastRetryError=?, retryReason=? where id=?",
		status, detail, string(stored), itemID)
	return err
}

// Load implements CacheStore.
func (s *SQLStore) Load(mountID int64, path string) (CacheRow, bool, error) {
	rows, err := s.store.QueryRows("select scanned, strict, sourceReady, entries, cloud, folderId from storage_directory_cache "+
		"where mountId=? and path=?", mountID, path)
	if err != nil || len(rows) == 0 {
		return CacheRow{}, false, err
	}
	row := CacheRow{MountID: mountID, Path: path, Strict: intValue(rows[0]["strict"]) == 1,
		SourceReady: intValue(rows[0]["sourceReady"]) == 1, Cloud: stringValue(rows[0]["cloud"]),
		FolderID: stringValue(rows[0]["folderId"])}
	if scanned, ok := rows[0]["scanned"].(float64); ok {
		row.Scanned = time.Unix(int64(scanned), int64((scanned-float64(int64(scanned)))*1e9))
	}
	if err := json.Unmarshal([]byte(stringValue(rows[0]["entries"])), &row.Entries); err != nil {
		return CacheRow{}, false, nil
	}
	return row, true, nil
}

// Save implements CacheStore.
func (s *SQLStore) Save(row CacheRow) error {
	encoded, err := json.Marshal(row.Entries)
	if err != nil {
		return err
	}
	_, err = s.store.Exec("insert or replace into storage_directory_cache(mountId,path,scanned,strict,sourceReady,entries,cloud,folderId) "+
		"values(?,?,?,?,?,?,?,?)", row.MountID, row.Path, float64(row.Scanned.UnixNano())/1e9,
		boolToInt(row.Strict), boolToInt(row.SourceReady), string(encoded), nullable(row.Cloud), nullable(row.FolderID))
	return err
}

// Forget implements CacheStore.
func (s *SQLStore) Forget(mountID int64, path string) error {
	if path == "/" {
		return s.ForgetMount(mountID)
	}
	_, err := s.store.Exec("delete from storage_directory_cache where mountId=? and (path=? or (path>=? and path<?))",
		mountID, path, path+"/", path+"0")
	return err
}

// ForgetMount implements CacheStore.
func (s *SQLStore) ForgetMount(mountID int64) error {
	_, err := s.store.Exec("delete from storage_directory_cache where mountId=?", mountID)
	return err
}

// ByFolder implements CacheStore.
func (s *SQLStore) ByFolder(mountID int64, folderID string) (string, bool, error) {
	rows, err := s.store.QueryRows("select path from storage_directory_cache where mountId=? and folderId=? order by path limit 1",
		mountID, folderID)
	if err != nil || len(rows) == 0 {
		return "", false, err
	}
	return stringValue(rows[0]["path"]), true, nil
}

// ByCloudFolder implements CacheStore.
func (s *SQLStore) ByCloudFolder(cloud, folderID string) (int64, string, bool, error) {
	rows, err := s.store.QueryRows("select mountId, path from storage_directory_cache where cloud=? and folderId=? order by mountId, path limit 1",
		cloud, folderID)
	if err != nil || len(rows) == 0 {
		return 0, "", false, err
	}
	return intValue(rows[0]["mountId"]), stringValue(rows[0]["path"]), true, nil
}

// MountCache implements CacheStore.
func (s *SQLStore) MountCache(mountID int64) (float64, int64, bool, error) {
	rows, err := s.store.QueryRows("select cacheDays, cacheEpoch from storage_mount where id=?", mountID)
	if err != nil || len(rows) == 0 {
		return 0, 0, false, err
	}
	days := float64(intValue(rows[0]["cacheDays"]))
	return days, intValue(rows[0]["cacheEpoch"]), true, nil
}

func itemValues(item Item) []any {
	var src, dst, name, alist, errMsg any
	if item.SrcPath != nil {
		src = *item.SrcPath
	}
	if item.DstPath != nil {
		dst = *item.DstPath
	}
	if item.FileName != nil {
		name = *item.FileName
	}
	if item.AlistTaskID != nil {
		alist = *item.AlistTaskID
	}
	if item.ErrMsg != nil {
		errMsg = *item.ErrMsg
	}
	var size any
	if item.FileSize != nil {
		size = *item.FileSize
	}
	stored, _ := storeReason(item.Reason)
	return []any{item.TaskID, src, dst, boolToInt(item.IsPath), name, size, item.Type, alist, item.Status,
		item.Progress, boolToInt(item.RapidUpload), errMsg, string(stored), item.CreateTime}
}

func boolToInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

func nullable(value string) any {
	if value == "" {
		return nil
	}
	return value
}

func sizeValue(entry Entry) any {
	if entry.Size == nil {
		return nil
	}
	return *entry.Size
}

func stringValue(value any) string {
	switch typed := value.(type) {
	case string:
		return typed
	case []byte:
		return string(typed)
	case nil:
		return ""
	}
	return ""
}

func intValue(value any) int64 {
	switch typed := value.(type) {
	case int64:
		return typed
	case int:
		return int64(typed)
	case float64:
		return int64(typed)
	case bool:
		if typed {
			return 1
		}
		return 0
	case nil:
		return 0
	}
	return 0
}
