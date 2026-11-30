set -e
ROOT="D:/software/Orca/taosync/ts-sync-engine"
TMP="$ROOT/internal/sync/testdata/gitignore-probe"
rm -rf "$TMP"; mkdir -p "$TMP"; cd "$TMP"
git init -q .
git config core.ignorecase false

cat > paths.txt <<'PATHS'
a.log
x/a.log
build/
build/out.txt
x/build/
x/build/out.txt
a/b
a/x/b
a/x/y/b
t.tmp
d/t.tmp
docs/a.md
docs/x/a.md
keep.log
x/keep.log
important.log
x/important.log
sub/
sub/file.txt
cache/
cache/x
a.c
PATHS

while IFS= read -r p; do
  case "$p" in
    */) mkdir -p "$p" ;;
    *) mkdir -p "$(dirname "$p")"; touch "$p" ;;
  esac
done < paths.txt

cat > sets.txt <<'SETS'
*.log
build/
/build
a/**/b
**/*.tmp
docs/*.md
*.log|!keep.log
sub/
*.log|!important.log
cache/**
a.c|!a.c
SETS

OUT="$ROOT/internal/sync/testdata/exclude-golden.txt"
: > "$OUT"
while IFS= read -r set; do
  : > .gitignore
  echo "$set" | tr '|' '\n' > .gitignore
  while IFS= read -r p; do
    q="${p%/}"
    if git check-ignore -q --no-index -- "$q" 2>/dev/null; then r=1; else r=0; fi
    printf '%s\t%s\t%s\n' "$set" "$p" "$r" >> "$OUT"
  done < paths.txt
done < sets.txt
wc -l "$OUT"

# The probe tree is a scratch repository, not a fixture.
rm -rf "$TMP"
