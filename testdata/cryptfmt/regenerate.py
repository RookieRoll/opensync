#!/usr/bin/env python3
"""Rebuild the TSBK v1 interoperability fixtures from the frozen Python codec.

The Python side is authoritative for "Python writes -> Go reads": the committed
ciphertext files under files/ and meta.json are produced here. The Go side then
rewrites go/meta.json and go/files/ via its own writer, and this script verifies
that Python can read the Go artifacts ("Go writes -> Python reads").

Usage (from anywhere):
    python3 testdata/cryptfmt/regenerate.py [--skip-go] [repo-root]

Requires the frozen repository sources (service/storage/backupCipher.py) and the
cryptography package (see README.md for the tested version).
"""

import base64
import hashlib
import io
import json
import os
import sys

PASSPHRASE = "correct horse battery staple 测试 🔒"
SIZES = [0, 1, 15, 4095, 65535, 65536, 65537, 131072, 131073, 200000]
NAMES = ["a.txt", "short", "ümlaut-文件.txt", "x" * 139, "y" * 140, "z" * 300, "名字" * 70]


def payload(size, seed):
    """Deterministic payload shared with the Go tests."""
    out = bytearray()
    value = seed & 0xFFFFFFFF
    while len(out) < size:
        value = (value * 1103515245 + 12345) & 0xFFFFFFFF
        out.extend(value.to_bytes(4, "big"))
    return bytes(out[:size])


def load_codec(repo):
    sys.path.insert(0, repo)
    from service.storage.backupCipher import (  # noqa: E402
        LONG_PREFIX,
        BackupCipher,
        decrypted_size,
        encrypted_size,
    )
    return BackupCipher, encrypted_size, decrypted_size, LONG_PREFIX


def cryptography_version():
    try:
        import cryptography

        return cryptography.__version__
    except ImportError:
        return "missing"


def write_python_fixtures(root, cipher, encrypted_size):
    target = os.path.join(root, "files")
    os.makedirs(target, exist_ok=True)
    manifest = {"passphrase": PASSPHRASE, "cryptography": cryptography_version(), "names": [], "files": []}
    for name in NAMES:
        physical, record = cipher.storage_name(name)
        manifest["names"].append({
            "plain": name,
            "bytes": len(name.encode("utf-8")),
            "physical": physical,
            "record": base64.b64encode(record).decode("ascii") if record is not None else None,
        })
    for size in SIZES:
        data = payload(size, size + 7)
        reader = cipher.encrypt_reader(io.BytesIO(data), len(data))
        blob = b"".join(iter(lambda: reader.read(65536), b""))
        if len(blob) != encrypted_size(size):
            raise SystemExit("encrypted size mismatch for %d bytes" % size)
        relative = "files/%d.tsbk" % size
        with open(os.path.join(root, relative), "wb") as handle:
            handle.write(blob)
        manifest["files"].append({
            "size": size,
            "path": relative,
            "cipher_size": len(blob),
            "plain_sha": hashlib.sha256(data).hexdigest(),
        })
    with open(os.path.join(root, "meta.json"), "w", encoding="utf-8") as handle:
        json.dump(manifest, handle, ensure_ascii=False, indent=1, sort_keys=True)
        handle.write("\n")
    print("python fixtures: %d names, %d files" % (len(NAMES), len(SIZES)))


def regenerate_go(repo):
    import subprocess

    env = dict(os.environ, W4_WRITE_GO_FIXTURES="1")
    completed = subprocess.run(
        ["go", "test", "./internal/cryptfmt/", "-run", "TestWriteGoFixtures", "-count=1"],
        cwd=repo,
        env=env,
        capture_output=True,
        text=True,
    )
    if completed.returncode != 0:
        raise SystemExit("go fixture generation failed:\n%s\n%s" % (completed.stdout, completed.stderr))
    print("go fixtures regenerated")


def verify_go_fixtures(root, cipher, decrypted_size, long_prefix):
    meta_path = os.path.join(root, "go", "meta.json")
    with open(meta_path, encoding="utf-8") as handle:
        meta = json.load(handle)
    names = 0
    for row in meta["names"]:
        physical, record = cipher.storage_name(row["plain"])
        if physical != row["physical"]:
            raise SystemExit("go name mismatch for %r" % row["plain"])
        if row.get("record"):
            side = base64.b64decode(row["record"])
            if physical.lower() != long_prefix + hashlib.sha256(side).hexdigest():
                raise SystemExit("go long-name record digest mismatch for %r" % row["plain"])
            if cipher.decode_record(physical, side) != row["plain"]:
                raise SystemExit("go long-name record does not decode for %r" % row["plain"])
        elif cipher.decode_name(row["physical"], False) != row["plain"]:
            raise SystemExit("go inline name does not decode for %r" % row["plain"])
        names += 1
    files = 0
    for row in meta["files"]:
        with open(os.path.join(root, "go", row["path"]), "rb") as handle:
            blob = handle.read()
        if decrypted_size(len(blob)) != row["size"]:
            raise SystemExit("go ciphertext size mismatch at %d bytes" % row["size"])
        target = io.BytesIO()
        writer = cipher.decrypt_writer(target)
        for offset in range(0, len(blob), 4096):
            writer.write(blob[offset:offset + 4096])
        writer.finish()
        if hashlib.sha256(target.getvalue()).hexdigest() != row["plain_sha"]:
            raise SystemExit("go plaintext mismatch at %d bytes" % row["size"])
        files += 1
    print("python reads go artifacts ok: names=%d files=%d" % (names, files))


def main():
    args = [value for value in sys.argv[1:] if not value.startswith("--")]
    skip_go = "--skip-go" in sys.argv
    default_repo = os.path.dirname(os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
    repo = os.path.abspath(args[0]) if args else default_repo
    root = os.path.join(repo, "testdata", "cryptfmt")
    BackupCipher, encrypted_size, decrypted_size, long_prefix = load_codec(repo)
    version = cryptography_version()
    if version == "missing":
        raise SystemExit(
            "the cryptography package is required to rebuild fixtures; "
            "install a version that provides AES-SIV (tested with 50.0.0) or keep the committed fixtures"
        )
    print("cryptography %s, repo %s" % (version, repo))
    cipher = BackupCipher(PASSPHRASE)
    write_python_fixtures(root, cipher, encrypted_size)
    if skip_go:
        print("go fixtures left untouched (--skip-go)")
        return
    regenerate_go(repo)
    verify_go_fixtures(root, cipher, decrypted_size, long_prefix)


main()
