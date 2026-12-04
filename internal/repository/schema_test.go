package repository

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"opensync/internal/auth"
)

// testPassword is the password stored in the frozen fixtures.
const testPassword = "Test-Passw0rd"

func openTestStore(t *testing.T, path string) *Store {
	t.Helper()
	store, err := Open(path)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func copyFixture(t *testing.T, name string) string {
	t.Helper()
	source := filepath.Join("..", "..", "testdata", name)
	data, err := os.ReadFile(source)
	if err != nil {
		t.Fatalf("read fixture %s: %v", source, err)
	}
	target := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(target, data, 0o644); err != nil {
		t.Fatalf("write fixture copy: %v", err)
	}
	return target
}

// schemaObjects lists tables, indexes and triggers with their SQL definition.
func schemaObjects(t *testing.T, db *sql.DB) map[string]string {
	t.Helper()
	rows, err := db.Query("select type, name, coalesce(sql,'') from sqlite_master " +
		"where name not like 'sqlite_autoindex_%' and name <> 'sqlite_sequence' order by type, name")
	if err != nil {
		t.Fatalf("read sqlite_master: %v", err)
	}
	defer rows.Close()
	objects := map[string]string{}
	for rows.Next() {
		var kind, name, ddl string
		if err := rows.Scan(&kind, &name, &ddl); err != nil {
			t.Fatalf("scan sqlite_master: %v", err)
		}
		objects[kind+":"+name] = normalizeDDL(ddl)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate sqlite_master: %v", err)
	}
	return objects
}

func normalizeDDL(ddl string) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(strings.ToLower(ddl), "\"", "")), " ")
}

// tableShape returns the PRAGMA table_info metadata of every table.
func tableShape(t *testing.T, db *sql.DB) map[string][]string {
	t.Helper()
	rows, err := db.Query("select name from sqlite_master where type='table' and name not like 'sqlite_%' order by name")
	if err != nil {
		t.Fatalf("list tables: %v", err)
	}
	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan table name: %v", err)
		}
		tables = append(tables, name)
	}
	rows.Close()

	shape := map[string][]string{}
	for _, table := range tables {
		info, err := db.Query("pragma table_info(" + table + ")")
		if err != nil {
			t.Fatalf("pragma table_info(%s): %v", table, err)
		}
		var columns []string
		for info.Next() {
			var (
				cid       int
				name      string
				ctype     sql.NullString
				notNull   int
				dfltValue sql.NullString
				pk        int
			)
			if err := info.Scan(&cid, &name, &ctype, &notNull, &dfltValue, &pk); err != nil {
				t.Fatalf("scan table_info(%s): %v", table, err)
			}
			columns = append(columns, fmt.Sprintf("%s|%s|%d|%s|%d", name, ctype.String, notNull, dfltValue.String, pk))
		}
		info.Close()
		shape[table] = columns
	}
	return shape
}

func compareShapes(t *testing.T, want, got map[string][]string, label string) {
	t.Helper()
	renamed := map[string][]string{}
	for name, columns := range want {
		for i, column := range columns {
			columns[i] = strings.ReplaceAll(column, "alist", "openlist")
			if label == "fresh" && name == "user_list" {
				columns[i] = strings.ReplaceAll(columns[i], "260718", fmt.Sprint(CurrentVersion))
			}
		}
		renamed[strings.ReplaceAll(name, "alist", "openlist")] = columns
	}
	want = renamed
	names := map[string]bool{}
	for name := range want {
		names[name] = true
	}
	for name := range got {
		names[name] = true
	}
	ordered := make([]string, 0, len(names))
	for name := range names {
		ordered = append(ordered, name)
	}
	sort.Strings(ordered)
	for _, name := range ordered {
		wantColumns, inWant := want[name]
		gotColumns, inGot := got[name]
		switch {
		case !inWant:
			t.Errorf("%s: table %q exists in the Go database but not in the frozen one", label, name)
		case !inGot:
			t.Errorf("%s: table %q exists in the frozen database but not in the Go one", label, name)
		default:
			if name == "openlist_list" {
				wantColumns = append([]string(nil), wantColumns...)
				gotColumns = append([]string(nil), gotColumns...)
				sort.Strings(wantColumns)
				sort.Strings(gotColumns)
			}
			if strings.Join(wantColumns, ",") != strings.Join(gotColumns, ",") {
				t.Errorf("%s: table %q columns differ\n frozen: %v\n    go: %v",
					label, name, wantColumns, gotColumns)
			}
		}
	}
}

func compareObjects(t *testing.T, want, got map[string]string, label string) {
	t.Helper()
	renamed := map[string]string{}
	for name, ddl := range want {
		renamed[strings.ReplaceAll(name, "alist", "openlist")] = strings.ReplaceAll(strings.ReplaceAll(ddl, "alist", "openlist"), "260718", fmt.Sprint(CurrentVersion))
	}
	want = renamed
	for key, wantDDL := range want {
		gotDDL, ok := got[key]
		if !ok {
			t.Errorf("%s: object %q missing from the Go schema", label, key)
			continue
		}
		if gotDDL != wantDDL {
			t.Errorf("%s: object %q differs\n frozen: %s\n    go: %s", label, key, wantDDL, gotDDL)
		}
	}
	for key := range got {
		if _, ok := want[key]; !ok {
			t.Errorf("%s: object %q exists only in the Go schema", label, key)
		}
	}
}

// TestFreshSchemaMatchesFrozen proves the Go first-start schema is compatible with
// what the frozen Python version creates.
func TestFreshSchemaMatchesFrozen(t *testing.T) {
	frozen := openTestStore(t, copyFixture(t, "legacy-260718.db"))

	fresh := openTestStore(t, filepath.Join(t.TempDir(), "taoSync.db"))
	if _, err := Migrate(fresh.DB(), testPassword, "RANDOM", auth.HashPasswordDefault); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	compareShapes(t, tableShape(t, frozen.DB()), tableShape(t, fresh.DB()), "fresh")
	expected := schemaObjects(t, frozen.DB())
	// Additive Go index for server-side file paging; legacy tables and data stay compatible.
	expected["index:idx_job_task_item_page"] = normalizeDDL("create index idx_job_task_item_page on job_task_item(taskId,status,id)")
	compareObjects(t, expected, schemaObjects(t, fresh.DB()), "fresh")
}

// TestUpgradeMatchesFrozen proves that upgrading an older database reaches the same
// structure the frozen version produces when it upgrades the same input.
func TestUpgradeMatchesFrozen(t *testing.T) {
	for _, version := range []string{"240905", "250608"} {
		t.Run("from-"+version, func(t *testing.T) {
			frozenUpgraded := openTestStore(t, copyFixture(t, "legacy-"+version+"-frozen-upgraded.db"))
			before := tableShape(t, openTestStore(t, copyFixture(t, "legacy-"+version+".db")).DB())

			store := openTestStore(t, copyFixture(t, "legacy-"+version+".db"))
			if _, err := Migrate(store.DB(), testPassword, "RANDOM", auth.HashPasswordDefault); err != nil {
				t.Fatalf("migrate %s: %v", version, err)
			}

			after := tableShape(t, store.DB())
			if equalShapes(before, after) {
				t.Fatalf("%s: upgrade did not change the schema", version)
			}
			compareShapes(t, tableShape(t, frozenUpgraded.DB()), after, "upgrade-"+version)

			var marker int
			if err := store.DB().QueryRow("select sqlVersion from user_list").Scan(&marker); err != nil {
				t.Fatalf("read sqlVersion: %v", err)
			}
			if marker != CurrentVersion {
				t.Fatalf("sqlVersion = %d, want %d", marker, CurrentVersion)
			}
		})
	}
}

// TestUpgradeKeepsRows proves the upgrade preserves existing business rows.
func TestUpgradeKeepsRows(t *testing.T) {
	store := openTestStore(t, copyFixture(t, "legacy-250608.db"))
	if _, err := Migrate(store.DB(), testPassword, "RANDOM", auth.HashPasswordDefault); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	rows, err := store.QueryRows("select id, remark, srcPath, dstPath, groupId from job")
	if err != nil {
		t.Fatalf("read jobs: %v", err)
	}
	if len(rows) != 1 || rows[0]["remark"] != "demo job" {
		t.Fatalf("job rows after upgrade = %v", rows)
	}
	if _, ok := rows[0]["groupId"]; !ok {
		t.Fatalf("groupId column missing: %v", rows[0])
	}
	count, err := store.Scalar("select count(*) from job_task_item where isPath is not null")
	if err != nil || count.(int64) != 1 {
		t.Fatalf("job_task_item count = %v (%v)", count, err)
	}
}

func equalShapes(left, right map[string][]string) bool {
	if len(left) != len(right) {
		return false
	}
	for name, columns := range left {
		other, ok := right[name]
		if !ok || strings.Join(columns, ",") != strings.Join(other, ",") {
			return false
		}
	}
	return true
}

// TestRejectsNewerSchema proves a database from a future release is never written.
func TestRejectsNewerSchema(t *testing.T) {
	store := openTestStore(t, copyFixture(t, "legacy-260718.db"))
	if _, err := store.Exec("update user_list set sqlVersion=999999"); err != nil {
		t.Fatalf("bump sqlVersion: %v", err)
	}
	if _, err := Migrate(store.DB(), testPassword, "RANDOM", auth.HashPasswordDefault); err == nil {
		t.Fatal("expected the newer schema to be rejected")
	} else if !strings.Contains(err.Error(), "newer") {
		t.Fatalf("unexpected error: %v", err)
	}
}

// TestMigrationIsRerunnable proves an interrupted migration can simply be re-run.
func TestMigrationIsRerunnable(t *testing.T) {
	store := openTestStore(t, copyFixture(t, "legacy-240905.db"))
	if _, err := Migrate(store.DB(), testPassword, "RANDOM", auth.HashPasswordDefault); err != nil {
		t.Fatalf("first migrate: %v", err)
	}
	// Pretend the marker was lost after a successful migration but before its update
	// committed.
	if _, err := store.Exec("update user_list set sqlVersion=240905"); err != nil {
		t.Fatalf("reset version: %v", err)
	}
	if _, err := Migrate(store.DB(), testPassword, "RANDOM", auth.HashPasswordDefault); err != nil {
		t.Fatalf("second migrate: %v", err)
	}
	frozenUpgraded := openTestStore(t, copyFixture(t, "legacy-240905-frozen-upgraded.db"))
	compareShapes(t, tableShape(t, frozenUpgraded.DB()), tableShape(t, store.DB()), "rerun")
}

// TestNewDatabaseGetsGeneratedPassword proves the first start returns exactly one
// generated password and stores only its digest.
func TestNewDatabaseGetsGeneratedPassword(t *testing.T) {
	store := openTestStore(t, filepath.Join(t.TempDir(), "taoSync.db"))
	password, err := Migrate(store.DB(), "RANDOM", "RANDOM", auth.HashPasswordDefault)
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if len(password) != 8 {
		t.Fatalf("generated password = %q, want 8 characters", password)
	}
	var stored string
	if err := store.DB().QueryRow("select passwd from user_list where userName='admin'").Scan(&stored); err != nil {
		t.Fatalf("read digest: %v", err)
	}
	if stored == password {
		t.Fatal("the plaintext password must not be stored")
	}
	if !auth.VerifyPassword(password, stored, "secret") {
		t.Fatal("generated password does not verify against the stored digest")
	}

	// A second start over the same database must not generate a new password.
	again, err := Migrate(store.DB(), "RANDOM", "RANDOM", auth.HashPasswordDefault)
	if err != nil {
		t.Fatalf("second migrate: %v", err)
	}
	if again != "" {
		t.Fatalf("second start regenerated the password: %q", again)
	}
}

// TestEmptyUserListRecovery covers the frozen first-start recovery: DDL from a killed
// start is rebuilt, but a database with business rows is never destroyed.
func TestEmptyUserListRecovery(t *testing.T) {
	t.Run("empty database is rebuilt", func(t *testing.T) {
		store := openTestStore(t, filepath.Join(t.TempDir(), "taoSync.db"))
		if _, err := store.Exec("create table user_list(id integer primary key autoincrement, userName text, passwd text, sqlVersion integer, createTime integer)"); err != nil {
			t.Fatalf("create empty user_list: %v", err)
		}
		if _, err := store.Exec("create table job(id integer primary key autoincrement, remark text)"); err != nil {
			t.Fatalf("create job: %v", err)
		}
		password, err := Migrate(store.DB(), "RANDOM", "RANDOM", auth.HashPasswordDefault)
		if err != nil {
			t.Fatalf("migrate: %v", err)
		}
		if password == "" {
			t.Fatal("expected a generated password for the recovered database")
		}
	})

	t.Run("business rows block the recovery", func(t *testing.T) {
		store := openTestStore(t, filepath.Join(t.TempDir(), "taoSync.db"))
		if _, err := store.Exec("create table user_list(id integer primary key autoincrement, userName text, passwd text, sqlVersion integer, createTime integer)"); err != nil {
			t.Fatalf("create empty user_list: %v", err)
		}
		if _, err := store.Exec("create table job(id integer primary key autoincrement, remark text)"); err != nil {
			t.Fatalf("create job: %v", err)
		}
		if _, err := store.Exec("insert into job(remark) values ('survivor')"); err != nil {
			t.Fatalf("seed job: %v", err)
		}
		if _, err := Migrate(store.DB(), "RANDOM", "RANDOM", auth.HashPasswordDefault); err == nil {
			t.Fatal("expected the recovery to be refused")
		}
		count, err := store.Scalar("select count(*) from job")
		if err != nil || count.(int64) != 1 {
			t.Fatalf("job rows survived = %v (%v)", count, err)
		}
	})
}
