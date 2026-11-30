"""Regenerate the synthetic release fixtures under testdata/release/.

The archives are tiny stand-ins for the real release assets: only the executable
member matters, because the checksum covers the extracted program. Payloads are
deterministic so a regenerated fixture produces the same digests.

    python scripts/release-fixtures.py
"""
import io
import json
import tarfile
import zipfile
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
OUT = ROOT / 'testdata' / 'release'
VERSION = 'v0.5.2'


def payload(name):
    return ('TaoSync synthetic release payload for %s\n' % name).encode('utf-8') * 32


def write_zip(path, member, data):
    with zipfile.ZipFile(path, 'w', zipfile.ZIP_STORED) as archive:
        info = zipfile.ZipInfo(member, date_time=(2026, 11, 28, 0, 0, 0))
        info.external_attr = 0o755 << 16
        archive.writestr(info, data)


def write_tar(path, member, data):
    with tarfile.open(path, 'w:gz') as archive:
        info = tarfile.TarInfo(member)
        info.size = len(data)
        info.mode = 0o755
        info.mtime = 1764288000
        archive.addfile(info, io.BytesIO(data))


def main():
    archives = OUT / 'dist'
    archives.mkdir(parents=True, exist_ok=True)
    for stale in archives.iterdir():
        stale.unlink()
    write_zip(archives / ('taoSync-%s-windows-amd64.zip' % VERSION), 'taoSync.exe', payload('windows-amd64'))
    write_zip(archives / ('taoSync-%s-linux-StaticX-amd64.zip' % VERSION), 'taoSync', payload('linux-StaticX-amd64'))
    write_tar(archives / ('taoSync-%s-darwin-arm64.tar.gz' % VERSION), './taoSync', payload('darwin-arm64'))
    write_tar(archives / ('taoSync-%s-linux-arm-v7.tar.gz' % VERSION), 'taoSync', payload('linux-arm-v7'))
    (archives / ('taoSync-%s-android-debug.apk' % VERSION)).write_bytes(payload('android'))

    # The mixed historical manifest the frozen upgrade path has to migrate.
    manifests = OUT / 'manifests'
    manifests.mkdir(parents=True, exist_ok=True)
    legacy = {
        'schema': 1,
        'entries': [
            {'version': 'v0.5.1-dev-test-build3', 'arch': 'linux-amd64', 'sha256': '1' * 64},
            {'version': 'v0.5.1-pre-build0', 'arch': 'linux-amd64', 'sha256': '2' * 64},
            {'version': 'v0.5.0', 'arch': 'linux-amd64', 'sha256': '3' * 64},
            {'version': 'v0.5.1', 'arch': 'linux-amd64', 'sha256': '4' * 64},
        ],
        'publishedAt': {
            'v0.5.1-dev-test-build3/linux-amd64/' + '1' * 64: '2026-11-20T01:00:00Z',
            'v0.5.1-pre-build0/linux-amd64/' + '2' * 64: '2026-11-21T01:00:00Z',
            'v0.5.0/linux-amd64/' + '3' * 64: '2026-11-18T01:00:00Z',
            'v0.5.1/linux-amd64/' + '4' * 64: '2026-11-22T01:00:00Z',
        },
        'versionSources': {
            'v0.5.1': ['github'],
            'v0.5.0': ['github'],
            'v0.5.1-pre-build0': ['r2'],
            'v0.5.1-dev-test-build3': ['r2'],
        },
    }
    delta = {
        'schema': 1,
        'entries': [
            {'version': 'v0.5.2', 'arch': 'linux-amd64', 'sha256': '5' * 64},
            {'version': 'v0.5.2', 'arch': 'windows-amd64', 'sha256': '6' * 64},
        ],
        'publishedAt': {
            'v0.5.2/linux-amd64/' + '5' * 64: '2026-11-27T01:00:00Z',
            'v0.5.2/windows-amd64/' + '6' * 64: '2026-11-27T01:00:00Z',
        },
    }
    (manifests / 'legacy.json').write_text(json.dumps(legacy, indent=2) + '\n', encoding='utf-8')
    (manifests / 'delta.json').write_text(json.dumps(delta, indent=2) + '\n', encoding='utf-8')

    receipts = OUT / 'receipts'
    receipts.mkdir(parents=True, exist_ok=True)
    for stale in receipts.iterdir():
        stale.unlink()
    (receipts / 'receipt-github.json').write_text(
        json.dumps({'source': 'github', 'version': 'v0.5.2'}, indent=2) + '\n', encoding='utf-8')
    (receipts / 'receipt-r2.json').write_text(
        json.dumps({'source': 'r2', 'version': 'v0.5.2', 'presentVersions': ['v0.5.2', 'v0.5.1-pre-build0']},
                   indent=2) + '\n', encoding='utf-8')


def case_fixtures():
    """Archives whose executable member is the lowercase name build-go.sh emits."""
    out = OUT / 'dist-case'
    out.mkdir(parents=True, exist_ok=True)
    for stale in out.iterdir():
        stale.unlink()
    write_zip(out / ('taoSync-%s-windows-amd64.zip' % VERSION), 'taosync.exe', payload('windows-amd64'))
    write_tar(out / ('taoSync-%s-linux-amd64.tar.gz' % VERSION), 'taosync', payload('linux-amd64'))
    (out / ('taoSync-%s-android-debug.apk' % VERSION)).write_bytes(payload('android'))


if __name__ == '__main__':
    main()
    case_fixtures()
