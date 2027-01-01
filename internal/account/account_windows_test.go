// SPDX-License-Identifier: MPL-2.0

package account

import (
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestLookup(t *testing.T) {
	me, err := Current()
	if err != nil {
		t.Fatal(err)
	}
	sid, err := windows.StringToSid(me.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := Lookup(sid); err != nil || got.ID != me.ID || got.Name != me.Name || got.Name == "" || !strings.EqualFold(got.Home, me.Home) {
		t.Errorf("got %+v, %v, want %+v", got, err, me)
	}
	for _, nobody := range []string{"S-1-5-32-544", "S-1-5-21-1-2-3-1001"} { // Administrators, and one that is not there
		sid, err := windows.StringToSid(nobody)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := Lookup(sid); err == nil {
			t.Errorf("%s is %+v", nobody, got)
		}
	}
}
