// SPDX-License-Identifier: MPL-2.0

// Command syso writes the icon, the version and the manifest of the program for Windows to a file
// that "go build" takes into it.
//
//	go run ./internal/syso <version> <rootcellar.ico> rsrc_windows_amd64.syso
package main

import (
	"bytes"
	"errors"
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
	if err := withoutConsole(&rs); err != nil {
		return err
	}
	info := version.Info{FileVersion: parts, ProductVersion: parts}
	for key, value := range map[string]string{
		version.ProductName:      "Rootcellar",
		version.FileDescription:  "Rootcellar", // the name in Task Manager and on the taskbar
		version.ProductVersion:   number,
		version.FileVersion:      number,
		version.OriginalFilename: "rootcellar.exe",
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

// withoutConsole adds to the manifest that Windows opens no console for the program, which winres
// cannot do. Windows knows it from Windows 11 24H2:
// https://learn.microsoft.com/windows/console/console-allocation-policy
func withoutConsole(rs *winres.ResourceSet) error {
	const end = "</windowsSettings>"
	const policy = `<consoleAllocationPolicy xmlns="http://schemas.microsoft.com/SMI/2024/WindowsSettings">detached</consoleAllocationPolicy>`
	manifest := rs.Get(winres.RT_MANIFEST, winres.ID(1), winres.LCIDDefault)
	if bytes.Count(manifest, []byte(end)) != 1 {
		return errors.New("the manifest is not as expected")
	}
	return rs.Set(winres.RT_MANIFEST, winres.ID(1), winres.LCIDDefault, bytes.Replace(manifest, []byte(end), []byte("  "+policy+"\n    "+end), 1))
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
