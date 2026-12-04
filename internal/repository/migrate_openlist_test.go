package repository

import (
	"testing"

	"opensync/internal/auth"
)

func TestOpenListNamespaceMigration(t *testing.T) {
	store := openTestStore(t, copyFixture(t, "legacy-260718.db"))
	for _, statement := range []string{
		"insert into alist_list(id,url,userName,token,engineType,copyConcurrency) values(90,'https://test.invalid','test','stored-token','alist',9)",
		"insert into alist_list(id,url,userName) values(120,'https://deleted.invalid','deleted')",
		"delete from alist_list where id=120",
		"insert into job(id,srcPath,dstPath,alistId) values(90,'/source','/target',90)",
		"insert into job_task_item(id,taskId,alistTaskId) values(901,90,'remote-90')",
		"insert into job_source_snapshot(jobId,path,fingerprint) values(90,'file','alist:sha256:original')",
	} {
		if _, err := store.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if _, err := Migrate(store.DB(), testPassword, "RANDOM", auth.HashPasswordDefault); err != nil {
			t.Fatal(err)
		}
	}
	var engineType, token, remoteID, fingerprint string
	var engineID, concurrency int
	if err := store.DB().QueryRow("select engineType,token,copyConcurrency from openlist_list where id=90").Scan(&engineType, &token, &concurrency); err != nil {
		t.Fatal(err)
	}
	if engineType != "openlist" || token != "stored-token" || concurrency != 9 {
		t.Fatalf("engine data changed: %q %q %d", engineType, token, concurrency)
	}
	if err := store.DB().QueryRow("select openlistId from job where id=90").Scan(&engineID); err != nil || engineID != 90 {
		t.Fatalf("job engine = %d: %v", engineID, err)
	}
	if err := store.DB().QueryRow("select openlistTaskId from job_task_item where id=901").Scan(&remoteID); err != nil || remoteID != "remote-90" {
		t.Fatalf("remote task = %q: %v", remoteID, err)
	}
	if err := store.DB().QueryRow("select fingerprint from job_source_snapshot where jobId=90").Scan(&fingerprint); err != nil || fingerprint != "openlist:sha256:original" {
		t.Fatalf("snapshot = %q: %v", fingerprint, err)
	}
	var oldObjects int
	if err := store.DB().QueryRow("select count(*) from sqlite_master where name in ('alist_list','idx_alist_system_key')").Scan(&oldObjects); err != nil || oldObjects != 0 {
		t.Fatalf("old objects remain: %d: %v", oldObjects, err)
	}
	for _, statement := range []string{"select alistId from job", "select alistTaskId from job_task_item"} {
		if _, err := store.QueryRows(statement); err == nil {
			t.Fatalf("old column still accepted: %s", statement)
		}
	}
	if _, err := store.Exec("insert into openlist_list(id,url,userName) values(91,'https://new.invalid','new')"); err != nil {
		t.Fatal(err)
	}
	if err := store.DB().QueryRow("select engineType from openlist_list where id=91").Scan(&engineType); err != nil || engineType != "openlist" {
		t.Fatalf("engine default = %q: %v", engineType, err)
	}
	newID, err := store.Insert("insert into openlist_list(url,userName) values('https://next.invalid','next')")
	if err != nil || newID <= 120 {
		t.Fatalf("allocated engine id was reused: %d: %v", newID, err)
	}
}

func TestOpenListNamespaceMigrationRollsBack(t *testing.T) {
	store := openTestStore(t, copyFixture(t, "legacy-260718.db"))
	if _, err := store.Exec("create table openlist_list(conflict integer)"); err != nil {
		t.Fatal(err)
	}
	if _, err := Migrate(store.DB(), testPassword, "RANDOM", auth.HashPasswordDefault); err == nil {
		t.Fatal("expected the conflicting schema to fail")
	}
	if _, err := store.QueryRows("select alistId from job"); err != nil {
		t.Fatalf("original columns were changed: %v", err)
	}
	var version int
	if err := store.DB().QueryRow("select sqlVersion from user_list").Scan(&version); err != nil || version != 260718 {
		t.Fatalf("schema marker changed after failure: %d: %v", version, err)
	}
}
