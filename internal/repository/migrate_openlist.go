package repository

import (
	"database/sql"
	"strings"
)

// migrateOpenListNames replaces the previous schema in the same transaction as
// the version update. No old tables, columns or compatibility views remain.
func migrateOpenListNames(tx *sql.Tx) error {
	exists, err := tableExists(tx, "alist_list")
	if err != nil {
		return err
	}
	if exists {
		columns, err := tableColumns(tx, "alist_list")
		if err != nil {
			return err
		}
		if _, err = tx.Exec(openListTableSchema); err != nil {
			return err
		}
		if _, err = tx.Exec("alter table openlist_list add column copyConcurrency integer NOT NULL DEFAULT 5"); err != nil {
			return err
		}
		values := []string{"id", "remark", "url", "userName", "token", "createTime"}
		for _, field := range []struct{ name, fallback string }{
			{"engineType", "'openlist'"}, {"systemKey", "NULL"}, {"protected", "0"}, {"copyConcurrency", "5"},
		} {
			value := field.fallback
			if _, ok := columns[field.name]; ok {
				value = field.name
				if field.name == "engineType" {
					value = "case when engineType='alist' or engineType is null then 'openlist' else engineType end"
				}
			}
			values = append(values, value)
		}
		if _, err = tx.Exec("insert into openlist_list(id,remark,url,userName,token,createTime,engineType,systemKey,protected,copyConcurrency) select " + strings.Join(values, ",") + " from alist_list"); err != nil {
			return err
		}
		// Keep the allocated-id watermark, including ids of deleted engines.
		if _, err = tx.Exec("insert into sqlite_sequence(name,seq) select 'openlist_list',seq from sqlite_sequence where name='alist_list' and not exists(select 1 from sqlite_sequence where name='openlist_list')"); err != nil {
			return err
		}
		if _, err = tx.Exec("update sqlite_sequence set seq=max(seq,coalesce((select seq from sqlite_sequence where name='alist_list'),0)) where name='openlist_list'"); err != nil {
			return err
		}
		if _, err = tx.Exec("drop table alist_list"); err != nil {
			return err
		}
	}
	for _, field := range []struct{ table, oldName, newName string }{
		{"job", "alistId", "openlistId"},
		{"job_task_item", "alistTaskId", "openlistTaskId"},
	} {
		exists, err := columnExists(tx, field.table, field.oldName)
		if err != nil {
			return err
		}
		if exists {
			if _, err = tx.Exec("alter table " + field.table + " rename column " + field.oldName + " to " + field.newName); err != nil {
				return err
			}
		}
	}
	if exists, err := columnExists(tx, "job_source_snapshot", "fingerprint"); err != nil {
		return err
	} else if exists {
		_, err = tx.Exec("update job_source_snapshot set fingerprint='openlist:' || substr(fingerprint,7) where fingerprint like 'alist:%'")
		if err != nil {
			return err
		}
	}
	return nil
}
