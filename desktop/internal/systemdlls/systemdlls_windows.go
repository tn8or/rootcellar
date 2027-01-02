// SPDX-License-Identifier: MPL-2.0

// Package systemdlls makes this program load DLLs only from the folder of Windows, when they are
// asked for by name. Otherwise Windows looks beside the program first, which may be in the folder
// for downloads, and it is run there as an administrator to install the service.
//
// Wails loads one before main begins, so this must be done before that. Go initialises packages in
// the order of their import paths, except that what a package needs comes first. So this package
// must not import more than the package windows.
package systemdlls

import "golang.org/x/sys/windows"

func init() {
	if err := windows.SetDefaultDllDirectories(windows.LOAD_LIBRARY_SEARCH_SYSTEM32); err != nil {
		panic(err)
	}
}
