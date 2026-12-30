// SPDX-License-Identifier: MPL-2.0

package awake

import (
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	kernel32             = windows.NewLazySystemDLL("kernel32.dll")
	powerCreateRequest   = kernel32.NewProc("PowerCreateRequest")
	powerSetRequest      = kernel32.NewProc("PowerSetRequest")
	getSystemPowerStatus = kernel32.NewProc("GetSystemPowerStatus")
)

// powerStatus is SYSTEM_POWER_STATUS.
type powerStatus struct {
	ACLine, BatteryFlag, BatteryPercent, SystemFlag byte
	BatteryLife, BatteryFullLife                    uint32
}

// onMains tells whether there is mains power, also if the system does not say.
func onMains() bool {
	const offline = 0
	var s powerStatus
	ok, _, _ := getSystemPowerStatus.Call(uintptr(unsafe.Pointer(&s)))
	return ok == 0 || s.ACLine != offline
}

// reasonContext is REASON_CONTEXT with a simple text. Its union is larger than that.
type reasonContext struct {
	version, flags uint32
	text           *uint16
	_              [2]uintptr
}

// hold makes a power request. The system drops it if this program is killed.
func hold() (release func(), err error) {
	const (
		simpleString   = 1 // POWER_REQUEST_CONTEXT_SIMPLE_STRING
		systemRequired = 1 // PowerRequestSystemRequired
	)
	text, err := windows.UTF16PtrFromString(reason)
	if err != nil {
		return nil, err
	}
	context := reasonContext{flags: simpleString, text: text}
	r, _, err := powerCreateRequest.Call(uintptr(unsafe.Pointer(&context)))
	request := windows.Handle(r)
	if request == windows.InvalidHandle || request == 0 {
		return nil, fmt.Errorf("PowerCreateRequest: %w", err)
	}
	if ok, _, err := powerSetRequest.Call(uintptr(request), systemRequired); ok == 0 {
		windows.CloseHandle(request)
		return nil, fmt.Errorf("PowerSetRequest: %w", err)
	}
	return func() { windows.CloseHandle(request) }, nil
}
