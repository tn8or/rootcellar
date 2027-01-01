// SPDX-License-Identifier: MPL-2.0

package cli

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tn8or/rootcellar/internal/config"
	"github.com/tn8or/rootcellar/internal/datadir"
	"github.com/tn8or/rootcellar/internal/service"
	"github.com/tn8or/rootcellar/internal/state"
)

// withFolders gives the machine a configuration that a person has written, with the folder
// docs and another one.
func (m *machine) withFolders() (other string) {
	m.t.Helper()
	other = filepath.Join(filepath.Dir(m.folder), "music")
	if err := os.Mkdir(other, 0o700); err != nil {
		m.t.Fatal(err)
	}
	m.configure("target: '" + filepath.Join(filepath.Dir(m.folder), "backup") + "' # the disk\n" +
		"exclude:\n  # Mine\n  - '*.iso'\n  - node_modules\nfolders:\n  - path: '" + m.folder + "'\n    every: 36h # odd\n    exclude: [x]\n  - path: '" + other + "'\n")
	return other
}

func (m *machine) text() string {
	m.t.Helper()
	b, err := os.ReadFile(m.dir.Config())
	if err != nil {
		m.t.Fatal(err)
	}
	return string(b)
}

func (m *machine) folders(a *App) FolderSettings {
	m.t.Helper()
	f, err := a.Folders(m.t.Context())
	if err != nil {
		m.t.Fatal(err)
	}
	return f
}

// wantError checks an error for the window.
func wantError(t *testing.T, err error, code string, texts ...string) {
	t.Helper()
	e := (*AppError)(nil)
	if !errors.As(err, &e) || e.Code != code {
		t.Fatalf("want %s, got %#v", code, err)
	}
	for _, text := range texts {
		if !strings.Contains(e.Text+" "+e.Do, text) {
			t.Errorf("no %q in %q, %q", text, e.Text, e.Do)
		}
	}
}

func TestFolders(t *testing.T) {
	m := newMachine(t)
	other := m.withFolders()
	if err := os.Remove(other); err != nil {
		t.Fatal(err)
	}
	got := m.folders(m.app())
	home, err := m.dir.Home()
	if err != nil {
		t.Fatal(err)
	}
	if got.Version == "" || got.File != m.dir.Config() || got.OwnFiles != string(m.dir) || got.KeepAllDays != 90 || got.KeepMonthly != 12 {
		t.Errorf("%+v", got)
	}
	dev := config.AboutRule("linux", home, "node_modules")
	if want := []Rule{{Rule: "*.iso"}, {Rule: "node_modules", About: config.AboutRule(systemName, home, "node_modules")}}; dev == "" || !reflect.DeepEqual(got.Rules, want) {
		t.Errorf("rules %+v", got.Rules)
	}
	want := []FolderSetting{
		{Path: m.folder, Full: m.folder, Every: "36h", EveryText: "36 hours", Rules: []Rule{{Rule: "x"}}},
		{Path: other, Full: other, Every: "24h", EveryText: "24 hours", Rules: []Rule{}, Missing: true},
	}
	if !reflect.DeepEqual(got.Folders, want) {
		t.Errorf("folders %+v\nwant %+v", got.Folders, want)
	}
}

func TestEveryInWords(t *testing.T) {
	for every, want := range map[time.Duration][2]string{
		time.Hour: {"1h", "1 hour"}, 4 * time.Hour: {"4h", "4 hours"}, 24 * time.Hour: {"24h", "24 hours"}, 7 * 24 * time.Hour: {"7d", "7 days"},
		90 * time.Minute: {"as it was", "90 minutes"}, 49 * time.Hour: {"as it was", "49 hours"}, 72 * time.Hour: {"as it was", "3 days"}, 61 * time.Second: {"as it was", "1m1s"},
	} {
		if value, text := everyInWords("as it was", every); [2]string{value, text} != want {
			t.Errorf("%v: %s, %s", every, value, text)
		}
	}
}

func TestFoldersWithoutASetup(t *testing.T) {
	m := newMachine(t)
	m.configure("folders: nonsense\n")
	_, err := m.app().Folders(t.Context())
	wantError(t, err, "settings", m.dir.Config())
	if err := os.Remove(m.dir.Config()); err != nil {
		t.Fatal(err)
	}
	_, err = m.app().Folders(t.Context())
	wantError(t, err, "not-set-up")
}

func TestSaveFolders(t *testing.T) {
	m := newMachine(t)
	other := m.withFolders()
	if err := os.Chmod(m.dir.Config(), 0o640); err != nil {
		t.Fatal(err)
	}
	mode := func() os.FileMode {
		info, err := os.Stat(m.dir.Config())
		if err != nil {
			t.Fatal(err)
		}
		return info.Mode()
	}
	before, a, had := m.text(), m.app(), mode()
	change := config.Change{Remove: []string{other}, Every: map[string]string{m.folder: "4h"}, Exclude: config.Rules{Add: []string{"*.tmp"}}}
	if err := a.SaveFolders(t.Context(), change, m.folders(a).Version); err != nil {
		t.Fatal(err)
	}
	want := strings.NewReplacer("36h", "4h", "  - path: '"+other+"'\n", "", "  - node_modules\n", "  - node_modules\n  # Added in the app.\n  - '*.tmp'\n").Replace(before)
	if got := m.text(); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	if mode() != had {
		t.Errorf("the rights were %v and are %v", had, mode())
	}
	if got := m.folders(a).Folders; len(got) != 1 || got[0].Every != "4h" {
		t.Errorf("afterwards: %+v", got)
	}
	if len(m.job.did) > 0 {
		t.Errorf("did %q", m.job.did)
	}
}

func TestSaveFoldersRefuses(t *testing.T) {
	add := func(path string, rules ...string) config.Change {
		return config.Change{Add: []config.NewFolder{{Path: path, Every: "24h", Exclude: rules}}}
	}
	root := func(m *machine) string { return filepath.Dir(m.folder) }
	for name, tc := range map[string]struct {
		prepare func(*machine)
		change  func(m *machine, other string) config.Change
		code    string
		texts   []string // what the commands say
	}{
		"bad rule": {nil, func(*machine, string) config.Change { return config.Change{Exclude: config.Rules{Add: []string{"[a"}}} }, "refused", []string{`"[a" is not a valid pattern; a "[" needs a "]" after it`}},
		"exception": {nil, func(m *machine, _ string) config.Change {
			return config.Change{ExcludeIn: map[string]config.Rules{m.folder: {Add: []string{"!a"}}}}
		}, "refused", []string{`"!a" must not start with "!"`}},
		"target in a folder": {nil, func(m *machine, _ string) config.Change { return add(root(m)) }, "refused", []string{"must not be inside", "which is backed up"}},
		"folder in a target": {nil, func(m *machine, _ string) config.Change { return add(filepath.Join(root(m), "backup", "x")) }, "refused", []string{"must not be inside the target"}},
		"own files":          {nil, func(m *machine, _ string) config.Change { return add(filepath.Join(string(m.dir), "x")) }, "refused", []string{"holds Rootcellar's own files"}},
		"twice":              {nil, func(m *machine, _ string) config.Change { return add(m.folder) }, "refused", []string{"is listed twice"}},
		"none left":          {nil, func(m *machine, other string) config.Change { return config.Change{Remove: []string{m.folder, other}} }, "refused", []string{"t least one folder is needed"}},
		"a rule for all": {nil, func(m *machine, _ string) config.Change {
			return config.Change{Exclude: config.Rules{Add: []string{"docs"}}}
		}, "refused", []string{`"docs"`, "leaves out all of"}},
		"a folder left out": {nil, func(m *machine, _ string) config.Change { return add(filepath.Join(root(m), "node_modules")) }, "refused", []string{`"node_modules"`, "leaves out all of"}},
		"only you see it": {func(m *machine) {
			m.program.unshared = func(path, _ string) (string, bool) { return `\\server\x`, strings.HasSuffix(path, "far") }
		}, func(m *machine, _ string) config.Change { return add(filepath.Join(root(m), "far")) }, "refused", []string{"as only you see that drive", `\\server\x`}},
		"another command": {func(m *machine) { m.job.takeLock("check", true) }, func(*machine, string) config.Change { return config.Change{CloudFiles: new(bool)} }, "busy", []string{`"check"`}},
		"by hand": {func(m *machine) {
			m.configure(strings.Replace(m.text(), "exclude: [x]", "exclude: &x [x]", 1) + "    exclude: *x\n")
		}, func(m *machine, other string) config.Change {
			return config.Change{ExcludeIn: map[string]config.Rules{other: {Add: []string{"y"}}}}
		}, "by-hand", []string{"line 11", "config.yaml"}},
		"a folder that is not there": {nil, func(*machine, string) config.Change { return config.Change{Remove: []string{"/nowhere"}} }, "changed", nil},
	} {
		t.Run(name, func(t *testing.T) {
			m := newMachine(t)
			other := m.withFolders()
			if tc.prepare != nil {
				tc.prepare(m)
			}
			a, before := m.app(), m.text()
			err := a.SaveFolders(t.Context(), tc.change(m, other), m.folders(a).Version)
			wantError(t, err, tc.code, tc.texts...)
			if strings.Contains(err.Error(), "folders[") || m.text() != before {
				t.Errorf("%v\n%s", err, m.text())
			}
		})
	}
}

// What was there before the change is not the fault of it.
func TestSaveFoldersWithAnOldFault(t *testing.T) {
	m := newMachine(t)
	m.withFolders()
	m.configure(strings.Replace(m.text(), "[x]", "[docs]", 1))
	m.program.unshared = func(path, _ string) (string, bool) { return "", path == m.folder }
	a := m.app()
	if err := a.SaveFolders(t.Context(), config.Change{Exclude: config.Rules{Add: []string{"y"}}}, m.folders(a).Version); err != nil {
		t.Error(err)
	}
}

func TestSaveFoldersThatWereChanged(t *testing.T) {
	m := newMachine(t)
	m.withFolders()
	a := m.app()
	version := m.folders(a).Version
	m.configure(m.text() + "# by hand\n")
	before := m.text()
	err := a.SaveFolders(t.Context(), config.Change{Exclude: config.Rules{Add: []string{"y"}}}, version)
	wantError(t, err, "changed", "Nothing was saved")
	if m.text() != before {
		t.Error("it was saved")
	}
}

func TestUseSettings(t *testing.T) {
	const hosted = "run" + datadir.Hosted
	on := service.Status{Installed: true, Running: true}
	now := time.Now()
	for name, tc := range map[string]struct {
		job    service.Status
		holder string
		same   bool // it has the settings already
		change func(*machine)
		did    []string
		want   string
		code   string
		texts  []string
		asked  bool // for the backup that was stopped
	}{
		"runs":          {job: on, holder: hosted, did: []string{"stop while run has the lock", "start"}, want: "used"},
		"runs, same":    {job: on, holder: hosted, same: true, want: "used"},
		"stopped":       {job: service.Status{Installed: true}, want: "waits"},
		"not installed": {want: "waits"},
		"in a window":   {holder: "run", want: "window"},
		"cannot stop": {job: on, holder: hosted, change: func(m *machine) { m.job.fails = map[string]error{"stop": errors.New("no stop")} },
			did: []string{"stop while run has the lock"}, code: "not-used", texts: []string{"are saved", "no stop"}},
		"cannot start": {job: on, holder: hosted, change: func(m *machine) { m.job.fails = map[string]error{"start": errors.New("no start")} },
			did: []string{"stop while run has the lock", "start"}, code: "not-started", texts: []string{"are saved", "no start", "No backups are made", "press Start"}},
		"does not start": {job: on, holder: hosted, change: func(m *machine) { m.job.broken = true },
			did: []string{"stop while run has the lock", "start"}, code: "not-started", texts: []string{"are saved", "No backups are made", "service.log"}},
		"a backup runs": {job: on, holder: hosted, change: func(m *machine) {
			m.setFolder(state.FolderState{LastSuccess: now.Add(-time.Hour), NoSuccessSince: now.Add(-time.Hour), LastAttempt: now.Add(-time.Minute)})
		}, did: []string{"stop while run has the lock", "start"}, want: "used", asked: true},
		"a backup that is due runs": {job: on, holder: hosted, change: func(m *machine) {
			m.setFolder(state.FolderState{LastSuccess: now.Add(-50 * time.Hour), NoSuccessSince: now.Add(-50 * time.Hour), LastAttempt: now.Add(-time.Minute)})
		}, did: []string{"stop while run has the lock", "start"}, want: "used"},
	} {
		t.Run(name, func(t *testing.T) {
			m := newMachine(t)
			m.save(nil)
			m.job.status = tc.job
			if tc.holder != "" {
				m.job.takeLock(tc.holder, tc.same)
			}
			if tc.change != nil {
				tc.change(m)
			}
			got, err := m.app().UseSettings(t.Context())
			if tc.code != "" {
				wantError(t, err, tc.code, tc.texts...)
			} else if err != nil || got != tc.want {
				t.Errorf("%q, %v", got, err)
			}
			did := slices.DeleteFunc(m.job.did, func(d string) bool { return strings.HasPrefix(d, "query") })
			if !slices.Equal(did, tc.did) {
				t.Errorf("did %q", did)
			}
			if m.dir.BackupRequested(m.folder) != tc.asked {
				t.Errorf("asked for the backup again: %v", !tc.asked)
			}
		})
	}
}

func TestNewFolder(t *testing.T) {
	m := newMachine(t)
	other := m.withFolders()
	root, a := filepath.Dir(m.folder), m.app()
	inner := filepath.Join(other, "jazz")
	home := filepath.Join(root, "anna")
	if err := errors.Join(os.Mkdir(inner, 0o700), os.Remove(m.dir.HomeFile()), m.dir.SetHome(home), os.MkdirAll(filepath.Join(home, "My files"), 0o700)); err != nil {
		t.Fatal(err)
	}
	there := []string{m.folder, other, "~/My files"}
	for path, want := range map[string]struct{ written, note, code string }{
		filepath.Join(home, "x y"):        {written: "~/x y"},
		home:                              {written: "~", note: `"~/My files" is in it`},
		inner:                             {written: inner, note: `It is in "` + other + `", which is backed up already`},
		other:                             {code: "there"},
		filepath.Join(home, "My files"):   {code: "there"},
		filepath.Join(string(m.dir), "x"): {code: "refused"},
		root:                              {code: "refused"},
		filepath.Join(root, "backup"):     {code: "refused"},
	} {
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
		got, err := a.NewFolder(t.Context(), path, there)
		if want.code != "" {
			wantError(t, err, want.code)
			if strings.Contains(err.Error(), "folders[") {
				t.Error(err)
			}
			continue
		}
		if err != nil || got.Path != want.written || got.Full != path || !strings.Contains(strings.Join(got.Notes, " "), want.note) || (want.note == "") != (len(got.Notes) == 0) {
			t.Errorf("%s: %+v, %v", path, got, err)
		}
	}
	was := isShare
	t.Cleanup(func() { isShare = was })
	isShare = func(path string) bool { return path == inner }
	if got, err := a.NewFolder(t.Context(), inner, nil); err != nil || len(got.Notes) != 1 || !strings.Contains(got.Notes[0], "as this computer, and not as you") {
		t.Errorf("a share: %+v, %v", got, err)
	}
	m.program.unshared = func(path, _ string) (string, bool) { return "", path == inner }
	_, err := m.app().NewFolder(t.Context(), inner, nil)
	wantError(t, err, "refused", "he background job cannot open", "If it is a disk, connect it")
}

func TestNewRule(t *testing.T) {
	m := newMachine(t)
	a := m.app()
	home := filepath.Join(filepath.Dir(m.folder), "anna") // as that of the test may be around its folder
	if err := errors.Join(os.Remove(m.dir.HomeFile()), m.dir.SetHome(home)); err != nil {
		t.Fatal(err)
	}
	folders := []string{m.folder, "~"}
	for rule, want := range map[string]string{" *.iso ": "*.iso", "~/Downloads": "~/Downloads"} {
		if got, err := a.NewRule(t.Context(), rule, folders); err != nil || got.Rule != want {
			t.Errorf("%q: %+v, %v", rule, got, err)
		}
	}
	for rule, text := range map[string]string{"  ": "No rule", "[a": "not a valid pattern", "!a": "must not start", "docs": "leaves out all of", filepath.Dir(home): "leaves out all of"} {
		_, err := a.NewRule(t.Context(), rule, folders)
		wantError(t, err, "bad-rule", text)
	}

	odd := filepath.Join(m.folder, "a [1]")
	if got, err := a.RuleForPath(t.Context(), odd, folders); err != nil || got.Rule != filepath.Join(m.folder, "a [[]1]") {
		t.Errorf("%+v, %v", got, err)
	}
	if got, err := a.RuleForPath(t.Context(), filepath.Join(home, "x"), folders); err != nil || got.Rule != "~/x" {
		t.Errorf("%+v, %v", got, err)
	}
	_, err := a.RuleForPath(t.Context(), filepath.Join(filepath.Dir(m.folder), "music"), folders[:1])
	wantError(t, err, "outside", "music")
	_, err = a.RuleForPath(t.Context(), m.folder, folders[:1])
	wantError(t, err, "bad-rule", "leaves out all of")
}
