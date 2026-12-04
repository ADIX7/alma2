#!/bin/sh
# POSIX fixture-only rehearsal: no real dotfiles or configured shell commands.
set -eu
project=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
sandbox=$(mktemp -d)
trap 'rm -rf "$sandbox"' EXIT HUP INT TERM
for dir in home config/alma data repository/mod/editor repository/mod/folder repository/mod/scratch target work bin; do
  mkdir -p "$sandbox/$dir"
done
cp "$project/internal/e2e/testdata/repository.yml" "$sandbox/config/alma/repository.yml"
cp "$project/internal/e2e/testdata/mod/.alma.yml" "$sandbox/repository/mod/.alma.yml"
printf 'editor\n' > "$sandbox/repository/mod/editor/config"
printf 'child\n' > "$sandbox/repository/mod/folder/child"
printf 'excluded\n' > "$sandbox/repository/mod/scratch/skip"
printf 'unmapped\n' > "$sandbox/repository/mod/unmapped"
printf '# Fixture README\n' > "$sandbox/repository/mod/README.md"
go build -o "$sandbox/bin/alma" "$project/cmd/alma"
run() (
  cd "$sandbox/work"
  env -i HOME="$sandbox/home" XDG_CONFIG_HOME="$sandbox/config" XDG_DATA_HOME="$sandbox/data" \
    ALMA_CONFIG="$sandbox/config" ALMA_APP_DATA="$sandbox/data" ALMA_WORKDIR="$sandbox/work" \
    PATH="$sandbox/bin" "$sandbox/bin/alma" "$@"
)
run ls
run ls fixtures
run info fixtures
run readme fixtures mod
run link fixtures mod --dry-run
if test -e "$sandbox/data/alma" || test -e "$sandbox/target/renamed"; then
  echo 'dry run wrote to sandbox' >&2
  exit 1
fi
run link fixtures mod
for name in renamed/config mapped-folder unmapped; do
  test -L "$sandbox/target/$name" || { echo "missing symlink: $name" >&2; exit 1; }
done
test ! -e "$sandbox/target/scratch"
test ! -e "$sandbox/target/README.md"
test ! -e "$sandbox/target/.alma.yml"
test "$(find "$sandbox/data/alma/history-v1" -name '*.yml' | wc -l)" -eq 1
repeat=$(run link fixtures mod)
printf '%s\n' "$repeat"
test "$(printf '%s\n' "$repeat" | grep -c 'Item already exists:')" -eq 3
# Force replaces files and symbolic links, but never a directory: that needs
# --force-dirs. Replacements are reported apart from ordinary links.
rm "$sandbox/target/unmapped"
printf 'local content\n' > "$sandbox/target/unmapped"
rm "$sandbox/target/renamed/config"
ln -s "$sandbox/repository/mod/unmapped" "$sandbox/target/renamed/config"
rm "$sandbox/target/mapped-folder"
mkdir -p "$sandbox/target/mapped-folder"
printf 'stale\n' > "$sandbox/target/mapped-folder/stale"
conflicted=$(run link fixtures mod)
test "$(printf '%s\n' "$conflicted" | grep -c 'Item already exists:')" -eq 3
test "$(cat "$sandbox/target/unmapped")" = 'local content'
test -f "$sandbox/target/mapped-folder/stale"
forced=$(run link fixtures mod --force)
printf '%s\n' "$forced"
test "$(printf '%s\n' "$forced" | grep -c 'Overwritten file:')" -eq 1
test "$(printf '%s\n' "$forced" | grep -c 'Overwritten symlink:')" -eq 1
test "$(printf '%s\n' "$forced" | grep -c 'Item already exists:')" -eq 1
test -L "$sandbox/target/unmapped"
test -L "$sandbox/target/renamed/config"
test -f "$sandbox/target/mapped-folder/stale"
forcedirs=$(run link fixtures mod --force-dirs)
printf '%s\n' "$forcedirs"
test "$(printf '%s\n' "$forcedirs" | grep -c 'Overwritten directory:')" -eq 1
test "$(printf '%s\n' "$forcedirs" | grep -c 'Already linked:')" -eq 2
test -L "$sandbox/target/mapped-folder"
test ! -e "$sandbox/target/mapped-folder/stale"
already=$(run link fixtures mod --force)
test "$(printf '%s\n' "$already" | grep -c 'Already linked:')" -eq 3
test "$(printf '%s\n' "$already" | grep -c 'Overwritten' || true)" -eq 0
# A destination inside its own module stops the whole run before any write.
mkdir -p "$sandbox/repository/guard"
printf 'platforms:\n  - platform: default\n    links:\n      - {source: file, target: "%s/file-link"}\n' "$sandbox/repository/guard" > "$sandbox/repository/guard/.alma.yml"
printf 'guard payload\n' > "$sandbox/repository/guard/file"
if run link fixtures guard --force-dirs > "$sandbox/guard.out" 2>&1; then
  echo 'overlapping destination accepted' >&2
  cat "$sandbox/guard.out" >&2
  exit 1
fi
grep -q 'overlaps module source' "$sandbox/guard.out"
test "$(cat "$sandbox/repository/guard/file")" = 'guard payload'
test ! -e "$sandbox/repository/guard/file-link"
test ! -e "$sandbox/target/file-link"
# A quoted home-only YAML target stays inside the disposable home.
mkdir -p "$sandbox/repository/home-mod"
printf 'platforms:\n  - platform: default\n    target: "~"\n    links:\n      - {source: "space file", target: "space dir/file"}\n' > "$sandbox/repository/home-mod/.alma.yml"
printf 'home payload\n' > "$sandbox/repository/home-mod/home-only"
printf 'spaced payload\n' > "$sandbox/repository/home-mod/space file"
run link fixtures home-mod --dry-run
test ! -e "$sandbox/home/home-only"
test ! -e "$sandbox/home/space dir"
run link fixtures home-mod
test -L "$sandbox/home/home-only"
test -L "$sandbox/home/space dir/file"
test "$(find "$sandbox/data/alma/history-v1" -name '*.yml' | wc -l)" -eq 2
echo 'Fixture rehearsal passed; sandbox removed on exit.'
