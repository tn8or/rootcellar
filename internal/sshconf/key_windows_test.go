// SPDX-License-Identifier: MPL-2.0

package sshconf

import (
	"path/filepath"
	"slices"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestKeyAccessList(t *testing.T) {
	made, set := Files{Dir: t.TempDir()}, Files{Dir: t.TempDir()}
	if _, err := made.EnsureKey(); err != nil {
		t.Fatal(err)
	}
	key, err := made.PrivateKey()
	if err != nil {
		t.Fatal(err)
	}
	if err := set.SetPrivateKey(key); err != nil {
		t.Fatal(err)
	}
	t.Run("made", func(t *testing.T) { testAccessList(t, made) })
	t.Run("set", func(t *testing.T) { testAccessList(t, set) })
}

func testAccessList(t *testing.T, f Files) {
	sd, err := windows.GetNamedSecurityInfo(filepath.Join(f.Dir, keyFile), windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	control, _, err := sd.Control()
	if err != nil {
		t.Fatal(err)
	}
	if control&windows.SE_DACL_PROTECTED == 0 {
		t.Error("the access list is inherited")
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for i := range uint32(dacl.AceCount) {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil {
			t.Fatal(err)
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			t.Errorf("entry %d does not grant access", i)
		}
		got = append(got, (*windows.SID)(unsafe.Pointer(&ace.SidStart)).String())
	}

	me, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	system, err := windows.CreateWellKnownSid(windows.WinLocalSystemSid)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{me.User.Sid.String(), system.String()}
	slices.Sort(want)
	want = slices.Compact(want)
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("access for %v, want %v", got, want)
	}
}
