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
	plain string // for someone who does not read rules, as an item of a list
	rules []string
	data  bool // it can be data of the person that is nowhere else
}

// suggested has the exclude rules that a new configuration begins with on each system,
// as in runtime.GOOS. They fit a backup of the whole home folder. The person sees them in
// the file and can change them, so a rule must be about what can be made or fetched again,
// or cannot be read. The app offers those that are added later to who has a setup already, and
// goes by the text of the rule. So one that is written in another way is a new one to it.
var suggested = map[string][]ruleGroup{
	"darwin": {
		{about: "Files that macOS makes, such as the search index of Spotlight, and the trash. macOS\nkeeps some of them closed while the screen is locked.", plain: "The trash, logs, and files that macOS makes by itself", rules: []string{
			".DS_Store",
			"~/.Trash",
			"~/Library/Logs",
			"~/Library/Metadata/CoreSpotlight",
			"~/Library/Biome/streams/restricted",
			"~/Library/Daemon Containers/*/Data/com.apple.milod",
		}},
		{about: "Caches. Programs fill them again.", plain: plainCaches, rules: []string{
			"~/Library/Caches",
			"~/Library/Containers/*/Data/Library/Caches",
			"~/Library/Group Containers/*/Library/Caches",
			"~/Library/Group Containers/*/Caches",
			"~/Library/Application Support/*/Cache",
			"~/Library/Developer/CoreSimulator/Devices/*/data/Library/Caches",
			"Code Cache",
			"GPUCache",
			"~/.cache",
		}},
		{about: "What tools for developers can fetch or make again.", plain: plainDeveloper, rules: slices.Concat(anyDeveloper, []string{
			"~/.npm/_cacache",
			"~/Library/Developer/Xcode/DerivedData",
			"~/Library/Developer/Xcode/iOS DeviceSupport",
		})},
		{about: "Files that macOS keeps closed to all programs, also with Full Disk Access.", plain: "Files that macOS keeps closed to all programs", rules: []string{
			"~/Library/Application Support/FileProvider/*/wharf/tombstone",
			"~/Library/Developer/CoreDevice/DeviceFS",
			"~/Library/Group Containers/group.com.apple.secure-control-center-preferences",
		}},
		{about: "Everything in Docker, also its volumes. Remove this if they hold data of yours.", plain: plainDocker, data: true, rules: []string{
			"~/Library/Containers/com.docker.docker/Data/vms",
		}},
	},
	"linux": {
		{about: "The trash, and what the desktop makes again.", plain: "The trash, and what the desktop makes again", rules: []string{
			"~/.local/share/Trash",
			"~/.local/share/gvfs-metadata",
			"~/.xsession-errors*",
		}},
		{about: "Caches. Programs fill them again.", plain: plainCaches, rules: []string{
			"~/.cache",
			"~/.var/app/*/cache",
			"~/snap/*/*/.cache",
			"~/.config/**/Cache/Cache_Data",
			"Code Cache",
			"GPUCache",
		}},
		{about: "What tools for developers can fetch or make again.", plain: plainDeveloper, rules: slices.Concat(anyDeveloper, []string{
			"~/.npm/_cacache",
			"~/.nuget/packages",
			"~/.local/share/pnpm/store",
			"~/go/pkg/mod",
		})},
		{about: "Everything in Docker and Podman without root, also their volumes. Remove this if they\nhold data of yours.", plain: "Everything in Docker and Podman without root, also its data", data: true, rules: []string{
			"~/.local/share/docker",
			"~/.local/share/containers/storage",
		}},
	},
	"windows": {
		{about: "Files that Windows makes, or always keeps locked.", plain: "Temporary files, and files that Windows makes by itself or always keeps locked", rules: []string{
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
		{about: "Files that programs keep locked to mark that they run or synchronize. They are made again.", plain: "Files that programs only use to mark that they run", rules: []string{
			"~/AppData/**/LOCK",
			"~/AppData/**/lockfile",
			"~/AppData/Local/Docker/*.lock",
			"~/AppData/**/Dropbox/instance*/sync/temp",
			"~/OneDrive*/.849C9593-D756-4E56-8D6E-42412F2A707B",
		}},
		{about: "Caches. Programs fill them again.", plain: plainCaches, rules: []string{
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
		{about: "What tools for developers can fetch or make again.", plain: plainDeveloper, rules: slices.Concat(anyDeveloper, []string{
			"~/AppData/Local/npm-cache",
			"~/AppData/Local/pip/cache",
			"~/AppData/Local/uv/cache",
			"~/AppData/Local/ms-playwright",
			"~/.nuget/packages",
		})},
		{about: "Everything in Docker, also its volumes. Remove this if they hold data of yours.\nLinux under WSL is not left out. Its files are in ~/AppData/Local/wsl or Packages.", plain: plainDocker, data: true, rules: []string{
			"~/AppData/Local/Docker/wsl",
		}},
	},
}

const (
	plainCaches    = "Caches, which programs fill again"
	plainDeveloper = "What tools for developers can fetch or make again, as in folders named node_modules"
	plainDocker    = "Everything in Docker, also its data"
)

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
# Rootcellar.app on a Mac does it in portions, and frees the space again. It fetches
# nothing that would leave less than 10GB free, or what you write as cloud_keep_free.
# CAREFUL: in all other cases, they stay on the disk, and nothing stops when it is full.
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

// OnBatterySetting returns the setting on_battery, as YAML with a comment, for a new
// configuration.
func OnBatterySetting(on bool) string {
	return fmt.Sprintf(`# false makes backups wait until the computer is plugged in. One that runs when the
# cable is pulled out stops, and goes on later. What you ask for yourself is always done.
on_battery: %v
`, on)
}

func groupsFor(system string) []ruleGroup {
	if groups, ok := suggested[system]; ok {
		return groups
	}
	return []ruleGroup{{about: "What can be fetched or made again.", plain: "Caches, and what tools for developers can fetch or make again, as in folders named node_modules",
		rules: append([]string{"~/.cache"}, anyDeveloper...)}}
}

// PlainExcludes tells in plain words what rules from a configuration leave out, as far as
// they are among the suggested ones for system. others has the rest of them, as they are.
// home is what ~ means.
func PlainExcludes(system, home string, rules []string) (plain, others []string) {
	known := map[string]string{}
	for _, g := range groupsFor(system) {
		for _, rule := range g.rules {
			known[ExpandHome(rule, home)] = g.plain
		}
	}
	for _, rule := range rules {
		switch text, ok := known[rule]; {
		case !ok:
			others = append(others, rule)
		case !slices.Contains(plain, text):
			plain = append(plain, text)
		}
	}
	return plain, others
}

// AboutRule tells what a rule is for, in the words of the comment above it in a new
// configuration, or "" if it is not among the suggested ones for system.
func AboutRule(system, home, rule string) string {
	rule = ExpandHome(rule, home)
	for _, g := range groupsFor(system) {
		if slices.ContainsFunc(g.rules, func(r string) bool { return ExpandHome(r, home) == rule }) {
			return strings.ReplaceAll(g.about, "\n", " ")
		}
	}
	return ""
}

// SuggestionGroup is some suggested exclude rules, as they are written in a new configuration.
type SuggestionGroup struct {
	About string   `json:"about"` // in plain words, as an item of a list
	Data  bool     `json:"data"`  // it can be data of the person that is nowhere else
	Rules []string `json:"rules"`
}

// Suggestions returns the exclude rules that a new configuration on system begins with.
func Suggestions(system string) []SuggestionGroup {
	var all []SuggestionGroup
	for _, g := range groupsFor(system) {
		all = append(all, SuggestionGroup{g.plain, g.data, slices.Clone(g.rules)})
	}
	return all
}

// PhotosSetting returns the setting photos, as YAML with a comment, for a new configuration
// on system, or "" if it has no Photos library.
func PhotosSetting(system string) string {
	if system != "darwin" {
		return ""
	}
	return "\n" + photosSetting(false, fmt.Sprintf("%dGB", defaultPortion/gigabyte), fmt.Sprintf("%dGB", defaultKeepFree/gigabyte))
}

func photosSetting(on bool, portion, keepFree string) string {
	return fmt.Sprintf(`# enabled: true backs up the Photos library, also what is only in iCloud. That is
# fetched in portions, and nothing is fetched when less than keep_free is free on this
# Mac. Photos keeps a copy of what is fetched, so the disk fills up to about that
# limit, as macOS does not remove the copies before space is short. It needs Rootcellar.app.
photos:
  enabled: %v
  every: 24h
  portion: %s
  keep_free: %s
`, on, portion, keepFree)
}

// SuggestedExcludes returns the setting exclude, as YAML with comments, for a new
// configuration on system.
func SuggestedExcludes(system string) string {
	var b strings.Builder
	b.WriteString("# What to leave out in every folder. These are suggestions, so change them as you like.\n# ~ is your home folder, and a name without / counts everywhere.\n# Nothing else is left out, but the folder with Rootcellar's own files, as it holds\n# the keys.\nexclude:\n")
	for _, g := range groupsFor(system) {
		for line := range strings.SplitSeq(g.about, "\n") {
			fmt.Fprintf(&b, "  # %s\n", line)
		}
		for _, rule := range g.rules {
			fmt.Fprintf(&b, "  - '%s'\n", strings.ReplaceAll(rule, "'", "''"))
		}
	}
	return b.String()
}
