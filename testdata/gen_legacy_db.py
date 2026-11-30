"""Generate synthetic TaoSync databases with the frozen (CPython) implementation.

Run from the repository root in an environment with the frozen requirements
(tornado, PyYAML):

    python testdata/gen_legacy_db.py

The script imports the frozen common/sqlInit.py unchanged, so every schema it emits
is the real frozen schema and not a hand-written copy. It writes these fixtures:

  legacy-260718.db                  fresh database created by the frozen version
  legacy-250608.db                  same database rolled back to the 250608 shape
  legacy-250608-frozen-upgraded.db  legacy-250608.db after the frozen version upgraded it
  legacy-240905.db                  same database rolled back to the 240905 shape
  legacy-240905-frozen-upgraded.db  legacy-240905.db after the frozen version upgraded it

The rolled-back shapes are produced by dropping the columns later releases added
(SQLite DROP COLUMN, newest first) and restoring the historical names, so the Go and
frozen upgrade paths are compared on identical input. Every fixture seeds user_list
with a fixed PBKDF2 digest for the password "Test-Passw0rd".
"""

import hashlib
import os
import secrets
import shutil
import sqlite3
import sys
import unittest.mock as mock

REPO_ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
sys.path.insert(0, REPO_ROOT)

from common import sqlInit  # noqa: E402  (frozen module, imported unchanged)
import common.config  # noqa: E402
import common.sqlBase  # noqa: E402

TESTDATA = os.path.dirname(os.path.abspath(__file__))
PASSWORD = "Test-Passw0rd"
SECRET = "frozen-secret-key-for-cross-version-tests"


# Columns each release added, newest first; the rollback drops them in this order.
ADDITIONS_AFTER_250608 = [
    ("job_source_snapshot", "fingerprint"),
    ("job", "sourceMode"),
    ("job", "maxFileSize"),
    ("job", "minFileSize"),
]
ADDITIONS_AFTER_240905 = ADDITIONS_AFTER_250608 + [
    ("job", "scanIntervalS"),
    ("job", "useCacheS"),
    ("job", "scanIntervalT"),
    ("job_task_item", "isPath"),
    ("job", "remark"),
    ("job_task", "taskNum"),
]

# Tables introduced after a given release, newest first (drop order).
TABLES_AFTER_240905 = [
    "job_source_snapshot",
    "job_source_snapshot_meta",
    "storage_directory_cache",
    "storage_mount",
    "notify",
]

# Columns the unconditional tail of the frozen schema adds on every start.
UNCONDITIONAL_COLUMNS_AFTER_240905 = [
    ("alist_list", "copyConcurrency"),
    ("alist_list", "protected"),
    ("alist_list", "systemKey"),
    ("alist_list", "engineType"),
    ("job_task", "retryReason"),
    ("job_task", "fileRetry"),
    ("job_task_item", "retryReason"),
    ("job_task_item", "lastRetryReason"),
    ("job_task_item", "lastRetryError"),
    ("job_task_item", "lastRetryStatus"),
    ("job_task_item", "retryTaskId"),
    ("job_task_item", "rapidUpload"),
]


def hash_password(passwd):
    salt = secrets.token_hex(16)
    digest = hashlib.pbkdf2_hmac(
        "sha256", passwd.encode("utf-8"), bytes.fromhex(salt), 120000
    ).hex()
    return "pbkdf2_sha256$120000${salt}${digest}".format(salt=salt, digest=digest)


def frozen_config(db_path):
    os.makedirs("data", exist_ok=True)
    with open("data/secret.key", "w", encoding="utf-8") as handle:
        handle.write(SECRET)
    with open("data/config.ini", "w", encoding="utf-8") as handle:
        handle.write("[tao]\npassword = " + PASSWORD + "\n")
    common.config.sysConfig = None
    server = common.config.getConfig()["server"]
    return {"db": {"dbname": db_path}, "server": server}


def run_frozen_init(db_path):
    config = frozen_config(db_path)
    with mock.patch.object(common.sqlBase, "getConfig", lambda: config), mock.patch.object(
        common.config, "getConfig", lambda: config
    ):
        sqlInit.init_sql()


def columns(conn, table):
    return [row[1] for row in conn.execute("pragma table_info(" + table + ")")]


def build_fresh(path):
    if os.path.exists(path):
        os.remove(path)
    sqlite3.connect(path).close()
    run_frozen_init(path)
    conn = sqlite3.connect(path)
    conn.execute(
        "update user_list set passwd=? where userName=?", (hash_password(PASSWORD), "admin")
    )
    conn.commit()
    conn.close()
    return path


def seed(path):
    conn = sqlite3.connect(path)
    conn.execute("insert into job_group (name, sortOrder) values ('Group A', 0)")
    group_id = conn.execute("select id from job_group").fetchone()[0]
    conn.execute(
        "insert into job (enable, remark, srcPath, dstPath, alistId, method, interval, groupId) "
        "values (1, 'demo job', '/src/', '/dst/', 1, 1, 60, ?)",
        (group_id,),
    )
    conn.execute("insert into job_task (jobId, status, runTime) values (1, 2, 1700000000)")
    conn.execute(
        "insert into job_task_item (taskId, srcPath, dstPath, fileName, fileSize, type, status) "
        "values (1, '/src/a.txt', '/dst/a.txt', 'a.txt', 12345, 0, 2)"
    )
    conn.execute(
        "insert into notify (enable, method, params, onlyFailed) values (1, 1, ?, 0)",
        ('{"key":"value"}',),
    )
    conn.execute(
        "insert into storage_mount (engineId, name, driverType, config) values (1, 'local', 'local', '{}')"
    )
    conn.commit()
    conn.close()
    return path


def rollback(path, version, additions):
    """Rewrite a current-shape database into the older shape of `version`."""
    conn = sqlite3.connect(path)
    # Triggers and indexes reference columns that a rollback removes.
    conn.execute("drop trigger if exists clean_job_group")
    conn.execute("drop trigger if exists clean_job_links")
    conn.execute("drop index if exists idx_job_group")
    conn.execute("drop index if exists idx_job_task_item_task")
    conn.execute("drop index if exists idx_job_task_job")
    if version < 241014:
        conn.execute("drop index if exists idx_cache_cloud_parent")
        conn.execute("drop index if exists idx_alist_system_key")
        for table in TABLES_AFTER_240905:
            conn.execute("drop table if exists " + table)
        # The built-in taosync://internal engine only exists from 260716 onwards.
        conn.execute("delete from alist_list where url='taosync://internal'")
        for table, column in UNCONDITIONAL_COLUMNS_AFTER_240905:
            if column in columns(conn, table):
                conn.execute("alter table %s drop column %s" % (table, column))
    for table, column in additions:
        if column in columns(conn, table):
            conn.execute("alter table %s drop column %s" % (table, column))
    if version < 250608:
        # 250608 renamed speed to useCacheT.
        conn.execute("alter table job rename column useCacheT to speed")
    if version < 240813:
        # 240813 replaced the single cron column with the individual fields.
        conn.execute("alter table job add column cron text")
    conn.execute("update user_list set sqlVersion=?", (version,))
    conn.commit()
    conn.close()
    return path


def upgrade_copy(source, target):
    if os.path.exists(target):
        os.remove(target)
    shutil.copyfile(source, target)
    run_frozen_init(target)
    return target


def describe(path):
    conn = sqlite3.connect(path)
    version = conn.execute("select sqlVersion from user_list").fetchone()[0]
    tables = conn.execute(
        "select count(*) from sqlite_master where type='table'"
    ).fetchone()[0]
    job_columns = len(columns(conn, "job"))
    conn.close()
    print("%s: sqlVersion=%s tables=%s jobColumns=%s" % (path, version, tables, job_columns))


if __name__ == "__main__":
    fresh = build_fresh(os.path.join(TESTDATA, "legacy-260718.db"))
    seed(fresh)

    for version, additions in (
        (250608, ADDITIONS_AFTER_250608),
        (240905, ADDITIONS_AFTER_240905),
    ):
        name = "legacy-%d.db" % version
        path = os.path.join(TESTDATA, name)
        shutil.copyfile(fresh, path)
        rollback(path, version, additions)
        upgrade_copy(path, os.path.join(TESTDATA, "legacy-%d-frozen-upgraded.db" % version))

    for path in sorted(
        os.path.join(TESTDATA, name)
        for name in os.listdir(TESTDATA)
        if name.endswith(".db")
    ):
        describe(path)
