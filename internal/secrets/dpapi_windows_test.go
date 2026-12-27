// SPDX-License-Identifier: MPL-2.0

package secrets

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestFileIsEncrypted(t *testing.T) {
	dir := t.TempDir()
	s := Default(dir)
	secret := unmistakable()
	set(t, s, RepoKey, secret)
	path := filepath.Join(dir, RepoKey)
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(b, []byte(secret)) {
		t.Error("the file holds the secret in plain text")
	}

	b[len(b)/2] ^= 1
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(RepoKey); err == nil || errors.Is(err, ErrNotFound) || strings.Contains(err.Error(), secret) {
		t.Errorf("Get from a damaged file: %v", err)
	}
}

func TestFileAccessList(t *testing.T) {
	dir := t.TempDir()
	set(t, Default(dir), RepoKey, "secret")
	sd, err := windows.GetNamedSecurityInfo(filepath.Join(dir, RepoKey), windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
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
	want := []string{me.User.Sid.String()}
	for _, known := range []windows.WELL_KNOWN_SID_TYPE{windows.WinLocalSystemSid, windows.WinBuiltinAdministratorsSid} {
		sid, err := windows.CreateWellKnownSid(known)
		if err != nil {
			t.Fatal(err)
		}
		want = append(want, sid.String())
	}
	slices.Sort(want)
	want = slices.Compact(want)
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("access for %v, want %v", got, want)
	}
}
