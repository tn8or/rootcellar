// SPDX-License-Identifier: MPL-2.0

package restic

import (
	"fmt"
	"syscall"
	"unsafe"
)

// What setiopolicy_np(3) uses, from sys/resource.h and sys/resource_private.h of macOS.
const (
	sysIopolicy      = 322 // iopolicysys
	getPolicy        = 1
	setPolicy        = 2
	wholeProcess     = 0
	datalessFiles    = 3
	datalessFilesOff = 1
	datalessFilesOn  = 2
)

func iopolicy(command, policy int32) (int32, error) {
	about := struct{ scope, kind, policy int32 }{wholeProcess, datalessFiles, policy}
	if _, _, errno := syscall.Syscall(sysIopolicy, uintptr(command), uintptr(unsafe.Pointer(&about)), 0); errno != 0 {
		return 0, errno
	}
	return about.policy, nil
}

// fetchCloudFiles decides whether macOS fetches a file that is only in the cloud when this
// program, or one that it starts afterwards, reads it. If not, reading fails with EDEADLK.
// That is what a background job gets, unless it asks for something else, while a program
// in Terminal gets the files. undo sets it back.
//
// See https://developer.apple.com/documentation/technotes/tn3150-getting-ready-for-data-less-files
func fetchCloudFiles(fetch bool) (undo func(), err error) {
	before, err := iopolicy(getPolicy, 0)
	if err != nil {
		return func() {}, fmt.Errorf("macOS does not tell whether it fetches files from the cloud: %w", err)
	}
	policy := int32(datalessFilesOff)
	if fetch {
		policy = datalessFilesOn
	}
	if _, err := iopolicy(setPolicy, policy); err != nil {
		return func() {}, fmt.Errorf("macOS cannot be told whether to fetch files from the cloud: %w", err)
	}
	return func() { iopolicy(setPolicy, before) }, nil
}
