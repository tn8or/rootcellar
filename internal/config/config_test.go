// SPDX-License-Identifier: MPL-2.0

package config

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

const designExample = `
target: sftp://u12345-sub1@u12345-sub1.your-storagebox.de:23/backup
exclude: [node_modules, .DS_Store, "*.tmp"]   # every folder
retention: { keep_all: 90d, keep_monthly: 12 }
folders:
  - path: ~/Documents
    every: 4h
  - path: ~/Pictures
    every: 24h
    exclude: ["*.lrdata"]                     # only here
alert: { no_success_for: 3d, mail_to: me@example.com, smtp_host: smtp.example.com }
`

func mustParse(t *testing.T, yaml, home string) *Config {
	t.Helper()
	c, err := Parse([]byte(yaml), home)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	return c
}

func TestParseDesignExample(t *testing.T) {
	home := t.TempDir()
	got := mustParse(t, designExample, home)
	want := &Config{
		Target: Target{
			User: "u12345-sub1",
			Host: "u12345-sub1.your-storagebox.de",
			Port: 23,
			Path: "backup",
		},
		Exclude:     []string{"node_modules", ".DS_Store", "*.tmp"},
		Threads:     4,
		Connections: 4,
		KeepAwake:   true,
		OnBattery:   true,
		History:     100,
		Retention:   Retention{KeepAllDays: 90, KeepMonthly: 12},
		Folders: []Folder{
			{Path: filepath.Join(home, "Documents"), Every: 4 * time.Hour},
			{Path: filepath.Join(home, "Pictures"), Every: 24 * time.Hour, Exclude: []string{"*.lrdata"}},
		},
		Alert: Alert{NoSuccessFor: 3 * day, MailTo: "me@example.com", SMTPHost: "smtp.example.com"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
}

func TestParseDefaults(t *testing.T) {
	c := mustParse(t, "target: sftp://u12345@host.example/backup\nfolders: [{path: ~/a}]\n", t.TempDir())
	if c.Target.Port != 22 {
		t.Errorf("port = %d, want 22", c.Target.Port)
	}
	if want := (Retention{KeepAllDays: 90, KeepMonthly: 12}); c.Retention != want {
		t.Errorf("retention = %+v, want %+v", c.Retention, want)
	}
	if c.Folders[0].Every != day {
		t.Errorf("every = %v, want 24h", c.Folders[0].Every)
	}
	if c.Alert.NoSuccessFor != 3*day {
		t.Errorf("no_success_for = %v, want 72h", c.Alert.NoSuccessFor)
	}
}

func TestParsePhotos(t *testing.T) {
	const base = "target: sftp://u12345@host.example/backup\nfolders: [{path: ~/a}]\n"
	off := mustParse(t, base, t.TempDir())
	for text, want := range map[string]*Photos{
		"photos: {enabled: false}": nil,
		"photos: {enabled: true}":  {Every: day, Portion: 10e9, KeepFree: 10e9},
		"photos: {enabled: true, every: 48h, portion: 2GB, keep_free: 5 gb}": {Every: 2 * day, Portion: 2e9, KeepFree: 5e9},
	} {
		if got := mustParse(t, base+text, t.TempDir()); !reflect.DeepEqual(got.Photos, want) {
			t.Errorf("%s: %+v", text, got.Photos)
		}
	}
	if off.Photos != nil {
		t.Errorf("on without the setting: %+v", off.Photos)
	}
	for text, want := range map[string]string{
		"photos: {every: 24h}":                      "photos.enabled",
		"photos: {enabled: true, keep_free: 4GB}":   "at least 5GB",
		"photos: {enabled: false, portion: 0GB}":    "photos.portion",
		"photos: {enabled: true, portion: 10}":      "gigabytes",
		"photos: {enabled: true, portion: -1GB}":    "at least",
		"photos: {enabled: true, folder: ~/a}":      "folder",
		"photos: {enabled: true, keep_free: 1.5GB}": "gigabytes",
	} {
		if _, err := Parse([]byte(base+text), t.TempDir()); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", text, err)
		}
	}
}

func TestMisplacedSetting(t *testing.T) {
	_, err := Parse([]byte("target: sftp://u@host.example/b\nfolders:\n  - path: ~/a\n  - photos:\n    enabled: true\n    portion: 10GB\n"), t.TempDir())
	if err == nil || !strings.Contains(err.Error(), `line 4: "photos" is in the wrong place`) || strings.Contains(err.Error(), "enabled") {
		t.Error(err)
	}
}

func TestParseMailSettings(t *testing.T) {
	c := mustParse(t, `
target: sftp://u12345@host.example/backup
folders: [{path: ~/a, every: 2d}]
retention: { keep_monthly: 0 }
alert:
  no_success_for: 36h
  mail_to: me@example.com
  mail_from: backup@example.com
  smtp_host: smtp.example.com
  smtp_port: 587
  smtp_user: backup
`, t.TempDir())
	want := Alert{
		NoSuccessFor: 36 * time.Hour,
		MailTo:       "me@example.com",
		MailFrom:     "backup@example.com",
		SMTPHost:     "smtp.example.com",
		SMTPPort:     587,
		SMTPUser:     "backup",
	}
	if c.Alert != want {
		t.Errorf("alert = %+v, want %+v", c.Alert, want)
	}
	if c.Folders[0].Every != 2*day {
		t.Errorf("every = %v, want 48h", c.Folders[0].Every)
	}
	if c.Retention.KeepMonthly != 0 {
		t.Errorf("keep_monthly = %d, want 0", c.Retention.KeepMonthly)
	}
}

func TestParseSFTPPath(t *testing.T) {
	for url, want := range map[string]string{
		"sftp://u12345@host.example/backup":       "backup",
		"sftp://u12345@host.example//srv/backup":  "/srv/backup",
		"sftp://u12345@host.example/App%20Backup": "App Backup",
	} {
		c := mustParse(t, "target: "+url+"\nfolders: [{path: ~/a}]\n", t.TempDir())
		if c.Target.Path != want {
			t.Errorf("%s: path = %q, want %q", url, c.Target.Path, want)
		}
	}
}

func TestParseLocalTarget(t *testing.T) {
	home := t.TempDir()
	dir := t.TempDir()
	for in, want := range map[string]string{
		dir:        dir,
		"~/backup": filepath.Join(home, "backup"),
	} {
		c := mustParse(t, "target: '"+in+"'\nfolders: [{path: ~/a}]\n", home)
		if want := (Target{Path: want}); c.Target != want {
			t.Errorf("%s: target = %+v, want %+v", in, c.Target, want)
		}
	}
}

// A UNC path is a relative file name anywhere but on Windows.
func TestParseUNCTarget(t *testing.T) {
	c, err := Parse([]byte(`
target: '\\server\share\backup'
folders: [{path: ~/a}]
`), t.TempDir())
	if runtime.GOOS != "windows" {
		if err == nil || !strings.Contains(err.Error(), "target") {
			t.Fatalf("error = %v, want one naming target", err)
		}
		return
	}
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if want := (Target{Path: `\\server\share\backup`}); c.Target != want {
		t.Errorf("target = %+v, want %+v", c.Target, want)
	}
}

func TestParseRejectsUnsafeSFTPParts(t *testing.T) {
	// Each value holds "zzz", which the error must not repeat.
	for name, url := range map[string]string{
		"newline in user":        "sftp://zzz%0AProxyCommand@host.example/backup",
		"control char in user":   "sftp://zzz%01@host.example/backup",
		"space in user":          "sftp://zzz%20x@host.example/backup",
		"double quote in user":   "sftp://zzz%22@host.example/backup",
		"single quote in user":   "sftp://zzz'@host.example/backup",
		"leading dash in user":   "sftp://-zzz@host.example/backup",
		"space in host":          "sftp://u12345@zzz%20x/backup",
		"no-break space in host": "sftp://u12345@zzz%C2%A0x/backup",
		"control char in host":   "sftp://u12345@zzz%C2%85x/backup",
		"double quote in host":   `sftp://u12345@zzz"x/backup`,
		"single quote in host":   "sftp://u12345@zzz'x/backup",
		"leading dash in host":   "sftp://u12345@-zzz/backup",
		"newline in path":        "sftp://u12345@host.example/zzz%0Ax",
		"control char in path":   "sftp://u12345@host.example/zzz%7F",
	} {
		t.Run(name, func(t *testing.T) {
			yaml := "target: |-\n  " + url + "\nfolders: [{path: ~/a}]\n"
			_, err := Parse([]byte(yaml), t.TempDir())
			if err == nil {
				t.Fatal("no error")
			}
			if !strings.Contains(err.Error(), "target") {
				t.Errorf("error %q does not name target", err)
			}
			if strings.Contains(err.Error(), "zzz") {
				t.Errorf("error repeats the value: %q", err)
			}
		})
	}
}

func TestParseAbsoluteFolder(t *testing.T) {
	dir := t.TempDir()
	c := mustParse(t, "target: sftp://u12345@host.example/b\nfolders: [{path: '"+dir+"'}]\n", t.TempDir())
	if c.Folders[0].Path != dir {
		t.Errorf("path = %q, want %q", c.Folders[0].Path, dir)
	}
}

func TestParseWindowsFolder(t *testing.T) {
	_, err := Parse([]byte(`
target: sftp://u12345@host.example/b
folders: [{path: 'C:\Users\x'}]
`), t.TempDir())
	if runtime.GOOS == "windows" && err != nil {
		t.Errorf("rejected on Windows: %v", err)
	}
	if runtime.GOOS != "windows" && err == nil {
		t.Error("a Windows path is relative here and must be rejected")
	}
}

func TestParseExpandsHomeInExcludes(t *testing.T) {
	home := t.TempDir()
	c := mustParse(t, `
target: sftp://u12345@host.example/b
exclude: [~/a/cache]
folders: [{path: ~/a, exclude: [~/a/tmp]}]
`, home)
	got := c.ExcludesFor(c.Folders[0])
	want := []string{filepath.Join(home, "a", "cache"), filepath.Join(home, "a", "tmp")}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("excludes = %q, want %q", got, want)
	}
}

func TestExcludesFor(t *testing.T) {
	c := mustParse(t, designExample, t.TempDir())
	got := c.ExcludesFor(c.Folders[1])
	want := []string{"node_modules", ".DS_Store", "*.tmp", "*.lrdata"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Pictures = %q, want %q", got, want)
	}

	got = c.ExcludesFor(Folder{Exclude: []string{"*.tmp", "a", "a"}})
	want = []string{"node_modules", ".DS_Store", "*.tmp", "a"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("duplicates = %q, want %q", got, want)
	}
}

func TestParseRejects(t *testing.T) {
	const (
		target  = "target: sftp://u12345@host.example/backup\n"
		folders = "folders: [{path: ~/a}]\n"
	)
	tests := []struct{ name, yaml, field string }{
		{"empty file", "", "target"},
		{"no target", folders, "target"},
		{"no folders", target, "folders"},
		{"zero every", target + "folders: [{path: ~/a, every: 0h}]\n", "every"},
		{"negative every", target + "folders: [{path: ~/a, every: -1h}]\n", "every"},
		{"bad every", target + "folders: [{path: ~/a, every: 1.5d}]\n", "every"},
		{"huge every", target + "folders: [{path: ~/a, every: 999999999d}]\n", "every"},
		{"zero keep_all", target + folders + "retention: {keep_all: 0d}\n", "keep_all"},
		{"keep_all not whole days", target + folders + "retention: {keep_all: 36h}\n", "keep_all"},
		{"negative keep_monthly", target + folders + "retention: {keep_monthly: -1}\n", "keep_monthly"},
		{"zero no_success_for", target + folders + "alert: {no_success_for: 0d}\n", "no_success_for"},
		{"mail_to alone", target + folders + "alert: {mail_to: me@example.com}\n", "alert.smtp_host"},
		{"smtp_host alone", target + folders + "alert: {smtp_host: smtp.example.com}\n", "alert.mail_to"},
		{"bad mail_to", target + folders + "alert: {mail_to: me}\n", "mail_to"},
		{"two in mail_to", target + folders + "alert: {mail_to: \"a@example.com, b@example.com\"}\n", "mail_to"},
		{"bad mail_from", target + folders + "alert: {mail_to: me@example.com, mail_from: \"me@\"}\n", "mail_from"},
		{"bad smtp_port", target + folders + "alert: {smtp_port: 70000}\n", "smtp_port"},
		{"wrapping every", target + "folders: [{path: ~/a, every: -213503d}]\n", "every"},
		{"wrapping keep_all", target + folders + "retention: {keep_all: -213503d}\n", "keep_all"},
		{"wrapping no_success_for", target + folders + "alert: {no_success_for: -213503d}\n", "no_success_for"},
		{"same folder twice", target + "folders: [{path: ~/a}, {path: ~/a/}]\n", "path"},
		{"relative folder", target + "folders: [{path: Documents}]\n", "path"},
		{"no folder path", target + "folders: [{every: 1h}]\n", "path"},
		{"negated exclude", target + folders + "exclude: [a, \"!b\"]\n", "exclude"},
		{"negated exclude in a folder", target + "folders: [{path: ~/a, exclude: [\"!b\"]}]\n", "folders[0].exclude"},
		{"unknown key", target + folders + "compression: max\n", "compression"},
		{"unknown folder key", target + "folders: [{path: ~/a, evry: 1h}]\n", "evry"},
		{"password in target", "target: sftp://u12345:hunter2@host.example/backup\n" + folders, "target"},
		{"password in bad URL", "target: sftp://u12345:hunter2@host.example:x/backup\n" + folders, "target"},
		{"password in other scheme", "target: rest:https://u12345:hunter2@host.example/\n" + folders, "target"},
		{"relative local target", "target: backups\n" + folders, "target"},
		{"no user", "target: sftp://host.example/backup\n" + folders, "target"},
		{"no host", "target: sftp://u12345@/backup\n" + folders, "target"},
		{"no remote path", "target: sftp://u12345@host.example/\n" + folders, "target"},
		{"bad port", "target: sftp://u12345@host.example:0/backup\n" + folders, "target"},
		{"query in target", "target: sftp://u12345@host.example/a?b\n" + folders, "target"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Parse([]byte(tt.yaml), t.TempDir())
			if err == nil {
				t.Fatal("no error")
			}
			if !strings.Contains(err.Error(), tt.field) {
				t.Errorf("error %q does not name %q", err, tt.field)
			}
			if strings.Contains(err.Error(), "hunter2") {
				t.Errorf("error leaks the password: %q", err)
			}
		})
	}
}

func TestLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(designExample), 0o600); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	c, err := Load(path, home)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if want := filepath.Join(home, "Documents"); c.Folders[0].Path != want {
		t.Errorf("path = %q, want %q", c.Folders[0].Path, want)
	}
	if _, err := Load(path+".missing", home); err == nil {
		t.Error("no error for a missing file")
	}
}

func TestThreads(t *testing.T) {
	const text = "target: sftp://u@h/b\nfolders: [{path: ~/a}]\n"
	home := t.TempDir()
	for setting, want := range map[string]int{"": 4, "threads: 1": 1, "threads: 1000": 1000} {
		c, err := Parse([]byte(text+setting), home)
		if err != nil || c.Threads != want {
			t.Errorf("%q: %+v, %v, want %d", setting, c, err, want)
		}
		b, err := ForHomeFolder([]byte(text+setting), "darwin")
		if err != nil {
			t.Fatal(err)
		}
		if c, err := Parse(b, home); err != nil || c.Threads != want {
			t.Errorf("%q for the other system: %v\n%s", setting, err, b)
		}
	}
	without, four, two := mustParse(t, text, home), mustParse(t, text+"threads: 4", home), mustParse(t, text+"threads: 2", home)
	if without.Fingerprint() != four.Fingerprint() || four.Fingerprint() == two.Fingerprint() {
		t.Error("the fingerprint does not follow the meaning")
	}
	old := *without
	old.Threads = 0
	if old.Fingerprint() != without.Fingerprint() {
		t.Error("the default changes older fingerprints")
	}
	for _, setting := range []string{"threads: 0", "threads: -1", "threads: many"} {
		if _, err := Parse([]byte(text+setting), home); err == nil {
			t.Errorf("%q was accepted", setting)
		}
	}
}

func TestConnections(t *testing.T) {
	const text = "target: sftp://u@h/b\nfolders: [{path: ~/a}]\n"
	home := t.TempDir()
	for setting, want := range map[string]int{"": 4, "connections: 1": 1, "connections: 23": 23, "connections: 1000": 1000} {
		c, err := Parse([]byte(text+setting), home)
		if err != nil || c.Connections != want {
			t.Errorf("%q: %+v, %v, want %d", setting, c, err, want)
		}
		b, err := ForHomeFolder([]byte(text+setting), "darwin")
		if err != nil {
			t.Fatal(err)
		}
		if c, err := Parse(b, home); err != nil || c.Connections != want {
			t.Errorf("%q for the other system: %v\n%s", setting, err, b)
		}
	}
	without, four, two := mustParse(t, text, home), mustParse(t, text+"connections: 4", home), mustParse(t, text+"connections: 2", home)
	if without.Fingerprint() != four.Fingerprint() || four.Fingerprint() == two.Fingerprint() {
		t.Error("the fingerprint does not follow the meaning")
	}
	old := *without
	old.Connections = 0
	if old.Fingerprint() != without.Fingerprint() {
		t.Error("the default changes older fingerprints")
	}
	for _, setting := range []string{"connections: 0", "connections: -1", "connections: many"} {
		if _, err := Parse([]byte(text+setting), home); err == nil {
			t.Errorf("%q was accepted", setting)
		}
	}
}

func TestCloudKeepFree(t *testing.T) {
	home := t.TempDir()
	text := "target: sftp://u@h/x\nfolders: [{path: ~/a}]\n"
	for more, want := range map[string]int64{"": 0, "cloud_keep_free: 20GB\n": 0, "cloud_files: true\n": DefaultCloudKeepFree, "cloud_files: true\ncloud_keep_free: 20GB\n": 20e9} {
		if got := mustParse(t, text+more, home).CloudKeepFree; got != want {
			t.Errorf("%q: %d, want %d", more, got, want)
		}
	}
	on, more := mustParse(t, text+"cloud_files: true\n", home), mustParse(t, text+"cloud_files: true\ncloud_keep_free: 20GB\n", home)
	old := *on
	old.CloudKeepFree = 0 // as before there was such a setting
	if old.Fingerprint() != on.Fingerprint() {
		t.Error("the default changes older fingerprints")
	}
	if on.Fingerprint() == more.Fingerprint() {
		t.Error("the fingerprint does not follow the meaning")
	}
	for _, bad := range []string{"1GB", "much"} {
		if _, err := Parse([]byte(text+"cloud_keep_free: "+bad+"\n"), home); err == nil || !strings.HasPrefix(err.Error(), "cloud_keep_free: ") {
			t.Errorf("%s: %v", bad, err)
		}
	}
}

func TestCloudFiles(t *testing.T) {
	const text = "target: sftp://u@h/b\nfolders: [{path: ~/a}]\n"
	home := t.TempDir()
	without, off, on := mustParse(t, text, home), mustParse(t, text+"cloud_files: false\n", home), mustParse(t, text+"cloud_files: true\n", home)
	if without.CloudFiles || off.CloudFiles || !on.CloudFiles {
		t.Errorf("without %v, off %v, on %v", without.CloudFiles, off.CloudFiles, on.CloudFiles)
	}
	if without.Fingerprint() != off.Fingerprint() || off.Fingerprint() == on.Fingerprint() {
		t.Error("the fingerprint does not follow the meaning")
	}
	// It means the same on the other system.
	b, err := ForHomeFolder([]byte(text+"cloud_files: true\n"), "windows")
	if err != nil || !mustParse(t, string(b), t.TempDir()).CloudFiles {
		t.Errorf("for the other system: %s, %v", b, err)
	}
	// Whoever reads the file must see what is left out, also by default.
	if b, err := ForHomeFolder([]byte(text), "windows"); err != nil || !strings.Contains(string(b), "\ncloud_files: false\n") {
		t.Errorf("the default is not shown: %s, %v", b, err)
	}
}

func TestKeepAwake(t *testing.T) {
	const text = "target: sftp://u@h/b\nfolders: [{path: ~/a}]\n"
	home := t.TempDir()
	without, off, on := mustParse(t, text, home), mustParse(t, text+"keep_awake: false\n", home), mustParse(t, text+"keep_awake: true\n", home)
	if !without.KeepAwake || off.KeepAwake || !on.KeepAwake {
		t.Errorf("without %v, off %v, on %v", without.KeepAwake, off.KeepAwake, on.KeepAwake)
	}
	if without.Fingerprint() != on.Fingerprint() || off.Fingerprint() == on.Fingerprint() {
		t.Error("the fingerprint does not follow the meaning")
	}
	// From before there was such a setting.
	if got := (&Config{KeepAwake: true, OnBattery: true, History: 100}).Fingerprint(); got != "58db691b1c775b077607656be5ab9a8d590f7dbeb41756d8d39c50d3c3b635ac" {
		t.Errorf("the default changes older fingerprints: %s", got)
	}
	for setting, want := range map[string]bool{"": true, "keep_awake: false\n": false} {
		b, err := ForHomeFolder([]byte(text+setting), "windows")
		if err != nil || mustParse(t, string(b), t.TempDir()).KeepAwake != want || !strings.Contains(string(b), "\nkeep_awake: ") {
			t.Errorf("for the other system, %q: %s, %v", setting, b, err)
		}
	}
}

func TestOnBattery(t *testing.T) {
	const text = "target: sftp://u@h/b\nfolders: [{path: ~/a}]\n"
	home := t.TempDir()
	without, off, on := mustParse(t, text, home), mustParse(t, text+"on_battery: false\n", home), mustParse(t, text+"on_battery: true\n", home)
	if !without.OnBattery || off.OnBattery || !on.OnBattery {
		t.Errorf("without %v, off %v, on %v", without.OnBattery, off.OnBattery, on.OnBattery)
	}
	if without.Fingerprint() != on.Fingerprint() || off.Fingerprint() == on.Fingerprint() {
		t.Error("the fingerprint does not follow the meaning")
	}
	for setting, want := range map[string]bool{"": true, "on_battery: false\n": false} {
		b, err := ForHomeFolder([]byte(text+setting), "windows")
		if err != nil || mustParse(t, string(b), t.TempDir()).OnBattery != want || !strings.Contains(string(b), "\non_battery: ") {
			t.Errorf("for the other system, %q: %s, %v", setting, b, err)
		}
	}
}

func TestHistory(t *testing.T) {
	const text = "target: sftp://u@h/b\nfolders: [{path: ~/a}]\n"
	home := t.TempDir()
	seen := map[string]string{}
	for setting, want := range map[string]int{"": 100, "history: 100\n": 100, "history: 0\n": 0, "history: 12345\n": 12345} {
		c := mustParse(t, text+setting, home)
		if c.History != want {
			t.Errorf("%q: %d", setting, c.History)
		}
		seen[c.Fingerprint()] += setting
		b, err := ForHomeFolder([]byte(text+setting), "windows")
		if err != nil || mustParse(t, string(b), t.TempDir()).History != want || !strings.Contains(string(b), "\nhistory: ") {
			t.Errorf("for the other system, %q: %s, %v", setting, b, err)
		}
	}
	if len(seen) != 3 { // the default is the same as none
		t.Errorf("the fingerprint does not follow the meaning: %v", seen)
	}
	if _, err := Parse([]byte(text+"history: -1\n"), home); err == nil {
		t.Error("-1 was not refused")
	}
}

func TestHomeFolder(t *testing.T) {
	home := t.TempDir()
	paths := map[string]string{
		"~":      home, // which YAML reads as null
		"'~'":    home,
		"~/":     home,
		"~/a b":  filepath.Join(home, "a b"),
		`'~\a'`:  "",
		"~other": "",
		"null":   "",
		"''":     "",
		"[~]":    "",
	}
	if runtime.GOOS == "windows" {
		paths[`'~\'`] = home
		paths[`~\`] = home
		paths[`'~\a'`] = filepath.Join(home, "a")
		paths[`~\a\b`] = filepath.Join(home, "a", "b")
	}
	for in, want := range paths {
		c, err := Parse([]byte("target: sftp://u@h/b\nfolders: [{path: "+in+"}]\n"), home)
		if want == "" {
			if err == nil {
				t.Errorf("%s: got %q, want an error", in, c.Folders[0].Path)
			}
		} else if err != nil || c.Folders[0].Path != want {
			t.Errorf("%s: got %+v, error %v, want %q", in, c, err, want)
		}
	}
	if _, err := Parse([]byte("target: sftp://u@h/b\nfolders: [{every: 4h}]\n"), home); err == nil {
		t.Error("a folder without a path was accepted")
	}

	// "~" is a file name in a rule. As the home folder it would leave out everything.
	c := mustParse(t, "target: sftp://u@h/b\nexclude: ['~']\nfolders: [{path: '~', exclude: ['~\\a']}]\n", home)
	want := []string{"~", `~\a`}
	if runtime.GOOS == "windows" {
		want[1] = filepath.Join(home, "a")
	}
	if got := c.ExcludesFor(c.Folders[0]); !slices.Equal(got, want) {
		t.Errorf("rules %q, want %q", got, want)
	}
}

func TestInvalidExclude(t *testing.T) {
	const start = "target: sftp://u@h/p\nfolders: [{path: ~/a"
	for name, yaml := range map[string]string{
		"exclude":            start + "}]\nexclude: [ok, 'photos [2024']",
		"folders[0].exclude": start + ", exclude: [ok, 'photos [2024']}]",
	} {
		_, err := Parse([]byte(yaml), t.TempDir())
		if err == nil || !strings.Contains(err.Error(), name+": ") || !strings.Contains(err.Error(), `"photos [2024"`) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestUnknownSetting(t *testing.T) {
	_, err := Parse([]byte("target: sftp://u@h/p\nretentoin: {}\nfolders: [{path: ~/a, evry: 4h}]\nexclude: 3"), t.TempDir())
	if err == nil {
		t.Fatal("no error")
	}
	for _, text := range []string{
		`line 2: unknown setting "retentoin", misspelled or from a newer version of Rootcellar`,
		`line 3: unknown setting "evry", misspelled or from a newer version of Rootcellar`,
		"line 4: ",
	} {
		if !strings.Contains(err.Error(), text) {
			t.Errorf("%q does not say %q", err, text)
		}
	}
	if strings.Contains(err.Error(), "config.file") || strings.Contains(err.Error(), "struct") {
		t.Errorf("%q is for programmers", err)
	}
}
