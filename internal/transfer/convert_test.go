// SPDX-License-Identifier: MPL-2.0

package transfer

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tn8or/rootcellar/internal/config"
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
	for _, tt := range []struct {
		from, to, comment string
		exclude           []string
	}{
		{"windows", "darwin", "# Made for macOS from a setup that was made on Windows.", []string{
			"~/Library/Caches", "~/Library/Logs", "~/Library/Containers/*/Data/Library/Caches",
			"~/Library/Group Containers/*/Library/Caches", "~/.Trash", "~/.cache", ".DS_Store",
		}},
		{"darwin", "windows", "# Made for Windows from a setup that was made on macOS.", []string{
			"~/AppData/Local/Temp", "~/AppData/Local/Microsoft/Windows/INetCache",
			"~/AppData/Local/Microsoft/Windows/Explorer", "~/AppData/Local/Microsoft/Windows/UsrClass.dat*",
			"~/NTUSER.DAT*", "~/ntuser.dat*", "~/ntuser.ini", "Thumbs.db", "Code Cache", "GPUCache",
		}},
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
			for _, old := range []string{"original", "lrdata", "node_modules", "My own"} {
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
			var exclude []string
			for _, rule := range tt.exclude {
				if below, ok := strings.CutPrefix(rule, "~/"); ok {
					rule = filepath.Join(home, below)
				}
				exclude = append(exclude, rule)
			}
			if !slices.Equal(got.Exclude, exclude) {
				t.Errorf("exclude %q, want %q", got.Exclude, exclude)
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
