// SPDX-License-Identifier: MPL-2.0

package paths

import (
	"os"

	"golang.org/x/sys/windows"
)

func countNames(f *os.File) (uint32, error) {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &info); err != nil {
		return 0, &os.PathError{Op: "read about", Path: f.Name(), Err: err}
	}
	return info.NumberOfLinks, nil
}
