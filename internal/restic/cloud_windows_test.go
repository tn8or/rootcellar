// SPDX-License-Identifier: MPL-2.0

package restic

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

var cldapi = windows.NewLazySystemDLL("cldapi.dll")

// cloudCall calls a function of the Cloud Files API, which OneDrive uses too.
func cloudCall(t *testing.T, name string, args ...uintptr) {
	t.Helper()
	if hr, _, _ := cldapi.NewProc(name).Call(args...); hr != 0 {
		t.Fatalf("%s: HRESULT %#x", name, hr)
	}
}

func utf16(t *testing.T, s string) *uint16 {
	t.Helper()
	p, err := windows.UTF16PtrFromString(s)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// cloudFolder makes folder one that a cloud service keeps in step, with a file name
// in it that is only in the cloud. The service does not run, so nothing can read it.
func cloudFolder(t *testing.T, folder, name string) {
	t.Helper()
	root := utf16(t, folder)
	identity := []byte("rootcellar-test")
	registration := struct { // CF_SYNC_REGISTRATION
		size               uint32
		provider, version  *uint16
		rootIdentity       *byte
		rootIdentityLength uint32
		fileIdentity       *byte
		fileIdentityLength uint32
		providerID         windows.GUID
	}{provider: utf16(t, "Rootcellar test"), version: utf16(t, "1"), rootIdentity: &identity[0], rootIdentityLength: uint32(len(identity)),
		providerID: windows.GUID{Data1: 0x7c1f7a52, Data2: 0x5d0e, Data3: 0x4b0e, Data4: [8]byte{1, 2, 3, 4, 5, 6, 7, 8}}}
	registration.size = uint32(unsafe.Sizeof(registration))
	const full, alwaysFull = 2, 3
	policies := struct { // CF_SYNC_POLICIES
		size                                 uint32
		hydration, hydrationModifier         uint16
		population, populationModifier       uint16
		inSync, hardLink, placeholderManager uint32
	}{hydration: full, population: alwaysFull} // all names are there already
	policies.size = uint32(unsafe.Sizeof(policies))
	cloudCall(t, "CfRegisterSyncRoot", uintptr(unsafe.Pointer(root)), uintptr(unsafe.Pointer(&registration)), uintptr(unsafe.Pointer(&policies)), 0)
	t.Cleanup(func() { cloudCall(t, "CfUnregisterSyncRoot", uintptr(unsafe.Pointer(root))) })

	const inSync = 2
	var now windows.Filetime
	windows.GetSystemTimeAsFileTime(&now)
	time := int64(now.HighDateTime)<<32 | int64(now.LowDateTime)
	placeholder := struct { // CF_PLACEHOLDER_CREATE_INFO
		name                               *uint16
		created, accessed, written, change int64
		attributes                         uint32
		_                                  uint32
		fileSize                           int64
		identity                           *byte
		identityLength                     uint32
		flags                              uint32
		result                             int32
		_                                  uint32
		usn                                int64
	}{name: utf16(t, name), created: time, accessed: time, written: time, change: time, attributes: windows.FILE_ATTRIBUTE_NORMAL,
		fileSize: 1 << 20, identity: &identity[0], identityLength: uint32(len(identity)), flags: inSync}
	var made uint32
	cloudCall(t, "CfCreatePlaceholders", uintptr(unsafe.Pointer(root)), uintptr(unsafe.Pointer(&placeholder)), 1, 0, uintptr(unsafe.Pointer(&made)))
	if made != 1 || placeholder.result != 0 {
		t.Fatalf("made %d files, HRESULT %#x", made, uint32(placeholder.result))
	}
}

// A file that is only in the cloud must be left out without any attempt to read it.
func TestCloudFilesAreLeftOut(t *testing.T) {
	r := newRepo(t)
	src := t.TempDir()
	write(t, src, "local")
	synced := filepath.Join(src, "synced")
	if err := os.Mkdir(synced, 0o700); err != nil {
		t.Fatal(err)
	}
	cloudFolder(t, synced, "online")
	write(t, synced, "kept here")
	if _, err := os.ReadFile(filepath.Join(synced, "online")); err == nil {
		t.Fatal("the file can be read, so it proves nothing")
	}

	res, err := r.Backup(t.Context(), src, nil)
	if err != nil || len(res.Unreadable) > 0 {
		t.Fatalf("error %v, unreadable %+v", err, res.Unreadable)
	}
	nodes, err := r.List(t.Context(), res.SnapshotID)
	if err != nil {
		t.Fatal(err)
	}
	has := func(name string) bool {
		return slices.ContainsFunc(nodes, func(n Node) bool { return strings.HasSuffix(n.Path, name) })
	}
	if !has("/local") || !has("/synced/kept here") || has("/synced/online") {
		t.Errorf("saved %+v", nodes)
	}

	// With the setting, restic tries to read it, which fails as the service does not run.
	r.CloudFiles = true
	res, err = r.Backup(t.Context(), src, nil)
	if err != nil || len(res.Unreadable) != 1 || !strings.HasSuffix(res.Unreadable[0].Path, "online") {
		t.Errorf("with cloud files: error %v, unreadable %+v", err, res.Unreadable)
	}
}
