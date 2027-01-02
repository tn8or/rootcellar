// SPDX-License-Identifier: MPL-2.0

package service

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// inVersion finds the numbers, and the time of the commit that Go puts in the version of a
// program without a number, as in v0.0.0-20270101033000-abcdef123456.
var inVersion = regexp.MustCompile(`^v?(\d+(?:\.\d+)*)(?:-(?:.*\.)?(\d{14})-[0-9a-f]{12})?(?:\+.*)?$`)

func parseVersion(version string) (numbers []int, commit string, ok bool) {
	found := inVersion.FindStringSubmatch(version)
	if found == nil {
		return nil, "", false
	}
	for part := range strings.SplitSeq(found[1], ".") {
		n, err := strconv.Atoi(part)
		if err != nil {
			return nil, "", false
		}
		numbers = append(numbers, n)
	}
	return numbers, found[2], true
}

// Newer tells whether version a is newer than b. If one of them does not tell, it is false. A
// version with a commit is from before the release that it names: after v0.2.0, Go writes
// v0.2.1-0.20270101033000-abcdef123456, and v0.0.0-… before the first release.
func Newer(a, b string) bool {
	numbersA, commitA, okA := parseVersion(a)
	numbersB, commitB, okB := parseVersion(b)
	if !okA || !okB {
		return false
	}
	if order := slices.Compare(numbersA, numbersB); order != 0 {
		return order > 0
	}
	if commitA == "" || commitB == "" {
		return commitA == "" && commitB != ""
	}
	return commitA > commitB
}

// VersionInWords is a version for somebody who knows no commits, or "" if it is not known.
func VersionInWords(version string) string {
	_, commit, ok := parseVersion(version)
	if !ok {
		return version
	}
	if at, err := time.Parse("20060102150405", commit); err == nil {
		return "the version of " + at.Local().Format("2 January 2006 at 15:04")
	}
	return "version " + strings.TrimPrefix(version, "v")
}
