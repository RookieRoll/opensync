package repository

import (
	"path/filepath"
	"testing"
)

func TestSourceCheckpointSurvivesReopenAndRejectsChangedJob(t *testing.T) {
	db := filepath.Join(t.TempDir(), "snapshot.db")
	store, err := Open(db)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { store.Close() }()
	if _, err = Migrate(store.DB(), "", "RANDOM", func(string) (string, error) { return "x", nil }); err != nil {
		t.Fatal(err)
	}
	if _, err = store.Exec("insert into job(id,srcPath,dstPath,method,sourceMode) values(41,'/a','/b',1,1)"); err != nil {
		t.Fatal(err)
	}
	job, err := store.JobByID(41)
	if err != nil {
		t.Fatal(err)
	}
	file := SourceEntry{Path: "dir/file"}
	dir := SourceEntry{Path: "dir", IsDir: true}
	if err = store.SaveSourceView(job, []SourceEntry{file, dir}, false, false, 11); err != nil {
		t.Fatal(err)
	}
	store.Close()
	store, err = Open(db)
	if err != nil {
		t.Fatal(err)
	}
	check := func(initialized, count int, full int64) {
		t.Helper()
		var gotInit, gotCount int
		var gotFull int64
		if err := store.DB().QueryRow("select initialized,entryCount,coalesce(fullScanTime,0) from job_source_snapshot_meta where jobId=41").Scan(&gotInit, &gotCount, &gotFull); err != nil {
			t.Fatal(err)
		}
		if gotInit != initialized || gotCount != count || gotFull != full {
			t.Fatalf("metadata = %d %d %d", gotInit, gotCount, gotFull)
		}
	}
	check(0, 2, 0)
	if err = store.SaveSourceView(job, []SourceEntry{dir, file}, true, true, 13); err != nil {
		t.Fatal(err)
	}
	if err = store.SaveSourceView(job, []SourceEntry{{Path: "dir"}}, false, false, 16); err != nil {
		t.Fatal(err)
	}
	check(1, 1, 13)
	if _, err = store.Exec("update job set dstPath='/changed' where id=41"); err != nil {
		t.Fatal(err)
	}
	if err = store.SaveSourceView(job, nil, true, true, 19); err == nil {
		t.Fatal("accepted stale job identity")
	}
	check(1, 1, 13)
}
