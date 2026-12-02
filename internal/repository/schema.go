// Package repository owns TaoSync's SQLite storage: the schema created by
// common/sqlInit.py, its historical upgrade path, and the row accessors used by
// internal/httpapi.
//
// The first version deliberately keeps the frozen table shape. It adds no
// tables, columns or indexes of its own: every statement below exists because
// the frozen Python implementation executes it on a fresh database, on an
// upgrade from an older sqlVersion, or unconditionally on every start.
package repository

// CurrentVersion is common/sqlInit.py's CU_VERSION. A database carrying a higher
// sqlVersion was written by a newer release and is never modified by this build.
const CurrentVersion = 260718

// step is one schema action.
//
//   - table set, column set: run only while the table exists and the column does
//     not (the frozen "pragma table_info" guards).
//   - table set, column empty: run only while the table exists (the frozen
//     "select count(*) from sqlite_master" guards around index creation).
//   - table empty: run unconditionally.
type step struct {
	sql    string
	table  string
	column string
}

func always(sql string) step { return step{sql: sql} }

func addColumn(table, column, sql string) step {
	return step{sql: sql, table: table, column: column}
}

func guarded(table, sql string) step { return step{sql: sql, table: table} }

// builtinEngineInsert seeds the protected taosync://internal engine row.
const builtinEngineInsert = "insert into alist_list (remark, url, userName, token, engineType, systemKey, protected) " +
	"values (NULL, 'taosync://internal', 'opensync', NULL, 'taosync', 'taosync', 1)"

// directoryCacheSchema is common/directoryCache.py SCHEMA.
const directoryCacheSchema = "create table if not exists storage_directory_cache(" +
	"mountId integer not null, path text not null, scanned real not null, " +
	"strict integer not null, sourceReady integer not null, entries text not null, cloud text, folderId text, " +
	"primary key(mountId,path)) without rowid"

// freshSchema runs, in this order, when data/taoSync.db has no user_list table.
// Mirrors the "not userTableExists" branch of common/sqlInit.py init_sql.
var freshSchema = []string{
	"create table user_list(" +
		"id integer primary key autoincrement," +
		"userName text," +
		"passwd text," +
		"sqlVersion integer DEFAULT 260718," +
		"createTime integer DEFAULT (strftime('%s', 'now'))" +
		")",
	"create table alist_list(" +
		"id integer primary key autoincrement," +
		"remark text," +
		"url text," +
		"userName text," +
		"token text," +
		"engineType text DEFAULT 'alist'," +
		"systemKey text DEFAULT NULL," +
		"protected integer DEFAULT 0," +
		"createTime integer DEFAULT (strftime('%s', 'now'))," +
		" unique (url, userName))",
	"create unique index idx_alist_system_key on alist_list(systemKey) where systemKey is not null",
	builtinEngineInsert,
	"create table storage_mount(" +
		"id integer primary key autoincrement," +
		"engineId integer not null," +
		"name text not null," +
		"driverType text not null," +
		"config text not null," +
		"enabled integer DEFAULT 1," +
		"configVersion integer DEFAULT 1," +
		"authVersion integer DEFAULT 1," +
		"createTime integer DEFAULT (strftime('%s', 'now'))," +
		"unique (engineId, name))",
	"create table job(" +
		"id integer primary key autoincrement," +
		"enable integer DEFAULT 1," +
		"remark text," +
		"srcPath text," +
		"dstPath text," +
		"alistId integer," +
		"useCacheT integer DEFAULT 0," +
		"scanIntervalT integer DEFAULT 0," +
		"useCacheS integer DEFAULT 0," +
		"scanIntervalS integer DEFAULT 0," +
		"method integer," +
		"sourceMode integer DEFAULT 0," +
		"interval integer," +
		"isCron integer DEFAULT 0," +
		"year text DEFAULT NULL," +
		"month text DEFAULT NULL," +
		"day text DEFAULT NULL," +
		"week text DEFAULT NULL," +
		"day_of_week text DEFAULT NULL," +
		"hour text DEFAULT NULL," +
		"minute text DEFAULT NULL," +
		"second text DEFAULT NULL," +
		"start_date text DEFAULT NULL," +
		"end_date text DEFAULT NULL," +
		"exclude text DEFAULT NULL," +
		"minFileSize integer DEFAULT NULL," +
		"maxFileSize integer DEFAULT NULL," +
		"groupId integer DEFAULT NULL," +
		"createTime integer DEFAULT (strftime('%s', 'now'))," +
		" unique (srcPath, dstPath, alistId))",
	"create table job_source_snapshot_meta(" +
		"jobId integer primary key," +
		"initialized integer DEFAULT 0," +
		"scanTime integer DEFAULT NULL," +
		"entryCount integer DEFAULT 0," +
		"fullScanTime integer DEFAULT NULL" +
		")",
	"create table job_source_snapshot(" +
		"jobId integer not null," +
		"path text not null," +
		"isDir integer DEFAULT 0," +
		"size integer DEFAULT NULL," +
		"fingerprint text DEFAULT NULL," +
		"primary key (jobId, path))",
	"create table job_task(" +
		"id integer primary key autoincrement," +
		"jobId integer," +
		"status integer DEFAULT 1," +
		"errMsg text," +
		"runTime integer," +
		"taskNum text," +
		"createTime integer DEFAULT (strftime('%s', 'now'))" +
		")",
	"create table job_task_item(" +
		"id integer primary key autoincrement," +
		"taskId integer," +
		"srcPath text," +
		"dstPath text," +
		"isPath integer DEFAULT 0," +
		"fileName text," +
		"fileSize integer," +
		"type integer," +
		"alistTaskId text," +
		"status integer DEFAULT 0," +
		"progress real," +
		"rapidUpload integer not null default 0," +
		"errMsg text," +
		"createTime integer DEFAULT (strftime('%s', 'now'))" +
		")",
	"create table notify(" +
		"id integer primary key autoincrement," +
		"enable integer DEFAULT 1," +
		"method integer," +
		"params text," +
		"createTime integer DEFAULT (strftime('%s', 'now'))" +
		")",
}

// upgrade240813 drops the old cron column and adds its replacement fields.
var upgrade240813 = []step{
	always("alter table job drop column cron"),
	addColumn("job", "isCron", "alter table job add column isCron integer DEFAULT 0"),
	addColumn("job", "year", "alter table job add column year text DEFAULT NULL"),
	addColumn("job", "month", "alter table job add column month text DEFAULT NULL"),
	addColumn("job", "day", "alter table job add column day text DEFAULT NULL"),
	addColumn("job", "week", "alter table job add column week text DEFAULT NULL"),
	addColumn("job", "day_of_week", "alter table job add column day_of_week text DEFAULT NULL"),
	addColumn("job", "hour", "alter table job add column hour text DEFAULT NULL"),
	addColumn("job", "minute", "alter table job add column minute text DEFAULT NULL"),
	addColumn("job", "second", "alter table job add column second text DEFAULT NULL"),
	addColumn("job", "start_date", "alter table job add column start_date text DEFAULT NULL"),
	addColumn("job", "end_date", "alter table job add column end_date text DEFAULT NULL"),
}

// upgrade250608 renames the old speed column, adds the source-side scan settings
// and rewrites the legacy speed=2 meaning.
var upgrade250608 = []step{
	step{sql: "alter table job rename column speed to useCacheT", table: "job", column: "useCacheT"},
	addColumn("job", "scanIntervalT", "alter table job add column scanIntervalT integer DEFAULT 0"),
	addColumn("job", "useCacheS", "alter table job add column useCacheS integer DEFAULT 0"),
	addColumn("job", "scanIntervalS", "alter table job add column scanIntervalS integer DEFAULT 0"),
	// Only an unmigrated speed=2 row needs the rewrite; running it twice is a no-op.
	always("update job set scanIntervalT = 10, useCacheT = 0 where useCacheT = 2"),
}

// versionedUpgrades replays common/sqlInit.py's "sqlVersion < N" blocks in order.
// Blocks are additionally guarded per column, so an interrupted upgrade can be
// re-run: the frozen version reaches the same state through its own pragma checks.
var versionedUpgrades = []struct {
	version int
	steps   []step
}{
	{240731, []step{
		addColumn("user_list", "sqlVersion", "alter table user_list add column sqlVersion integer default 260718"),
		addColumn("job_task", "errMsg", "alter table job_task add column errMsg text"),
	}},
	{240813, upgrade240813},
	{240905, []step{
		addColumn("job", "exclude", "alter table job add column exclude text DEFAULT NULL"),
	}},
	{241014, []step{
		always("create table if not exists notify(" +
			"id integer primary key autoincrement, enable integer DEFAULT 1, method integer, params text," +
			"createTime integer DEFAULT (strftime('%s', 'now')))"),
	}},
	{250307, []step{
		addColumn("job_task", "taskNum", "alter table job_task add column taskNum text"),
	}},
	{250416, []step{
		addColumn("job", "remark", "alter table job add column remark text"),
	}},
	{250520, []step{
		addColumn("job_task_item", "isPath", "alter table job_task_item add column isPath integer DEFAULT 0"),
	}},
	{250608, upgrade250608},
	{260715, []step{
		addColumn("job", "minFileSize", "alter table job add column minFileSize integer DEFAULT NULL"),
		addColumn("job", "maxFileSize", "alter table job add column maxFileSize integer DEFAULT NULL"),
	}},
	{260716, []step{
		always("create table if not exists alist_list(" +
			"id integer primary key autoincrement, remark text, url text," +
			"userName text, token text," +
			"createTime integer DEFAULT (strftime('%s', 'now'))," +
			"unique (url, userName))"),
		addColumn("alist_list", "engineType", "alter table alist_list add column engineType text DEFAULT 'alist'"),
		addColumn("alist_list", "systemKey", "alter table alist_list add column systemKey text DEFAULT NULL"),
		addColumn("alist_list", "protected", "alter table alist_list add column protected integer DEFAULT 0"),
		always("update alist_list set engineType='alist' where engineType is null"),
		always("create unique index if not exists idx_alist_system_key " +
			"on alist_list(systemKey) where systemKey is not null"),
		always("create table if not exists storage_mount(" +
			"id integer primary key autoincrement, engineId integer not null, name text not null," +
			"driverType text not null, config text not null, enabled integer DEFAULT 1," +
			"configVersion integer DEFAULT 1, authVersion integer DEFAULT 1," +
			"createTime integer DEFAULT (strftime('%s', 'now'))," +
			"unique (engineId, name))"),
	}},
	{260717, []step{
		addColumn("job", "sourceMode", "alter table job add column sourceMode integer DEFAULT 0"),
		always("create table if not exists job_source_snapshot_meta(" +
			"jobId integer primary key, initialized integer DEFAULT 0," +
			"scanTime integer DEFAULT NULL, entryCount integer DEFAULT 0)"),
		always("create table if not exists job_source_snapshot(" +
			"jobId integer not null, path text not null, isDir integer DEFAULT 0," +
			"size integer DEFAULT NULL, fingerprint text DEFAULT NULL," +
			"primary key (jobId, path))"),
	}},
	{260718, []step{
		addColumn("job_source_snapshot", "fingerprint",
			"alter table job_source_snapshot add column fingerprint text DEFAULT NULL"),
	}},
}

// alwaysRun is the unconditional tail of init_sql, statement for statement and in
// the frozen order. It carries the column additions that the frozen version
// performs on every start rather than once.
var alwaysRun = []step{
	always("create table if not exists api_key(" +
		"slot integer primary key check(slot=1), userId integer not null, digest text not null)"),
	always("create table if not exists execution_api_key(" +
		"slot integer primary key check(slot=1), userId integer not null, digest text not null)"),
	addColumn("notify", "onlyFailed", "alter table notify add column onlyFailed integer not null default 0"),
	addColumn("notify", "remark", "alter table notify add column remark text"),

	always("create table if not exists alist_list(" +
		"id integer primary key autoincrement, remark text, url text," +
		"userName text, token text," +
		"createTime integer DEFAULT (strftime('%s', 'now'))," +
		"unique (url, userName))"),
	addColumn("alist_list", "engineType", "alter table alist_list add column engineType text DEFAULT 'alist'"),
	addColumn("alist_list", "systemKey", "alter table alist_list add column systemKey text DEFAULT NULL"),
	addColumn("alist_list", "protected", "alter table alist_list add column protected integer DEFAULT 0"),
	addColumn("alist_list", "copyConcurrency", "alter table alist_list add column copyConcurrency integer NOT NULL DEFAULT 5"),

	always("create table if not exists storage_mount(" +
		"id integer primary key autoincrement, engineId integer not null," +
		"name text not null, driverType text not null, config text not null," +
		"enabled integer DEFAULT 1, configVersion integer DEFAULT 1, authVersion integer DEFAULT 1," +
		"createTime integer DEFAULT (strftime('%s', 'now'))," +
		"unique (engineId, name))"),

	always(directoryCacheSchema),
	always("create index if not exists idx_cache_cloud_parent " +
		"on storage_directory_cache(cloud,folderId) where cloud is not null"),

	addColumn("storage_mount", "cacheDays", "alter table storage_mount add column cacheDays integer not null default 30"),
	addColumn("storage_mount", "cacheEpoch", "alter table storage_mount add column cacheEpoch integer not null default 1"),
	addColumn("storage_mount", "configVersion", "alter table storage_mount add column configVersion integer DEFAULT 1"),
	addColumn("storage_mount", "authVersion", "alter table storage_mount add column authVersion integer DEFAULT 1"),
	addColumn("storage_mount", "copyConcurrency", "alter table storage_mount add column copyConcurrency integer NOT NULL DEFAULT 5"),

	addColumn("job", "sourceMode", "alter table job add column sourceMode integer DEFAULT 0"),

	always("create table if not exists job_source_snapshot_meta(" +
		"jobId integer primary key, initialized integer DEFAULT 0," +
		"scanTime integer DEFAULT NULL, entryCount integer DEFAULT 0)"),
	always("create table if not exists job_source_snapshot(" +
		"jobId integer not null, path text not null, isDir integer DEFAULT 0," +
		"size integer DEFAULT NULL, fingerprint text DEFAULT NULL," +
		"primary key (jobId, path))"),

	addColumn("job_task_item", "rapidUpload", "alter table job_task_item add column rapidUpload integer not null default 0"),
	addColumn("job_task_item", "retryTaskId", "alter table job_task_item add column retryTaskId integer"),
	addColumn("job_task_item", "lastRetryStatus", "alter table job_task_item add column lastRetryStatus integer"),
	addColumn("job_task_item", "lastRetryError", "alter table job_task_item add column lastRetryError text"),
	addColumn("job_task_item", "lastRetryReason", "alter table job_task_item add column lastRetryReason text"),
	addColumn("job_task_item", "retryReason", "alter table job_task_item add column retryReason text"),

	addColumn("job_task", "fileRetry", "alter table job_task add column fileRetry integer not null default 0"),
	addColumn("job_task", "retryReason", "alter table job_task add column retryReason text"),

	addColumn("job_source_snapshot", "fingerprint",
		"alter table job_source_snapshot add column fingerprint text DEFAULT NULL"),
	addColumn("job_source_snapshot_meta", "fullScanTime",
		"alter table job_source_snapshot_meta add column fullScanTime integer DEFAULT NULL"),

	always("create unique index if not exists idx_alist_system_key on alist_list(systemKey) where systemKey is not null"),
	guarded("job_task_item", "create index if not exists idx_job_task_item_task on job_task_item(taskId)"),
	guarded("job_task", "create index if not exists idx_job_task_job on job_task(jobId, createTime)"),
	always("update alist_list set engineType='alist' where engineType is null"),
}

// groupAndLinkSchema is mapper/jobGroupMapper.py initSchema followed by
// mapper/jobLinkMapper.py initSchema; common/sqlInit.py calls both last.
var groupAndLinkSchema = []step{
	always("create table if not exists job_group (" +
		"id integer primary key autoincrement, " +
		"name text not null unique, " +
		"sortOrder integer not null default 0, " +
		"createTime integer default (strftime('%s', 'now')))"),
	guarded("job", "create index if not exists idx_job_group on job(groupId)"),
	always("create trigger if not exists clean_job_group after delete on job_group begin " +
		"update job set groupId=null where groupId=old.id; end"),
	guarded("job", "update job set groupId=null where groupId is not null and " +
		"not exists (select 1 from job_group where job_group.id=job.groupId)"),
	always("create table if not exists job_link (id integer primary key autoincrement, " +
		"source integer not null, condition text not null, minutes integer not null)"),
	always("create index if not exists idx_link_source on job_link(source)"),
	always("create table if not exists job_link_target (linkId integer not null, target integer not null, " +
		"primary key(linkId,target))"),
	always("create table if not exists job_dispatch (id integer primary key autoincrement, " +
		"linkId integer not null, target integer not null, due integer not null, " +
		"runTime integer, result text, detail text)"),
	always("create index if not exists idx_dispatch_due on job_dispatch(due) where result is null"),
	always("create index if not exists idx_dispatch_history on job_dispatch(linkId,runTime desc,id desc)"),
	always("create trigger if not exists clean_job_link after delete on job_link begin " +
		"delete from job_dispatch where linkId=old.id; delete from job_link_target where linkId=old.id; end"),
	guarded("job", "create trigger if not exists clean_job_links after delete on job begin " +
		"delete from job_dispatch where target=old.id and result is null; " +
		"delete from job_link_target where target=old.id; " +
		"delete from job_link where source=old.id or not exists " +
		"(select 1 from job_link_target where linkId=job_link.id); end"),
}
