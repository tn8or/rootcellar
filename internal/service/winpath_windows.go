// SPDX-License-Identifier: MPL-2.0

package service

import (
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// computerPath is the PATH of all users, in this key of the registry.
type computerPath struct {
	root registry.Key
	key  string
	tell func() // tells the programs that run that it has changed
}

func newComputerPath() computerPath {
	return computerPath{registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Control\Session Manager\Environment`, tellEnvironment}
}

func (p computerPath) add(folder string) error {
	return p.change(func(value string) (string, error) { return withFolder(value, folder) })
}

func (p computerPath) remove(folder string) error {
	return p.change(func(value string) (string, error) { return withoutFolder(value, folder), nil })
}

// change replaces the value with what f makes of it, and keeps its type. Many programs need
// PATH, so it is left alone if it is not read exactly as it is.
func (p computerPath) change(f func(string) (string, error)) error {
	key, err := registry.OpenKey(p.root, p.key, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("open the PATH of this computer: %w", err)
	}
	defer key.Close()
	value, kind, err := readPath(key)
	if err != nil {
		return fmt.Errorf("read the PATH of this computer: %w", err)
	}
	changed, err := f(value)
	if err != nil || changed == value {
		return err
	}
	if kind == registry.EXPAND_SZ {
		err = key.SetExpandStringValue("Path", changed)
	} else {
		err = key.SetStringValue("Path", changed)
	}
	if err != nil {
		return fmt.Errorf("change the PATH of this computer: %w", err)
	}
	p.tell()
	return nil
}

func readPath(key registry.Key) (value string, kind uint32, err error) {
	b := make([]byte, 1<<16)
	n, kind, err := key.GetValue("Path", b) // which fails if there is more
	if err != nil {
		return "", 0, err
	}
	if kind != registry.SZ && kind != registry.EXPAND_SZ || n%2 != 0 {
		return "", 0, errors.New("it is not a text")
	}
	units := make([]uint16, n/2)
	for i := range units {
		units[i] = binary.LittleEndian.Uint16(b[2*i:])
	}
	if len(units) > 0 && units[len(units)-1] == 0 {
		units = units[:len(units)-1]
	}
	value = string(utf16.Decode(units))
	if slices.Contains(units, 0) || !slices.Equal(utf16.Encode([]rune(value)), units) {
		return "", 0, errors.New("it has something that is not text")
	}
	return value, kind, nil
}

var sendMessageTimeout = windows.NewLazySystemDLL("user32.dll").NewProc("SendMessageTimeoutW")

// tellEnvironment makes Explorer give the new PATH to the programs that it starts from now on.
func tellEnvironment() {
	about, err := windows.UTF16PtrFromString("Environment")
	if err != nil {
		return
	}
	const everyWindow, settingChange, abortIfHung, wait = 0xffff, 0x1a, 2, 1000
	var result uintptr
	sendMessageTimeout.Call(everyWindow, settingChange, 0, uintptr(unsafe.Pointer(about)), abortIfHung, wait, uintptr(unsafe.Pointer(&result)))
}
