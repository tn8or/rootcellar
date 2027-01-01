// SPDX-License-Identifier: MPL-2.0

package atomicfile

import (
	"testing"

	"golang.org/x/sys/windows"
)

func setRights(t *testing.T, path string) {
	t.Helper()
	if err := UserOnly(path); err != nil {
		t.Fatal(err)
	}
}

func rights(t *testing.T, path string) string {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	return sd.String()
}
