// SPDX-License-Identifier: MPL-2.0

package transfer

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tn8or/rootcellar/internal/config"
	"github.com/tn8or/rootcellar/internal/restic"
	"github.com/tn8or/rootcellar/internal/sshtest"
)

// The folders of a configuration from Windows are not valid on other systems, and the
// other way around.
var configs = map[string]string{
	"darwin": `# My own comment
target: sftp://u12345-sub1@example.com:23/back%23up
exclude: [node_modules, "*.original"]
retention: { keep_all: 30d, keep_monthly: 0 }
folders:
  - path: ~/Documents
  - path: /Users/Shared/original
    every: 90m
    exclude: ["*.lrdata"]
  - path: ~/Pictures
    every: 4h
alert:
  no_success_for: 5d
  mail_to: '"Me: #1" <me@example.com>'
  mail_from: "'backup'@example.com"
  smtp_host: mail.example.com
  smtp_port: 2525
  smtp_user: "*yes: #"
`,
	"linux": `# My own comment
target: sftp://u12345-sub1@example.com:23/back%23up
exclude: [/srv/original]
retention: { keep_all: 30d, keep_monthly: 0 }
folders:
  - path: /home/original
    every: 90m
  - path: /etc
alert:
  no_success_for: 5d
  mail_to: '"Me: #1" <me@example.com>'
  mail_from: "'backup'@example.com"
  smtp_host: mail.example.com
  smtp_port: 2525
  smtp_user: "*yes: #"
`,
	"windows": `# My own comment
target: sftp://u12345-sub1@example.com:23/back%23up
exclude: ['C:\original', '~\original']
retention: { keep_all: 30d, keep_monthly: 0 }
folders:
  - path: C:\Users\original\Documents
    every: 2d
    exclude: ["*.original"]
  - path: D:\original
    every: 90m
alert:
  no_success_for: 5d
  mail_to: '"Me: #1" <me@example.com>'
  mail_from: "'backup'@example.com"
  smtp_host: mail.example.com
  smtp_port: 2525
  smtp_user: "*yes: #"
`,
}

func TestConfigForSameSystem(t *testing.T) {
	for _, system := range []string{"darwin", "windows", "linux"} {
		const text = "# mine\ntarget:   /Volumes/disk   # a disk\n"
		if got, err := ConfigFor(Bundle{System: system, Config: text}, system); err != nil || got != text {
			t.Errorf("%s: %q, %v", system, got, err)
		}
	}
}

func TestConfigForOtherSystem(t *testing.T) {
	for _, tt := range []struct{ from, to, comment, rule string }{
		{"windows", "darwin", "# Made for macOS from a setup that was made on Windows.", "~/Library/Caches"},
		{"darwin", "windows", "# Made for Windows from a setup that was made on macOS.", "~/AppData/Local/Temp"},
		{"windows", "linux", "# Made for Linux from a setup that was made on Windows.", "~/.local/share/Trash"},
		{"linux", "darwin", "# Made for macOS from a setup that was made on Linux.", "~/Library/Caches"},
	} {
		t.Run(tt.to, func(t *testing.T) {
			text, err := ConfigFor(Bundle{System: tt.from, Config: configs[tt.from]}, tt.to)
			if err != nil {
				t.Fatal(err)
			}
			t.Log("\n" + text)
			if !strings.HasPrefix(text, tt.comment+"\n") {
				t.Errorf("it does not start with %q", tt.comment)
			}
			for _, old := range []string{"original", "lrdata", "My own"} {
				if strings.Contains(text, old) {
					t.Errorf("it still holds %q", old)
				}
			}

			home := t.TempDir()
			got, err := config.Parse([]byte(text), home)
			if err != nil {
				t.Fatal(err)
			}
			if len(got.Folders) != 1 || got.Folders[0].Path != home ||
				got.Folders[0].Every != 90*time.Minute || got.Folders[0].Exclude != nil {
				t.Errorf("folders %+v, want only the home folder every 90 minutes", got.Folders)
			}
			if !strings.HasSuffix(text, "\n"+config.SuggestedExcludes(tt.to)) {
				t.Error("the suggested rules are not at the end")
			}
			if below := strings.TrimPrefix(tt.rule, "~/"); !slices.Contains(got.Exclude, filepath.Join(home, below)) {
				t.Errorf("exclude %q, without %s", got.Exclude, tt.rule)
			}
			if want := (config.Target{User: "u12345-sub1", Host: "example.com", Port: 23, Path: "back#up"}); got.Target != want {
				t.Errorf("target %+v, want %+v", got.Target, want)
			}
			if want := (config.Retention{KeepAllDays: 30, KeepMonthly: 0}); got.Retention != want {
				t.Errorf("retention %+v, want %+v", got.Retention, want)
			}
			if want := (config.Alert{
				NoSuccessFor: 5 * 24 * time.Hour,
				MailTo:       `"Me: #1" <me@example.com>`, MailFrom: "'backup'@example.com",
				SMTPHost: "mail.example.com", SMTPPort: 2525, SMTPUser: "*yes: #",
			}); got.Alert != want {
				t.Errorf("alert %+v, want %+v", got.Alert, want)
			}
		})
	}
}

// The rules leave out caches, but not what looks like one.
func TestWindowsExcludes(t *testing.T) {
	const local = "AppData/Local/"
	wantInBackup(t, "windows", map[string]bool{
		"Cache/a":                                                                    true,
		"Documents/Cache/a":                                                          true,
		"Documents/User Data/me/Cache/a":                                             true,
		"Documents/WebCache/a":                                                       true,
		local + "Program/Cache/a":                                                    true,
		local + "Microsoft/Windows/other/a":                                          true,
		local + "Google/Chrome/User Data/Default/History":                            true,
		local + "Google/Chrome/User Data/Default/Cache/Cache_Data/a":                 false,
		local + "Microsoft/Edge/User Data/Profile 1/Cache/a":                         false,
		local + "Chromium/User Data/Default/Cache/a":                                 false,
		local + "Microsoft/Windows/WebCache/WebCacheV01.dat":                         false,
		local + "wsl/id/ext4.vhdx":                                                   true,
		local + "Google/Chrome/User Data/Default/Network/Cookies":                    true,
		local + "Google/Chrome/User Data/Default/Sync Data/LevelDB/LOCK":             false,
		local + "Google/Chrome/User Data/Default/Sync Data/LevelDB/000003.log":       true,
		local + "Google/Chrome/User Data/lockfile":                                   false,
		local + "Google/Chrome/User Data/GrShaderCache/index":                        false,
		local + "Packages/App_1/LocalCache/EBWebView/Default/DawnWebGPUCache/data_0": false,
		local + "Packages/App_1/LocalCache/EBWebView/Default/Cache/Cache_Data/index": false,
		local + "Packages/App_1/Settings/settings.dat":                               true,
		local + "Microsoft/WindowsApps/app.exe":                                      false,
		"AppData/Roaming/App/Local Storage/leveldb/LOCK":                             false,
		"Documents/lock":                                 true,
		"Documents/ShaderCache/a":                        true,
		"OneDrive/.849C9593-D756-4E56-8D6E-42412F2A707B": false,
		"OneDrive/a":                                     true,
		local + "Docker/wsl/disk/docker_data.vhdx":       false,
		local + "Docker/settings":                        true,
		".cache/a":                                       false,
	})
}

func TestLinuxExcludes(t *testing.T) {
	wantInBackup(t, "linux", map[string]bool{
		".bashrc":                                      true,
		".cache/a":                                     false,
		"Documents/Cache/a":                            true,
		".kube/config":                                 true,
		".kube/cache/a":                                false,
		"Pictures/cache/a":                             true,
		".local/share/Trash/files/a":                   false,
		".local/share/keyrings/login.keyring":          true,
		".local/share/containers/storage/a":            false,
		".local/share/docker/volumes/a":                false,
		".config/App/Cache/Cache_Data/a":               false,
		".config/App/Code Cache/a":                     false,
		".config/App/Partitions/x/Cache/Cache_Data/a":  false,
		".config/App/Cookies":                          true,
		".mozilla/firefox/profile/places.sqlite":       true,
		".var/app/org.example.App/cache/a":             false,
		".var/app/org.example.App/data/a":              true,
		".var/app/org.example.App/config/x/GPUCache/a": false,
		"snap/app/common/.cache/a":                     false,
		"snap/app/42/.cache/a":                         false,
		"snap/app/common/a":                            true,
		"go/pkg/mod/a":                                 false,
		"go/src/a":                                     true,
		"code/app/node_modules/a":                      false,
		".npm/_cacache/a":                              false,
	})
}

// wantInBackup backs up the files in a home folder with the suggested rules of a system.
// The map tells for each whether it must be in the backup.
func wantInBackup(t *testing.T, system string, files map[string]bool) {
	t.Helper()
	bin := os.Getenv("RESTIC_BIN")
	if bin == "" {
		sshtest.Missing(t, "RESTIC_BIN is not set")
	}
	text, err := ConfigFor(Bundle{System: "darwin", Config: configs["darwin"]}, system)
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(t.TempDir(), "anna")
	cfg, err := config.Parse([]byte(text), home)
	if err != nil {
		t.Fatal(err)
	}
	for name := range files {
		path := filepath.Join(home, filepath.FromSlash(name))
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, nil, 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	repo := &restic.Repo{Machine: "m", R: &restic.Runner{Bin: bin, Repo: filepath.Join(t.TempDir(), "repo"), Password: "p", CacheDir: t.TempDir()}}
	if err := repo.Init(t.Context()); err != nil {
		t.Fatal(err)
	}
	result, err := repo.Backup(t.Context(), home, cfg.ExcludesFor(cfg.Folders[0]))
	if err != nil {
		t.Fatal(err)
	}
	nodes, err := repo.List(t.Context(), result.SnapshotID)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range files {
		if got := slices.ContainsFunc(nodes, func(n restic.Node) bool { return strings.HasSuffix(n.Path, "/anna/"+name) }); got != want {
			t.Errorf("%s in the backup: %v, want %v", name, got, want)
		}
	}
}

// What the original leaves to the defaults, the result does too.
func TestConfigForDefaults(t *testing.T) {
	text, err := ConfigFor(Bundle{System: "darwin", Config: "target: sftp://u12345@example.com/backup\nfolders: [{path: ~/a, every: 7d}, {path: ~/b}]\n"}, "windows")
	if err != nil {
		t.Fatal(err)
	}
	got, err := config.Parse([]byte(text), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if got.Folders[0].Every != 24*time.Hour {
		t.Errorf("every %v, want 24h", got.Folders[0].Every)
	}
	for _, setting := range []string{"retention", "alert", "smtp"} {
		if strings.Contains(text, setting) {
			t.Errorf("it holds an empty %s:\n%s", setting, text)
		}
	}
}

func TestConfigForLocalTarget(t *testing.T) {
	for from, targets := range map[string][]string{
		"darwin":  {"/Volumes/disk/backup", "~/backup"},
		"windows": {`D:\backup`, `\\server\share`},
	} {
		to := map[string]string{"darwin": "windows", "windows": "darwin"}[from]
		for _, target := range targets {
			text, err := ConfigFor(Bundle{System: from, Config: "target: '" + target + "'\nfolders: [{path: ~/a}]\n"}, to)
			if err == nil || !strings.Contains(err.Error(), "must go to a server") {
				t.Errorf("%s: %q, %v", target, text, err)
			}
		}
	}
}

func TestConfigForRefuses(t *testing.T) {
	for name, tt := range map[string]struct{ from, to, config string }{
		"unknown system":  {"darwin", "plan9", configs["darwin"]},
		"from an unknown": {"plan9", "darwin", configs["darwin"]},
		"invalid target":  {"darwin", "windows", "target: ftp://example.com/x\nfolders: [{path: ~/a}]\n"},
		"no target":       {"darwin", "windows", "folders: [{path: ~/a}]\n"},
		"invalid every":   {"darwin", "windows", "target: sftp://u12345@example.com/x\nfolders: [{path: ~/a, every: often}]\n"},
		"invalid setting": {"darwin", "windows", "target: sftp://u12345@example.com/x\nfuture: 1\n"},
		"not YAML":        {"darwin", "windows", "\t{"},
	} {
		if text, err := ConfigFor(Bundle{System: tt.from, Config: tt.config}, tt.to); err == nil || text != "" {
			t.Errorf("%s: %q, %v", name, text, err)
		}
	}
}
