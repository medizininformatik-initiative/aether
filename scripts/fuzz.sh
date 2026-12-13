#!/usr/bin/env bash
# Finds the fuzz targets in all packages and runs one target in its package.
#
#   fuzz.sh list                      print "<package dir>\t<target>" for each target
#   fuzz.sh run <target> [fuzztime]   fuzz the target in each package that has it
#
# go test accepts one package and one target for each -fuzz call, so the caller
# runs one target at a time.
set -euo pipefail

list_targets() {
  # The search skips scripts/, where a test holds a fuzz target as sample text.
  { grep -rE '^func Fuzz[A-Za-z0-9_]*\(' --include='*_test.go' cmd internal tests 2>/dev/null || true; } |
    sed -E 's#^(.*)/[^/:]+:func (Fuzz[A-Za-z0-9_]*)\(.*$#./\1\t\2#' |
    LC_ALL=C sort -u
}

case "${1:-}" in
list)
  list_targets
  ;;
run)
  target="${2:-}"
  fuzztime="${3:-60s}"
  if [ -z "$target" ]; then
    echo "usage: fuzz.sh run <target> [fuzztime]" >&2
    exit 2
  fi
  dirs=$(list_targets | awk -F'\t' -v t="$target" '$2 == t { print $1 }')
  if [ -z "$dirs" ]; then
    echo "no fuzz target named $target" >&2
    exit 1
  fi
  status=0
  for dir in $dirs; do
    go test "$dir" -run="^$target\$" -fuzz="^$target\$" -fuzztime="$fuzztime" || status=1
  done
  exit $status
  ;;
*)
  echo "usage: fuzz.sh list | run <target> [fuzztime]" >&2
  exit 2
  ;;
esac
