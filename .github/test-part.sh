#!/bin/bash
# Runs the tests of a package in parts, each on a computer of its own, and checks that
# together they have run all of them.
#
#   .github/test-part.sh choose <package> <part> <parts> <output folder>
#   .github/test-part.sh ran <part> <output of go test -v> <output folder>
#   .github/test-part.sh check <folder with the output of all parts>
#
# A part has every n-th test in the order of the files, as tests that take long are often
# next to each other. "choose" writes what "go test -run" needs for it to the file chosen, so
# that another shell can run them. The output folder gets the names of all tests, and of
# those that ran.
set -euo pipefail

case ${1-} in
  choose)
    package=$2 part=$3 parts=$4 out=$5
    mkdir -p "$out"
    go test -list . "$package" | tr -d '\r' | grep -E '^(Test|Example|Fuzz)' > "$out/all-$part"
    mine=$(awk -v part="$part" -v parts="$parts" 'NR % parts == part % parts' "$out/all-$part" | paste -sd '|' -)
    [[ -n $mine ]] || { echo "part $part of $parts has no tests" >&2; exit 1; }
    echo "^($mine)\$" > "$out/chosen"
    ;;
  ran)
    part=$2 log=$3 out=$4
    tr -d '\r' < "$log" | sed -nE 's/^=== RUN +([^/ ]+)$/\1/p' | sort -u > "$out/ran-$part"
    [[ -s $out/ran-$part ]] || { echo "part $part has run no tests" >&2; exit 1; }
    ;;
  check)
    all=$(sort -u "$2"/all-*)
    ran=$(sort -u "$2"/ran-*)
    missing=$(comm -23 <(echo "$all") <(echo "$ran"))
    if [[ -n $missing ]]; then
      echo "::error::These tests are in no part:" $missing
      exit 1
    fi
    echo "$(wc -l <<< "$all") tests have run"
    ;;
  *)
    echo "usage: $0 choose <package> <part> <parts> <output folder> | ran <part> <log> <output folder> | check <folder>" >&2
    exit 2
    ;;
esac
