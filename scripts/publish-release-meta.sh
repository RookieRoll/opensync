#!/usr/bin/env bash
# Publish the three static update manifests the clients verify downloads against.
# The retired build-trust registry pushed these files into a live API endpoint; that
# push is gone, so the published branch is now the only consumer-facing output.
# Fast-forward only. A concurrent winner becomes the base of our next attempt.
set -euo pipefail
delta=${1:-}
receipts_dir=${2:-}
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
git config user.name 'github-actions[bot]'
git config user.email '41898282+github-actions[bot]@users.noreply.github.com'
for attempt in {1..10}; do
  inputs=()
  parent=()
  if git ls-remote --exit-code origin refs/heads/auth > /dev/null; then
    git fetch --quiet --no-tags origin refs/heads/auth
    base=$(git rev-parse FETCH_HEAD)
    parent=(-p "$base")
    for name in auth.json auth-dev.json latest.json; do
      if git cat-file -e "$base:$name" 2>/dev/null; then
        git show "$base:$name" > "$tmp/prev-$name"
        inputs+=("$tmp/prev-$name")
      fi
    done
  elif [[ $? != 2 ]]; then
    exit 1
  fi
  if [[ -n "$delta" && "$delta" != "-" ]]; then
    inputs+=("$delta")
  fi
  split_args=(--probe)
  if [[ -n "$receipts_dir" && -d "$receipts_dir" ]]; then
    split_args+=(--receipts "$receipts_dir")
  fi
  go run ./cmd/opensync-release split "${split_args[@]}" "$tmp/auth.json" "$tmp/auth-dev.json" "$tmp/latest.json" ${inputs[@]+"${inputs[@]}"}
  auth_json=$(git hash-object -w "$tmp/auth.json")
  dev_json=$(git hash-object -w "$tmp/auth-dev.json")
  latest_json=$(git hash-object -w "$tmp/latest.json")
  tree=$(printf '100644 blob %s\tauth-dev.json\n100644 blob %s\tauth.json\n100644 blob %s\tlatest.json\n' \
    "$dev_json" "$auth_json" "$latest_json" | git mktree)
  if [[ -n "${base:-}" && $(git rev-parse "$base^{tree}") == "$tree" ]]; then
    revision=$base
  else
    revision=$(git commit-tree "$tree" "${parent[@]}" -m "Publish update metadata: $GITHUB_RUN_ID/$GITHUB_RUN_ATTEMPT")
    if ! git push origin "$revision:refs/heads/auth"; then
      sleep "$attempt"
      continue
    fi
  fi
  echo "revision=$revision" >> "$GITHUB_OUTPUT"
  exit 0
done
echo 'Could not fast-forward the update metadata branch after repeated attempts' >&2
exit 1
