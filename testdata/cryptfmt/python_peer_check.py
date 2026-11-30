"""Verify Go-written cryptfmt artifacts with the frozen Python codec.

Usage (run from outside the repository with an isolated interpreter):
    python testdata/cryptfmt/python_peer_check.py <repo-root> <go-v1.json>

Covers the Go writes / Python reads direction of the TSBK v1 format: names,
long-name side records, size math and file ciphertext, including the empty file
and the 64 KiB record boundaries.
"""

import base64
import hashlib
import io
import json
import sys


def main():
    repo, fixture = sys.argv[1], sys.argv[2]
    sys.path.insert(0, repo)
    from service.storage.backupCipher import (  # noqa: E402
        LONG_PREFIX,
        BackupCipher,
        decrypted_size,
        encrypted_size,
    )

    with open(fixture, encoding="utf-8") as handle:
        data = json.load(handle)
    cipher = BackupCipher(data["passphrase"])
    checked = 0
    for row in data["names"]:
        physical, record = cipher.storage_name(row["plain"])
        assert physical == row["physical"], (physical, row["physical"])
        if "record" in row:
            side = base64.b64decode(row["record"])
            assert physical.lower() == LONG_PREFIX + hashlib.sha256(side).hexdigest()
            assert cipher.decode_record(physical, side) == row["plain"]
        else:
            assert cipher.decode_name(row["physical"], False) == row["plain"]
        checked += 1
    files = 0
    for row in data["files"]:
        blob = base64.b64decode(row["cipher_b64"])
        assert len(blob) == encrypted_size(row["size"]), (len(blob), row["size"])
        assert decrypted_size(len(blob)) == row["size"]
        target = io.BytesIO()
        writer = cipher.decrypt_writer(target)
        for offset in range(0, len(blob), 4096):
            writer.write(blob[offset:offset + 4096])
        writer.finish()
        assert hashlib.sha256(target.getvalue()).hexdigest() == row["plain_sha"], row["size"]
        files += 1
    print("python peer check ok: names=%d files=%d" % (checked, files))


main()
