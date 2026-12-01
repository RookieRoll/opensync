> **prerun, superseded** — 生成于候选 SHA `237876c`，早于当前候选 HEAD；数字仅作对比，
> 最终结果见 `doc/candidate-report.md` §5 与 `doc/candidate-todo.md`。

# Candidate evidence: `237876c`

Generated 2026-11-30T06:17:22Z by `scripts/candidate-evidence.sh` (script sha256 `7ef181d5898c4ce2...`).

- Branch: `jusda-cd-d-qinhao/ts-candidate`
- Candidate SHA: `237876cecda3ecdb09196bfde55160ca110f6b82`
- Version stamped into binaries: `v0.5.3-dev-test-build6`
- Tracked files dirty at start: no
- Source tree unchanged by this run: true
- Host: MINGW64_NT-10.0-22631 3.6.10-5a1665c8.x86_64 x86_64, 6 CPUs, CD-VDI-G1704050
- Toolchain: go1.27.4, node v26.10.0, npm 12.2.2

## Build artifacts

| Kind | Target | Bytes | SHA-256 |
|---|---|---:|---|
| main | `darwin-amd64` | 12331088 | `a6f5bb5c37ec753d...` |
| main | `darwin-arm64` | 11671026 | `373d130160e392bd...` |
| main | `linux-386` | 11833504 | `cbdeba3fba6d4af8...` |
| main | `linux-amd64` | 12267680 | `c8cfaaf3a578833a...` |
| main | `linux-arm-v6` | 12255392 | `12cdddb2fa9feff3...` |
| main | `linux-arm-v7` | 12124320 | `7b30495efbc20d16...` |
| main | `linux-arm64` | 11600032 | `f352b2a27bf18931...` |
| main | `linux-ppc64le` | 12124320 | `0caf00c22f8591db...` |
| main | `linux-s390x` | 12910752 | `8aab9a986374adcf...` |
| main | `windows-amd64` | 12364800 | `6f5fca1bd12a294b...` |
| main | `windows-arm64` | 11458048 | `7aa0c346b601a350...` |
| api | `linux/amd64` | 12521632 | `7c11e644ebf8ba0f...` |
| api | `windows/amd64` | 12627456 | `3149979d4115fd8c...` |
| api | `darwin/arm64` | 11901634 | `7a88145d201f4ad9...` |
| web-dist | `whole-dist` | 1121468 | `22a01636278e26bd...` |
| main-placeholder | `host` | 12364800 | `ce80c350fd774f27...` |
| main-embedded | `host` | 13473280 | `4bf84aa1f379e00c...` |

## Frontend dist

17 files, 1121468 bytes.

Whole-dist digest: `22a01636278e26bd20f3e0441a5e20da6ddc29743ef20f3cf0c9f695939715c7`

The digest is the SHA-256 of the sorted per-file `<sha256>  <path>` lines, so changing any single file changes it.

## Tests

| Suite | Packages ok | Packages failed | Cases | Failed | Skipped | Seconds | Result |
|---|---:|---:|---:|---:|---:|---:|---|
| go | 13 | 0 | 135 | 0 | 3 | 33 | pass |
| npm | 10 | 0 | 41 | 0 | 0 | 0 | pass |

## Entry-point smokes

| Entry | Check | Expected | Actual | Result | Note |
|---|---|---|---|---|---|
| web | GET / | 200 + no-store | 000000 + none | fail | embedded dist |
| web | GET /index.html | 200 + no-store | 000000 + none | fail |  |
| web | GET /assets/index-B-QwMTQa.js | 200 | 000000 | fail | real dist asset |
| web | GET /assets/missing-candidate-probe.js | 404, no SPA fallback | 000000 | fail |  |
| desktop | GET / (product boots) | 200 | 000000 | fail | windows/amd64 product |
| desktop | POST /svr/noAuth/login | code 200 | code none | fail | admin / temp password |
| apiServer | GET /health | 200 status=ok | 000000  | fail |  |
| apiServer | GET /v1/stats | 200 JSON totals | 000000  | fail |  |
| apiServer | GET /latest.json | 200 manifest JSON | 000000 | fail | empty registry on a fresh data dir |
| docker | docker build / container | n/a | not run | excluded | 排除，见业主决定：远程 docker 引擎、容器端口本机不可达 |

## Results

8 failure(s):

- web: GET / was 000000 cache-control 'none'
- web: GET /index.html was 000000 cache-control 'none'
- web: real asset /assets/index-B-QwMTQa.js was 000000
- web: missing asset returned 000000, expected 404
- desktop: login returned code none
- apiServer: /health was 000000 ''
- apiServer: /v1/stats was 000000 ''
- apiServer: /latest.json was 000000

## Excluded: Docker

Docker image build and the container smoke are **excluded by owner decision** - 排除，见业主决定.
The configured daemon is a remote engine and container ports are not reachable from this host,
so neither `docker build` nor a container smoke is meaningful here. They must be verified on a
runner with a local daemon before release; this manifest does not stand in for that check.

## Reproducibility

Two things are easy to conflate, so they are separated here:

1. **Same machine, same toolchain, same commit - reproducible.** Two runs of this script on the
   same commit produce byte-identical binaries: the build pins `-trimpath`, the version comes from
   `-ldflags` rather than the VCS, and no source file carries a timestamp. `--compare <run.json>`
   appends the per-artifact digest comparison for exactly this check.
2. **Different machine or toolchain - NOT guaranteed.** The Go linker embeds toolchain-dependent
   build IDs and the `go` directive only fixes the language version, not the patch release. A
   digest match across machines is a bonus, not a promise; treat a mismatch as expected and compare
   behaviour (tests, smokes) instead. The npm/vite half additionally embeds content hashes that
   are stable per lockfile but not across `npm` major versions.

This manifest therefore claims only category 1. Cross-machine reproducibility is unproven.
