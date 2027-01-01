// SPDX-License-Identifier: MPL-2.0

package restic

import (
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

// endWithUs makes Windows end every program that we start from now on, and those that they
// start, when this one is gone, also after a crash. Otherwise restic would go on, and the next
// start would run another beside it. This program is in the job itself, as one that is put
// there after its start may have started others already.
var endWithUs = sync.OnceValue(func() error {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return err
	}
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	_, err = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)))
	if err == nil {
		err = windows.AssignProcessToJobObject(job, windows.CurrentProcess())
	}
	if err != nil {
		windows.CloseHandle(job)
	}
	return err // otherwise the job stays open until this program ends
})
