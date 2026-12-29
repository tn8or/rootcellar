// SPDX-License-Identifier: MPL-2.0

package transfer

import (
	"fmt"

	"github.com/tn8or/rootcellar/internal/config"
)

// systems are those that a setup can move between. exclude has what a backup of the
// whole home folder leaves out there: caches, and files that are always locked.
var systems = map[string]struct {
	name    string
	exclude []string
}{
	"darwin": {"macOS", []string{
		"~/Library/Caches",
		"~/Library/Logs",
		"~/Library/Containers/*/Data/Library/Caches",
		"~/Library/Group Containers/*/Library/Caches",
		"~/.Trash",
		"~/.cache",
		".DS_Store",
	}},
	"windows": {"Windows", []string{
		"~/.cache",
		"~/AppData/Local/Temp",
		"~/AppData/Local/CrashDumps",
		"~/AppData/Local/*-updater", // downloads of programs made with Electron
		"~/AppData/Local/ms-playwright",
		"~/AppData/Local/D3DSCache",
		"~/AppData/Local/NVIDIA/DXCache",
		"~/AppData/Local/npm-cache",
		"~/AppData/Local/pip/cache",
		"~/AppData/Local/uv/cache",
		"~/AppData/Local/Packages/*/AC/INetCache",
		"~/AppData/Local/Packages/*/TempState",
		"~/AppData/Local/Microsoft/Windows/INetCache",
		"~/AppData/Local/Microsoft/Windows/WebCache",
		"~/AppData/Local/*/User Data/*/Cache", // Chromium, and browsers made from it
		"~/AppData/Local/*/*/User Data/*/Cache",
		"~/AppData/Local/Microsoft/Windows/Explorer",
		"~/AppData/Local/Microsoft/Windows/UsrClass.dat*",
		"~/NTUSER.DAT*",
		"~/ntuser.dat*",
		"~/ntuser.ini",
		"Thumbs.db",
		"Code Cache",
		"GPUCache",
	}},
}

// ConfigFor returns the text of config.yaml for a computer with the given system, as in
// runtime.GOOS. On the system that b is from, that is the original. On the other one,
// the whole home folder replaces the folders and excludes.
func ConfigFor(b Bundle, system string) (text string, err error) {
	if b.System == system {
		return b.Config, nil
	}
	from, knownFrom := systems[b.System]
	to, knownTo := systems[system]
	if !knownFrom || !knownTo {
		return "", fmt.Errorf("a setup from the system %q cannot be used on %q", b.System, system)
	}
	converted, err := config.ForHomeFolder([]byte(b.Config), to.exclude)
	if err != nil {
		return "", fmt.Errorf("change the configuration from %s to %s: %w", from.name, to.name, err)
	}
	return fmt.Sprintf(`# Made for %s from a setup that was made on %s.
# It backs up the whole home folder, without caches and files that are always locked.
%s`, to.name, from.name, converted), nil
}
