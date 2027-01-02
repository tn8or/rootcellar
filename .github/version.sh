#!/bin/bash
# The version of what is built, for the workflows. It needs the whole history and the tags.
#
#   .github/version.sh release          the version in the file VERSION, which has no tag yet
#   .github/version.sh dev              a build of something else
#   .github/version.sh check <version>  fails if "rootcellar version" does not say what was built
#
# The first two put the number in the variable NUMBER. A build after the release 0.2.0 is
# 0.2.0.57, with the number of the run. It is newer than 0.2.0, and older than 0.2.1 and 0.3.0.
# Before the first release, it is 0.1.57.
#
# Go writes the version in the programs from the tags: v0.2.0, or v0.2.1-0.<time>-<commit> for
# what comes after it. In the folder desktop, which is a module of its own, it only looks at
# tags that begin with desktop/. Those are made here, and are never pushed.
set -euo pipefail

fail() { echo "::error::$1" >&2; exit 1; }
cd "$(dirname "$0")/.."

case ${1-} in
  check)
    expected=$(git describe --tags --exact-match --match 'v[0-9]*' 2> /dev/null || git rev-parse --short=12 HEAD)
    [[ $2 == *"$expected"* && $2 != *dirty* ]] || fail "The program says '$2', and was built from $expected"
    exit
    ;;
  release)
    number=$(tr -d '\r' < VERSION) # Git can write it with CRLF on Windows
    [[ $number =~ ^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$ ]] || fail "VERSION must be as 0.2.0, and is '$number'"
    ! git rev-parse -q --verify "refs/tags/v$number" > /dev/null || fail "$number is released already"
    latest=$(git tag --list 'v[0-9]*' --sort=-version:refname | head -n 1)
    [[ $(printf '%s\n' "${latest:-v0.1.99999}" "v$number" | sort -V | tail -n 1) == "v$number" ]] || fail "$number is not newer than ${latest:-the builds 0.1.N}"
    git tag "v$number"
    ;;
  dev)
    if number=$(git describe --tags --exact-match --match 'v[0-9]*' 2> /dev/null); then
      number=${number#v}
    elif number=$(git describe --tags --abbrev=0 --match 'v[0-9]*' 2> /dev/null); then
      number=${number#v}.$GITHUB_RUN_NUMBER
    else
      number=0.1.$GITHUB_RUN_NUMBER
    fi
    ;;
  *)
    echo "usage: $0 release | dev | check <version>" >&2
    exit 2
    ;;
esac

for tag in $(git tag --list 'v[0-9]*'); do
  git tag --force "desktop/$tag" "$tag^{}" > /dev/null
done
echo "NUMBER=$number" >> "$GITHUB_ENV"
echo "This is version $number"
