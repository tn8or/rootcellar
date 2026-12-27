// SPDX-License-Identifier: MPL-2.0

package code

import (
	"regexp"
	"strings"
	"testing"
)

func TestNew(t *testing.T) {
	for f, look := range map[Format]string{
		{Groups: 2}:                  `^[A-Z2-7]{4}-[A-Z2-7]{4}$`,
		{Groups: 3, LowerCase: true}: `^([a-z2-7]{4}-){2}[a-z2-7]{4}$`,
	} {
		a, b := f.New(), f.New()
		if !regexp.MustCompile(look).MatchString(a) || a == b {
			t.Errorf("%+v gives %q and %q", f, a, b)
		}
		if got := f.Normalize(a); got != a {
			t.Errorf("%q became %q", a, got)
		}
	}
}

func TestNormalize(t *testing.T) {
	const want = "abod-e2fo"
	f := Format{Groups: 2, LowerCase: true}
	for _, typed := range []string{
		"abod-e2fo", "ABOD E2FO", " abode2fo\r\n", "abod\u2014e2fo", "abod\u200be2fo",
		`"abod-e2fo"`, "'abod-e2fo'", "\u201cabod-e2fo\u201d", "\u00ababod-e2fo\u00bb", "`abod-e2fo`",
		"abod-e2fo.", "abod_e2fo", "\u2022 abod-e2fo", "* abod-e2fo", "abod\u00b7e2fo",
		"ab0d-e2f0",
	} {
		if got := f.Normalize(typed); got != want {
			t.Errorf("%q became %q, want %q", typed, got, want)
		}
	}
	// 1 may be an l or an i, so nothing is guessed. What is no code is left as it is.
	for _, typed := range []string{"ab1d-e2fo", "abod-e2f", "abod-e2fo-a", `"some.thing"`, ""} {
		if got := f.Normalize(" " + typed + " "); got != typed {
			t.Errorf("%q became %q", typed, got)
		}
	}
	if got := (Format{Groups: 2}).Normalize(want); got != strings.ToUpper(want) {
		t.Errorf("in upper case: %q", got)
	}
}
