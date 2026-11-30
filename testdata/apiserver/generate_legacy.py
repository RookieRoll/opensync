"""Generates the legacy databases the Go tests must keep reading.

The fixture is produced with the frozen Python implementation (commit 4c5c658b):
  * manifest bytes come from apiServer/trust_manifest.py;
  * the trust.db schema and upsert statements are copied verbatim from
    apiServer/trust.py snapshot(), minus the published_at column, so the fixture is
    the oldest registry shape the Go service has to read;
  * the statistics row is read back with the frozen int(text) conversion.

apiServer/trust.py itself cannot be imported here because this sandbox has no
tornado, so the statements are executed directly with sqlite3.

Run from the repository root:  python testdata/apiserver/generate_legacy.py
"""
import json
import sqlite3
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT))

import apiServer.trust_manifest as tm  # noqa: E402

OUTPUT = Path(__file__).resolve().parent

STABLE_OLD = ('v0.5.1', 'linux-amd64', 'a' * 64)
STABLE_A = ('v0.5.2', 'linux-amd64', 'b' * 64)
STABLE_B = ('v0.5.2', 'windows-amd64', 'c' * 64)
DEV_A = ('v0.5.3-dev-build1', 'linux-amd64', 'd' * 64)
DEV_B = ('v0.5.3-beta.1', 'linux-amd64', 'e' * 64)

DOWNLOAD_SOURCES = {
    'stable': [
        {
            'id': 'github',
            'name': 'GitHub Release',
            'labels': {'zh-CN': 'GitHub Release', 'en': 'GitHub Release'},
            'urlTemplate': 'https://github.com/dr34m-cn/taosync/releases/download/{version}/{filename}',
        },
        {
            'id': 'r2',
            'name': 'Cloudflare R2',
            'labels': {'zh-CN': 'Cloudflare R2', 'en': 'Cloudflare R2'},
            'urlTemplate': 'https://cdn.20240303.xyz/taosync-release/{version}/{filename}',
        },
        {
            'id': 'mirror',
            'name': 'Custom Mirror',
            'labels': {'zh-CN': '备用镜像', 'en': 'Backup Mirror'},
            'urlTemplate': 'https://mirror.example.com/releases/{version}/{filename}',
        },
    ],
    'dev': [
        {
            'id': 'r2',
            'name': 'Cloudflare R2',
            'urlTemplate': 'https://cdn.20240303.xyz/taosync-release/dev/{version}/{filename}',
        },
    ],
}

# v0.5.1 never reached R2; the dev builds were uploaded to R2 only.
VERSION_SOURCES = {
    'v0.5.1': ['github'],
    'v0.5.2': ['github', 'r2', 'mirror'],
    'v0.5.3-dev-build1': ['r2'],
    'v0.5.3-beta.1': [],
}

# Larger than 2**64-1: the Go reader must not clamp or lose digits.
LEGACY_FILES = '123456789012345678901234567890'
LEGACY_BYTES = '98765432109876543210987654321098765'


def build_trust_database(path):
    payload = tm.encode_manifest(
        [STABLE_OLD, STABLE_A, STABLE_B, DEV_A, DEV_B],
        download_sources=DOWNLOAD_SOURCES,
        version_sources=VERSION_SOURCES,
    )
    if path.exists():
        path.unlink()
    with sqlite3.connect(path) as db:
        db.execute('CREATE TABLE builds (version TEXT, arch TEXT, sha256 TEXT, '
                   'UNIQUE(version, arch, sha256))')
        db.execute('CREATE TABLE metadata (key TEXT PRIMARY KEY, value TEXT)')
        db.executemany('INSERT INTO builds (version, arch, sha256) VALUES (?, ?, ?)',
                       [row[:3] for row in tm.parse_builds(payload)])
        db.execute('INSERT INTO metadata (key, value) VALUES (?, ?)',
                   ('download_sources', json.dumps(DOWNLOAD_SOURCES, ensure_ascii=False)))
        db.execute('INSERT INTO metadata (key, value) VALUES (?, ?)',
                   ('version_sources', json.dumps(VERSION_SOURCES, ensure_ascii=False)))
    return payload


def build_stats_database(path):
    if path.exists():
        path.unlink()
    with sqlite3.connect(path) as db:
        db.execute('CREATE TABLE totals (id INTEGER PRIMARY KEY CHECK(id=1), '
                   'files TEXT NOT NULL, bytes TEXT NOT NULL)')
        db.execute('INSERT INTO totals VALUES (1, ?, ?)', (LEGACY_FILES, LEGACY_BYTES))
    with sqlite3.connect(path) as db:
        files, size = db.execute('SELECT files, bytes FROM totals WHERE id=1').fetchone()
    assert (int(files), int(size)) == (int(LEGACY_FILES), int(LEGACY_BYTES))
    assert int(size) > 2 ** 64 - 1
    return int(files), int(size)


def main():
    payload = build_trust_database(OUTPUT / 'legacy-trust.db')
    totals = build_stats_database(OUTPUT / 'legacy-sync-stats.db')
    print('trust.db bytes:', len(payload))
    print('stable entries:', len(tm.split_builds(tm.parse_builds(payload))[0]))
    print('latest version:', tm.split_builds(tm.parse_builds(payload))[2])
    print('legacy totals:', totals)


if __name__ == '__main__':
    main()
