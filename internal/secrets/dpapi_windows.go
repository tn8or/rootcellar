// SPDX-License-Identifier: MPL-2.0

package secrets

import (
	"bytes"
	"unsafe"

	"golang.org/x/sys/windows"
)

// protect encrypts b with a key that belongs to the machine, not the user, as
// both the user's app and the service must read it. Every program on the machine
// can decrypt the result, so the file's access list keeps other users out.
func protect(b []byte) ([]byte, error) {
	var out windows.DataBlob
	err := windows.CryptProtectData(blob(b), nil, nil, 0, nil,
		windows.CRYPTPROTECT_LOCAL_MACHINE|windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	return take(&out), err
}

func unprotect(b []byte) ([]byte, error) {
	var out windows.DataBlob
	err := windows.CryptUnprotectData(blob(b), nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	return take(&out), err
}

func blob(b []byte) *windows.DataBlob {
	return &windows.DataBlob{Size: uint32(len(b)), Data: unsafe.SliceData(b)}
}

// take copies the data that Windows allocated for out, and frees it.
func take(out *windows.DataBlob) []byte {
	if out.Data == nil {
		return nil
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
	return bytes.Clone(unsafe.Slice(out.Data, out.Size))
}
