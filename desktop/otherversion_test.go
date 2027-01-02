// SPDX-License-Identifier: MPL-2.0

package main

import (
	"strings"
	"testing"
	"time"
)

func TestMakeWay(t *testing.T) {
	for name, test := range map[string]struct {
		own   string
		other *otherApp
		yes   bool
		asked bool
		quits bool
	}{
		"nothing runs":            {own: "0.1.41"},
		"the same version":        {own: "0.1.41", other: &otherApp{version: "0.1.41"}, yes: true},
		"an older one":            {own: "0.1.41", other: &otherApp{version: "0.1.37"}, yes: true, asked: true, quits: true},
		"a newer one":             {own: "0.1.41", other: &otherApp{version: "0.1.50"}, yes: true, asked: true, quits: true},
		"one without a version":   {own: "0.1.41", other: &otherApp{}, yes: true, asked: true, quits: true},
		"the person keeps it":     {own: "0.1.41", other: &otherApp{version: "0.1.37"}, asked: true},
		"this one has no version": {other: &otherApp{version: "0.1.37"}, yes: true},
	} {
		t.Run(name, func(t *testing.T) {
			asked, quits := false, false
			if test.other != nil {
				test.other.quit = func(time.Duration) bool { quits = true; return true }
			}
			makeWay(test.own, test.other, func(question, quit, keep string) bool { asked = true; return test.yes })
			if asked != test.asked || quits != test.quits {
				t.Errorf("asked %v and quit %v, want %v and %v", asked, quits, test.asked, test.quits)
			}
		})
	}
}

func TestOtherQuestion(t *testing.T) {
	question, button := otherQuestion("0.1.41", "0.1.37", "darwin")
	if !strings.Contains(question, "as version 0.1.37, and this is version 0.1.41") || button != "Quit version 0.1.37" || strings.Contains(question, "not saved") {
		t.Errorf("%q, %q", question, button)
	}
	if question, _ := otherQuestion("0.1.41", "0.1.37", "windows"); !strings.Contains(question, "not saved there are lost") {
		t.Errorf("%q", question)
	}
	if question, button := otherQuestion("0.1.41", "", "darwin"); strings.Contains(question, "version  ") || button != "Quit the other version" {
		t.Errorf("%q, %q", question, button)
	}
}

// soon waits until it is true, and tells if it was before too long.
func soon(is func() bool) bool {
	for begin := time.Now(); time.Since(begin) < 30*time.Second; time.Sleep(100 * time.Millisecond) {
		if is() {
			return true
		}
	}
	return false
}
