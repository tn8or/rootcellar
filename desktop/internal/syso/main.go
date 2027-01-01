// SPDX-License-Identifier: MPL-2.0

// Command syso writes the icon, the version and the manifest of rootcellar-app-windows-amd64.exe to a file
// that "go build" takes into the program.
//
//	go run ./internal/syso <version> <rootcellar.ico> rsrc_windows_amd64.syso
package main

import (
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/tc-hib/winres"
	"github.com/tc-hib/winres/version"
)

// Wails looks for the icon of the window and the notifications under this number.
const iconID = winres.ID(3)

func main() {
	if len(os.Args) != 4 {
		fmt.Fprintln(os.Stderr, "usage: syso <version> <icon> <output>")
		os.Exit(2)
	}
	if err := write(os.Args[1], os.Args[2], os.Args[3]); err != nil {
		fmt.Fprintln(os.Stderr, "syso:", err)
		os.Exit(1)
	}
}

func write(number, ico, output string) error {
	parts, err := numbers(number)
	if err != nil {
		return err
	}
	in, err := os.Open(ico)
	if err != nil {
		return err
	}
	defer in.Close()
	icon, err := winres.LoadICO(in)
	if err != nil {
		return err
	}
	var rs winres.ResourceSet
	if err := rs.SetIcon(iconID, icon); err != nil {
		return err
	}
	rs.SetManifest(winres.AppManifest{
		Compatibility:       winres.Win10AndAbove,
		ExecutionLevel:      winres.AsInvoker,
		DPIAwareness:        winres.DPIPerMonitorV2,
		LongPathAware:       true,
		UseCommonControlsV6: true,
	})
	info := version.Info{FileVersion: parts, ProductVersion: parts}
	for key, value := range map[string]string{
		version.ProductName:      "Rootcellar",
		version.FileDescription:  "Rootcellar", // the name in Task Manager and on the taskbar
		version.ProductVersion:   number,
		version.FileVersion:      number,
		version.OriginalFilename: "rootcellar-app-windows-amd64.exe",
		version.LegalCopyright:   "MPL-2.0",
	} {
		if err := info.Set(version.LangDefault, key, value); err != nil {
			return err
		}
	}
	rs.SetVersionInfo(info)
	out, err := os.Create(output)
	if err != nil {
		return err
	}
	defer out.Close()
	if err := rs.WriteObject(out, winres.ArchAMD64); err != nil {
		return err
	}
	return out.Close()
}

// numbers reads a version as 0.1.42. Windows has room for 65535 in each place.
func numbers(text string) (parts [4]uint16, err error) {
	fields := strings.Split(text, ".")
	if len(fields) > len(parts) {
		return parts, fmt.Errorf("the version %q must be numbers, as in 0.1.42", text)
	}
	for i, field := range fields {
		n, err := strconv.ParseUint(field, 10, 16)
		if err != nil {
			return parts, fmt.Errorf("the version %q must be numbers up to 65535, as in 0.1.42", text)
		}
		parts[i] = uint16(n)
	}
	return parts, nil
}
