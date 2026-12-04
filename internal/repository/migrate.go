package repository

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// ErrNewerSchema is returned when the database was created by a newer TaoSync
// release. The Go service refuses to write instead of guessing at the unknown
// structure (v0.2: unknown newer structure must be refused).
var ErrNewerSchema = errors.New("database schema is newer than this build; refusing to write")

// ErrEmptyButUsed is returned when user_list is empty but business tables still
// hold rows. The frozen implementation refuses that recovery too: it cannot tell
// a crashed first start from a database whose administrator row was lost.
var ErrEmptyButUsed = errors.New("database has business data but no administrator user; refusing destructive recovery")

// recoveryTables is the drop order used by the frozen first-start recovery.
var recoveryTables = []string{
	"job_dispatch", "job_link_target", "job_link", "job_group", "job_source_snapshot",
	"job_source_snapshot_meta", "storage_directory_cache", "storage_mount", "notify",
	"job_task_item", "job_task", "job", "openlist_list", "api_key", "execution_api_key", "user_list",
}

// businessTables are checked before the recovery delete; any row blocks it.
var businessTables = []string{
	"job_dispatch", "job_link_target", "job_link", "job_group", "job_source_snapshot",
	"job_source_snapshot_meta", "storage_directory_cache", "storage_mount", "notify",
	"job_task_item", "job_task", "job",
}

// Migrate applies common/sqlInit.py to db and returns the generated password when
// this call created the administrator row (nil otherwise), matching the return
// value of init_sql so the caller can log it exactly once.
func Migrate(db *sql.DB, configuredPassword, defaultPassword string, hashPassword func(string) (string, error)) (createdPassword string, err error) {
	tx, err := db.Begin()
	if err != nil {
		return "", err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	userTableExists, err := tableExists(tx, "user_list")
	if err != nil {
		return "", err
	}
	var version int
	if userTableExists {
		version, err = readSQLVersion(tx)
		if err != nil {
			return "", err
		}
		if version > CurrentVersion {
			return "", fmt.Errorf("%w (database sqlVersion=%d, build=%d)", ErrNewerSchema, version, CurrentVersion)
		}
		if version < 260719 {
			if err = migrateOpenListNames(tx); err != nil {
				return "", fmt.Errorf("migrate OpenList names: %w", err)
			}
		}
		var userCount int
		if err = tx.QueryRow("select count(*) from user_list").Scan(&userCount); err != nil {
			return "", err
		}
		if userCount == 0 {
			if err = recoverEmptyDatabase(tx); err != nil {
				return "", err
			}
			userTableExists, err = tableExists(tx, "user_list")
			if err != nil {
				return "", err
			}
		}
	}

	if !userTableExists {
		password := configuredPassword
		if password == defaultPassword {
			password = generatePassword(8)
		}
		for _, stmt := range freshSchema {
			if _, err = tx.Exec(stmt); err != nil {
				return "", fmt.Errorf("create schema: %w", err)
			}
		}
		hash, hashErr := hashPassword(password)
		if hashErr != nil {
			return "", hashErr
		}
		if _, err = tx.Exec("insert into user_list(userName, passwd) values ('admin', ?)", hash); err != nil {
			return "", err
		}
		createdPassword = password
	} else {
		if version < CurrentVersion {
			if err = applySteps(tx, version, versionedUpgrades); err != nil {
				return "", err
			}
			if _, err = tx.Exec(fmt.Sprintf("update user_list set sqlVersion=%d", CurrentVersion)); err != nil {
				return "", err
			}
		}
	}

	if err = applyAlwaysRun(tx); err != nil {
		return "", err
	}
	if err = applySteps(tx, CurrentVersion, nil); err != nil {
		return "", err
	}
	for _, stmt := range groupAndLinkSchema {
		if err = runStep(tx, stmt); err != nil {
			return "", fmt.Errorf("schema: %w", err)
		}
	}
	if err = ensureBuiltinEngine(tx); err != nil {
		return "", err
	}
	if err = tx.Commit(); err != nil {
		return "", err
	}
	committed = true
	return createdPassword, nil
}

// recoverEmptyDatabase reproduces the frozen "empty user_list" recovery: DDL left
// behind by a killed first start is dropped, but a database that still holds jobs,
// engines, mounts or notices is never destroyed.
func recoverEmptyDatabase(tx *sql.Tx) error {
	for _, table := range businessTables {
		rows, err := tableRowCount(tx, table)
		if err != nil {
			return err
		}
		if rows > 0 {
			return ErrEmptyButUsed
		}
	}
	if rows, err := tableRowCount(tx, "openlist_list"); err != nil {
		return err
	} else if rows > 0 {
		var external int
		if err := tx.QueryRow("select count(*) from openlist_list where url <> 'taosync://internal'").Scan(&external); err != nil {
			return err
		}
		if external > 0 {
			return ErrEmptyButUsed
		}
	}
	for _, table := range recoveryTables {
		if _, err := tx.Exec("drop table if exists " + table); err != nil {
			return err
		}
	}
	return nil
}

func generatePassword(length int) string {
	const alphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	buf := make([]byte, length)
	out := make([]byte, length)
	if _, err := cryptoRead(buf); err != nil {
		panic(err)
	}
	for i, b := range buf {
		out[i] = alphabet[int(b)%len(alphabet)]
	}
	return string(out)
}

// readSQLVersion mirrors init_sql: a missing column counts as the oldest shape.
func readSQLVersion(tx *sql.Tx) (int, error) {
	var version sql.NullInt64
	err := tx.QueryRow("select sqlVersion from user_list limit 1").Scan(&version)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return 0, nil
	case err != nil:
		if strings.Contains(err.Error(), "sqlVersion") {
			return 0, nil
		}
		return 0, err
	}
	if !version.Valid {
		return 0, nil
	}
	return int(version.Int64), nil
}

func applySteps(tx *sql.Tx, from int, blocks []struct {
	version int
	steps   []step
}) error {
	for _, block := range blocks {
		if from >= block.version {
			continue
		}
		for _, item := range block.steps {
			if err := runStep(tx, item); err != nil {
				return fmt.Errorf("upgrade %d: %w", block.version, err)
			}
		}
	}
	return nil
}

func applyAlwaysRun(tx *sql.Tx) error {
	for _, item := range alwaysRun {
		if err := runStep(tx, item); err != nil {
			return fmt.Errorf("schema: %w", err)
		}
	}
	return nil
}

// runStep executes one schema action after checking its guard, which makes the
// whole migration idempotent and therefore re-runnable after an interruption.
func runStep(tx *sql.Tx, item step) error {
	if item.table != "" {
		exists, err := tableExists(tx, item.table)
		if err != nil {
			return err
		}
		if !exists {
			return nil
		}
		if item.column != "" {
			has, err := columnExists(tx, item.table, item.column)
			if err != nil {
				return err
			}
			if has {
				return nil
			}
		}
	}
	_, err := tx.Exec(item.sql)
	return err
}

// ensureBuiltinEngine keeps the protected engine row present, as the frozen
// implementation does after every migration.
func ensureBuiltinEngine(tx *sql.Tx) error {
	var id int64
	err := tx.QueryRow("select id from openlist_list where systemKey='taosync' limit 1").Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		_, err = tx.Exec(builtinEngineInsert)
		return err
	}
	if err != nil {
		return err
	}
	_, err = tx.Exec("update openlist_list set userName='opensync', url='taosync://internal', " +
		"engineType='taosync', protected=1 where systemKey='taosync'")
	return err
}

func tableExists(tx *sql.Tx, name string) (bool, error) {
	var count int
	err := tx.QueryRow("select count(*) from sqlite_master where type='table' and name=?", name).Scan(&count)
	return count > 0, err
}

func tableRowCount(tx *sql.Tx, name string) (int, error) {
	exists, err := tableExists(tx, name)
	if err != nil || !exists {
		return 0, err
	}
	var count int
	err = tx.QueryRow("select count(*) from " + name).Scan(&count)
	return count, err
}

func columnExists(tx *sql.Tx, table, column string) (bool, error) {
	exists, err := tableExists(tx, table)
	if err != nil || !exists {
		return false, err
	}
	columns, err := tableColumns(tx, table)
	if err != nil {
		return false, err
	}
	_, ok := columns[column]
	return ok, nil
}
