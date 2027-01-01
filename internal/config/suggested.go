// SPDX-License-Identifier: MPL-2.0

package config

import (
	"fmt"
	"slices"
	"strings"
)

// ruleGroup is some exclude rules with what the person who reads them should know.
type ruleGroup struct {
	about string // may have several lines
	rules []string
}

// suggested has the exclude rules that a new configuration begins with on each system,
// as in runtime.GOOS. They fit a backup of the whole home folder. The person sees them in
// the file and can change them, so a rule must be about what can be made or fetched again,
// or cannot be read.
var suggested = map[string][]ruleGroup{
	"darwin": {
		{"Files that macOS makes, and the trash.", []string{
			".DS_Store",
			"~/.Trash",
			"~/Library/Logs",
		}},
		{"Caches. Programs fill them again.", []string{
			"~/Library/Caches",
			"~/Library/Containers/*/Data/Library/Caches",
			"~/Library/Group Containers/*/Library/Caches",
			"~/Library/Application Support/*/Cache",
			"Code Cache",
			"GPUCache",
			"~/.cache",
		}},
		{"What tools for developers can fetch or make again.", slices.Concat(anyDeveloper, []string{
			"~/.npm/_cacache",
			"~/Library/Developer/Xcode/DerivedData",
			"~/Library/Developer/Xcode/iOS DeviceSupport",
		})},
		{"Everything in Docker, also its volumes. Remove this if they hold data of yours.", []string{
			"~/Library/Containers/com.docker.docker/Data/vms",
		}},
	},
	"linux": {
		{"The trash, and what the desktop makes again.", []string{
			"~/.local/share/Trash",
			"~/.local/share/gvfs-metadata",
			"~/.xsession-errors*",
		}},
		{"Caches. Programs fill them again.", []string{
			"~/.cache",
			"~/.var/app/*/cache",
			"~/snap/*/*/.cache",
			"~/.config/**/Cache/Cache_Data",
			"Code Cache",
			"GPUCache",
		}},
		{"What tools for developers can fetch or make again.", slices.Concat(anyDeveloper, []string{
			"~/.npm/_cacache",
			"~/.nuget/packages",
			"~/.local/share/pnpm/store",
			"~/go/pkg/mod",
		})},
		{"Everything in Docker and Podman without root, also their volumes. Remove this if they\nhold data of yours.", []string{
			"~/.local/share/docker",
			"~/.local/share/containers/storage",
		}},
	},
	"windows": {
		{"Files that Windows makes, or always keeps locked.", []string{
			"Thumbs.db",
			"~/NTUSER.DAT*",
			"~/ntuser.ini",
			"~/AppData/Local/Microsoft/Windows/UsrClass.dat*",
			"~/AppData/Local/Microsoft/Windows/Explorer",
			"~/AppData/Local/Temp",
			"~/AppData/Local/Packages/*/AC/Temp",
			"~/AppData/Local/CrashDumps",
			"~/AppData/Local/Microsoft/WindowsApps",
			"~/AppData/Local/Microsoft/Windows/WebCacheLock.dat",
		}},
		{"Files that programs keep locked to mark that they run or synchronize. They are made again.", []string{
			"~/AppData/**/LOCK",
			"~/AppData/**/lockfile",
			"~/AppData/Local/Docker/*.lock",
			"~/AppData/**/Dropbox/instance*/sync/temp",
			"~/OneDrive*/.849C9593-D756-4E56-8D6E-42412F2A707B",
		}},
		{"Caches. Programs fill them again.", []string{
			"~/AppData/Local/Microsoft/Windows/INetCache",
			"~/AppData/Local/Microsoft/Windows/WebCache",
			"~/AppData/Local/Packages/*/AC/INetCache",
			"~/AppData/Local/Packages/*/TempState",
			"~/AppData/Local/Microsoft/Internet Explorer/CacheStorage",
			"~/AppData/Local/*/User Data/*/Cache",
			"~/AppData/Local/*/*/User Data/*/Cache",
			"~/AppData/**/Cache/Cache_Data",
			"Code Cache",
			"GPUCache",
			"~/AppData/**/ShaderCache",
			"~/AppData/**/GrShaderCache",
			"~/AppData/**/GraphiteDawnCache",
			"~/AppData/**/DawnGraphiteCache",
			"~/AppData/**/DawnWebGPUCache",
			"~/AppData/**/GPUPersistentCache",
			"~/AppData/Local/D3DSCache",
			"~/AppData/Local/NVIDIA/DXCache",
			"~/AppData/LocalLow/NVIDIA/DXCache",
			"~/AppData/Local/*-updater",
			"~/.cache",
		}},
		{"What tools for developers can fetch or make again.", slices.Concat(anyDeveloper, []string{
			"~/AppData/Local/npm-cache",
			"~/AppData/Local/pip/cache",
			"~/AppData/Local/uv/cache",
			"~/AppData/Local/ms-playwright",
			"~/.nuget/packages",
		})},
		{"Everything in Docker, also its volumes. Remove this if they hold data of yours.\nLinux under WSL is not left out. Its files are in ~/AppData/Local/wsl or Packages.", []string{
			"~/AppData/Local/Docker/wsl",
		}},
	},
}

var anyDeveloper = []string{
	"node_modules",
	"__pycache__",
	"~/.gradle/caches",
	"~/.cargo/registry",
	"~/.kube/cache",
}

// CloudFilesSetting returns the setting cloud_files, as YAML with a comment, for a new
// configuration.
func CloudFilesSetting(include bool) string {
	return fmt.Sprintf(`# OneDrive, iCloud and Dropbox can show files that are only in the cloud. false leaves
# them out. true fetches and backs up all of them, which can take a lot of time.
# CAREFUL: they stay on the disk. Rootcellar does not free the space again yet, and does
# not stop when the disk is nearly full, so there must be room for all of them.
# On Windows, the service cannot fetch them. It lists them as files that cannot be read.
cloud_files: %v
`, include)
}

// ThreadsSetting returns the setting threads, as YAML with a comment, for a new
// configuration. 0 means the default.
func ThreadsSetting(threads int) string {
	if threads == 0 {
		threads = defaultThreads
	}
	return fmt.Sprintf(`# How many files are read and processor cores used at a time. Less is gentler on the
# computer, and more can be faster. Each can take about 7 MB of memory.
threads: %d
`, threads)
}

// ConnectionsSetting returns the setting connections, as YAML with a comment, for a new
// configuration. 0 means the default.
func ConnectionsSetting(connections int) string {
	if connections == 0 {
		connections = defaultConnections
	}
	return fmt.Sprintf(`# The most connections to a server at a time. More can be faster on a fast line, but
# takes more memory. A server may allow fewer, and those are then used. If it counts all
# computers together, one that takes them all keeps the others waiting. Hetzner says that
# a Storage Box account has up to 10.
connections: %d
`, connections)
}

// KeepAwakeSetting returns the setting keep_awake, as YAML with a comment, for a new
// configuration.
func KeepAwakeSetting(keep bool) string {
	return fmt.Sprintf(`# true keeps the computer from going to sleep by itself during a backup, while it is
# plugged in. You can still put it to sleep, or close the lid. It does nothing on Linux.
keep_awake: %v
`, keep)
}

// PhotosSetting returns the setting photos, as YAML with a comment, for a new configuration
// on system, or "" if it has no Photos library.
func PhotosSetting(system string) string {
	if system != "darwin" {
		return ""
	}
	return `
# enabled: true backs up the Photos library, also what is only in iCloud. That is
# fetched in portions, and nothing is fetched when less than keep_free is free on this
# Mac. Photos keeps a copy of what is fetched, so the disk fills up to about that
# limit, as macOS does not remove the copies before space is short. It needs Rootcellar.app.
photos:
  enabled: false
  every: 24h
  portion: 10GB
  keep_free: 10GB
`
}

// SuggestedExcludes returns the setting exclude, as YAML with comments, for a new
// configuration on system.
func SuggestedExcludes(system string) string {
	groups, ok := suggested[system]
	if !ok {
		groups = []ruleGroup{{"What can be fetched or made again.", append([]string{"~/.cache"}, anyDeveloper...)}}
	}
	var b strings.Builder
	b.WriteString("# What to leave out in every folder. These are suggestions, so change them as you like.\n# ~ is your home folder, and a name without / counts everywhere.\n# Nothing else is left out, but the folder with Rootcellar's own files, as it holds\n# the keys.\nexclude:\n")
	for _, g := range groups {
		for line := range strings.SplitSeq(g.about, "\n") {
			fmt.Fprintf(&b, "  # %s\n", line)
		}
		for _, rule := range g.rules {
			fmt.Fprintf(&b, "  - '%s'\n", strings.ReplaceAll(rule, "'", "''"))
		}
	}
	return b.String()
}
