"""Sign session cookies with the frozen Tornado implementation.

Run from the repository root in an environment with the frozen requirements:

    python testdata/gen_cookie.py

Output: testdata/cookies.json, consumed by internal/auth and internal/httpapi tests so
the Go implementation is checked against real frozen output instead of a guess.

The script also verifies the reverse direction: it decodes the values the Go tests
produce (testdata/cookies-go.json, written by "go test -run TestWriteGoCookies") and
reports whether the frozen implementation accepts them.
"""

import base64
import json
import os
import sys

REPO_ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
sys.path.insert(0, REPO_ROOT)

from tornado.web import create_signed_value, decode_signed_value  # noqa: E402

TESTDATA = os.path.dirname(os.path.abspath(__file__))

# Fixed inputs shared with the Go tests.
SECRET = "frozen-secret-key-for-cross-version-tests"
STATIC_SECRET = "static-secret"
PAYLOAD = {
    "http": {"id": 1, "userName": "admin", "sv": "0123456789abcdef0123456789abcdef"},
    "https": {"id": 1, "userName": "admin", "sv": "0123456789abcdef0123456789abcdef"},
}
PAYLOAD_NAMES = {"http": "tao_sync", "https": "__Host-tao_sync"}


def sign(secret, name, payload, timestamp=1700000000):
    value = json.dumps(payload)
    return create_signed_value(secret, name, value, version=2, clock=lambda: timestamp).decode()


def main():
    out = {"secret": SECRET, "staticSecret": STATIC_SECRET, "timestamp": 1700000000, "cookies": {}}
    for kind, payload in PAYLOAD.items():
        name = PAYLOAD_NAMES[kind]
        out["cookies"][kind] = {
            "name": name,
            "value": sign(SECRET, name, payload),
            "payload": payload,
        }
    # A cookie signed with a different secret must not verify.
    out["wrongSecretCookie"] = sign("another-secret", "tao_sync", PAYLOAD["http"])

    with open(os.path.join(TESTDATA, "cookies.json"), "w", encoding="utf-8") as handle:
        json.dump(out, handle, indent=2, ensure_ascii=False)
        handle.write("\n")
    print("wrote testdata/cookies.json")

    go_values = os.path.join(TESTDATA, "cookies-go.json")
    if not os.path.exists(go_values):
        print("cookies-go.json missing; run: go test ./internal/auth -run TestWriteGoCookies")
        return
    with open(go_values, encoding="utf-8") as handle:
        produced = json.load(handle)
    failures = 0
    for kind, value in produced.items():
        name = PAYLOAD_NAMES[kind]
        decoded = decode_signed_value(SECRET, name, value, max_age_days=3650)
        if decoded is None:
            print("FROZEN-DECODE-FAIL", kind, value[:60])
            failures += 1
            continue
        payload = json.loads(decoded.decode())
        if payload != PAYLOAD[kind]:
            print("FROZEN-PAYLOAD-DIFF", kind, payload)
            failures += 1
            continue
        fields = value.split("|")
        shown = json.loads(base64.b64decode(fields[4].split(":", 1)[1]).decode())
        print("FROZEN-OK", kind, shown)
    print("reverse direction failures:", failures)


if __name__ == "__main__":
    main()
