#!/bin/bash
# Runs the tests of a package in parts, each on a computer of its own, and checks that
# together they have run all of them.
#
#   .github/test-part.sh run <package> <part> <parts> <output folder>
#   .github/test-part.sh check <output folder>...
#
# A part has every n-th test in the order of the files, as tests that take long are often
# next to each other. The output folder gets the names of all tests, and of those that ran.
set -euo pipefail

case ${1-} in
  run)
    package=$2 part=$3 parts=$4 out=$5
    mkdir -p "$out"
    go test -list . "$package" | tr -d '\r' | grep -E '^(Test|Example|Fuzz)' > "$out/all"
    mine=$(awk -v part="$part" -v parts="$parts" 'NR % parts == part % parts' "$out/all" | paste -sd '|' -)
    [[ -n $mine ]] || { echo "part $part of $parts has no tests" >&2; exit 1; }
    go test -count=1 -v -timeout 20m -run "^($mine)\$" "$package" | tee "$out/log"
    tr -d '\r' < "$out/log" | sed -nE 's/^=== RUN +([^/ ]+)$/\1/p' | sort -u > "$out/ran"
    rm "$out/log"
    ;;
  check)
    shift
    all=$(sort -u "${@/%//all}")
    ran=$(sort -u "${@/%//ran}")
    missing=$(comm -23 <(echo "$all") <(echo "$ran"))
    if [[ -n $missing ]]; then
      echo "::error::These tests are in no part:" $missing
      exit 1
    fi
    echo "$(wc -l <<< "$all") tests have run, in $# parts"
    ;;
  *)
    echo "usage: $0 run <package> <part> <parts> <output folder> | check <output folder>..." >&2
    exit 2
    ;;
esac
