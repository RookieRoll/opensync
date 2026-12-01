package repository

import (
	"database/sql"
	"errors"
	"reflect"
	"strings"
)

type SourceEntry struct {
	Path        string
	IsDir       bool
	Size        *int64
	Fingerprint *string
}

// SaveSourceView updates entries and their metadata in the same transaction.
// A checkpoint preserves initialization and the previous full comparison time.
func (s *Store) SaveSourceView(expected Job, entries []SourceEntry, complete, full bool, now int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	current, err := scanJob(tx.QueryRow("select "+strings.Join(jobColumns, ",")+" from job where id=?", expected.ID))
	if errors.Is(err, sql.ErrNoRows) {
		return ErrJobNotFound
	}
	if err != nil {
		return err
	}
	before, after := expected.JobMap(), current.JobMap()
	for _, field := range SourceSnapshotFields {
		if !reflect.DeepEqual(before[field], after[field]) {
			return errors.New("job_changed_during_sync")
		}
	}
	if complete {
		if _, err = tx.Exec("delete from job_source_snapshot where jobId=?", expected.ID); err != nil {
			return err
		}
	}
	added := int64(0)
	insert, err := tx.Prepare("insert or ignore into job_source_snapshot(jobId,path,isDir,size,fingerprint) values(?,?,?,?,?)")
	if err != nil {
		return err
	}
	defer insert.Close()
	for _, entry := range entries {
		if entry.IsDir {
			entry.Size = nil
		}
		res, err := insert.Exec(expected.ID, entry.Path, entry.IsDir, entry.Size, entry.Fingerprint)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		added += n
		if n == 0 {
			if !entry.IsDir {
				res, err = tx.Exec("delete from job_source_snapshot where jobId=? and substr(path,1,length(?)+1)=?||'/' and exists(select 1 from job_source_snapshot where jobId=? and path=? and isDir=1)", expected.ID, entry.Path, entry.Path, expected.ID, entry.Path)
				if err != nil {
					return err
				}
				removed, err := res.RowsAffected()
				if err != nil {
					return err
				}
				added -= removed
			}
			if _, err = tx.Exec("update job_source_snapshot set isDir=?,size=?,fingerprint=? where jobId=? and path=?", entry.IsDir, entry.Size, entry.Fingerprint, expected.ID, entry.Path); err != nil {
				return err
			}
		}
	}
	var fullAt *int64
	if complete && full {
		fullAt = &now
	}
	_, err = tx.Exec("insert into job_source_snapshot_meta(jobId,initialized,scanTime,entryCount,fullScanTime) values(?,?,?,?,?) on conflict(jobId) do update set initialized=max(initialized,excluded.initialized),scanTime=excluded.scanTime,entryCount=case when excluded.initialized=1 then excluded.entryCount else entryCount+excluded.entryCount end,fullScanTime=coalesce(excluded.fullScanTime,fullScanTime)", expected.ID, complete, now, added, fullAt)
	if err != nil {
		return err
	}
	return tx.Commit()
}
