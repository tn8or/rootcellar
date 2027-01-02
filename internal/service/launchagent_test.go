// SPDX-License-Identifier: MPL-2.0

package service

import (
	"context"
	"encoding/xml"
	"errors"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

const target = "gui/501/dk.rootcellar.agent"

// mac is a Mac with launchd, and a downloaded Rootcellar.app that is not installed.
type mac struct {
	launchAgent
	t         *testing.T
	home      string
	app       string // the one with the program that runs
	shared    string // the first of the two folders for apps
	loaded    bool
	state     string
	disabled  string // what print-disabled says about the job
	slow      int    // how often print still finds the job after bootout
	refuse    int    // how often bootstrap fails
	code      int    // with this exit code
	args      []string
	calls     []string
	paused    time.Duration
	leaving   bool
	whilePlay func(command string)
}

// twoRenames is for a file system that cannot swap in one step, and works anywhere.
var twoRenames = mover{exchange: func(string, string) error { return errors.ErrUnsupported }, rename: os.Rename}

// oneStep swaps as macOS can, and fails if that is not all that is needed.
func oneStep(t *testing.T) mover {
	return mover{exchange: func(a, b string) error {
		aside := a + " aside"
		if _, err := os.Stat(b); err != nil {
			return err
		}
		return errors.Join(os.Rename(b, aside), os.Rename(a, b), os.Rename(aside, a))
	}, rename: func(from, to string) error {
		if _, err := os.Stat(from); err == nil {
			t.Errorf("%s was moved to %s in a step of its own", from, to)
		}
		return os.Rename(from, to)
	}}
}

func newMac(t *testing.T) *mac {
	dir := t.TempDir()
	m := &mac{t: t, home: filepath.Join(dir, "home"), app: filepath.Join(dir, "Downloads", "Rootcellar 2.app"), shared: filepath.Join(dir, "Applications"), state: "running", code: 5}
	for _, d := range []string{m.home, m.shared} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	m.makeApp(m.app, "new")
	m.launchAgent = launchAgent{
		uid: 501, shared: m.shared,
		homeDir:    func() (string, error) { return m.home, nil },
		executable: func() (string, error) { return filepath.Join(m.app, programInApp), nil },
		launchctl:  m.play,
		replace:    twoRenames.replaceApp,
		pause: func(ctx context.Context, d time.Duration) error {
			m.paused += d
			return ctx.Err()
		},
	}
	return m
}

func (m *mac) makeApp(app, version string) {
	m.t.Helper()
	for name, content := range map[string]string{
		programInApp:                            version,
		"Contents/Info.plist":                   "<key>CFBundleIdentifier</key>\n\t<string>dk.rootcellar.app</string>\n\t<key>CFBundleShortVersionString</key>\n\t<string>" + version + "</string>",
		"Contents/_CodeSignature/CodeResources": "signature of " + version,
	} {
		path := filepath.Join(app, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			m.t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o700); err != nil {
			m.t.Fatal(err)
		}
	}
}

// play is launchctl.
func (m *mac) play(_ context.Context, args ...string) (string, int, error) {
	m.calls = append(m.calls, strings.Join(args, " "))
	if m.whilePlay != nil {
		m.whilePlay(args[0])
	}
	switch args[0] {
	case "print":
		if m.leaving {
			if m.slow--; m.slow < 0 {
				m.loaded, m.leaving = false, false
			}
		}
		if !m.loaded {
			return "Bad request.\nCould not find service \"dk.rootcellar.agent\" in domain for user gui: 501\n", 113, nil
		}
		args := ""
		for _, arg := range m.args {
			args += "\t\t" + arg + "\n"
		}
		return target + " = {\n\tactive count = 1\n\ttype = LaunchAgent\n\tstate = " + m.state + "\n\n\tprogram = x\n\targuments = {\n" + args + "\t}\n\n\tendpoints = {\n\t\tstate = active\n\t}\n}\n", 0, nil
	case "print-disabled":
		return "\tdisabled services = {\n\t\t\"com.example.other\" => disabled\n" + m.disabled + "\t}\n", 0, nil
	case "bootout":
		m.leaving = true
		return "", 0, nil
	case "bootstrap":
		if m.refuse > 0 || m.loaded {
			m.refuse--
			return "Bootstrap failed: 5: Input/output error\nTry re-running the command as root for richer errors.\n", m.code, nil
		}
		m.loaded = true
		return "", 0, nil
	}
	m.t.Errorf("launchctl %q", args)
	return "", 1, nil
}

func (m *mac) jobFile() string {
	return filepath.Join(m.home, "Library", "LaunchAgents", "dk.rootcellar.agent.plist")
}

func (m *mac) wantVersion(app, want string) {
	m.t.Helper()
	for _, name := range []string{programInApp, "Contents/_CodeSignature/CodeResources"} {
		b, err := os.ReadFile(filepath.Join(app, name))
		if err != nil || !strings.HasSuffix(string(b), want) {
			m.t.Errorf("%s of %s has %q, %v, want %q", name, app, b, err, want)
		}
	}
}

// wantOnly fails if there is anything else in a folder, such as half a copy.
func wantOnly(t *testing.T, folder string, want ...string) {
	t.Helper()
	entries, err := os.ReadDir(folder)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if err != nil || !slices.Equal(names, want) {
		t.Errorf("%s has %q, %v, want %q", folder, names, err, want)
	}
}

// readPlist returns the keys and values, as a Mac would read them.
func readPlist(t *testing.T, b []byte) map[string]any {
	t.Helper()
	type node struct {
		XMLName xml.Name
		Text    string `xml:",chardata"`
		Nodes   []node `xml:",any"`
	}
	var root node
	if err := xml.Unmarshal(b, &root); err != nil {
		t.Fatalf("%v in\n%s", err, b)
	}
	var value func(n node) any
	value = func(n node) any {
		switch n.XMLName.Local {
		case "dict":
			all := map[string]any{}
			for i := 0; i+1 < len(n.Nodes); i += 2 {
				all[n.Nodes[i].Text] = value(n.Nodes[i+1])
			}
			return all
		case "array":
			var all []any
			for _, item := range n.Nodes {
				all = append(all, value(item))
			}
			return all
		case "true", "false":
			return n.XMLName.Local == "true"
		}
		return n.XMLName.Local + " " + n.Text
	}
	return value(root.Nodes[0]).(map[string]any)
}

func TestPlist(t *testing.T) {
	const program = "/Users/anna/Applications/Rootcellar.app/Contents/MacOS/rootcellar"
	const dataDir = `/Users/anna/a <b> & "c" 'd' æ`
	want := map[string]any{
		"Label":                       "string dk.rootcellar.agent",
		"ProgramArguments":            []any{"string " + program, "string run", "string --data-dir", "string " + dataDir},
		"RunAtLoad":                   true,
		"KeepAlive":                   map[string]any{"SuccessfulExit": false},
		"ThrottleInterval":            "integer 60",
		"ExitTimeOut":                 "integer 45",
		"ProcessType":                 "string Standard",
		"AssociatedBundleIdentifiers": "string dk.rootcellar.app",
		"EnvironmentVariables":        map[string]any{"ROOTCELLAR_HOSTED": "string 1"},
	}
	if got := readPlist(t, jobPlist(program, dataDir)); !reflect.DeepEqual(got, want) {
		t.Errorf("got  %v\nwant %v", got, want)
	}
	want["ProgramArguments"] = []any{"string " + program, "string run"}
	if got := readPlist(t, jobPlist(program, "")); !reflect.DeepEqual(got, want) {
		t.Errorf("without a data folder: got  %v\nwant %v", got, want)
	}
}

func TestInstallLaunchAgent(t *testing.T) {
	m := newMac(t)
	if status, err := m.Query(); status != (Status{}) || err != nil {
		t.Errorf("before: %+v, %v", status, err)
	}
	installed, err := m.Install(t.Context(), Job{DataDir: "/data & more"})
	app, program := filepath.Join(m.shared, "Rootcellar.app"), installed.Program
	if err != nil || installed.Other != "" || program != filepath.Join(app, programInApp) {
		t.Fatalf("%+v, %v", installed, err)
	}
	m.wantVersion(app, "new")
	wantOnly(t, m.shared, "Rootcellar.app")
	b, err := os.ReadFile(m.jobFile())
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != string(jobPlist(program, "/data & more")) {
		t.Errorf("the job is\n%s", b)
	}
	if status, err := m.Query(); status != (Status{Installed: true, DataDir: "/data & more", App: app}) || err != nil {
		t.Errorf("installed: %+v, %v", status, err)
	}
	if err := m.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(m.calls, "bootstrap gui/501 "+m.jobFile()) {
		t.Errorf("launchctl was called with %q", m.calls)
	}
	if status, err := m.Query(); status != (Status{Installed: true, Running: true, DataDir: "/data & more", App: app}) || err != nil {
		t.Errorf("started: %+v, %v", status, err)
	}

	// A newer one replaces it, and a job that is still there is stopped first.
	m.makeApp(m.app, "newer")
	m.whilePlay = func(string) { m.wantVersion(app, "new") }
	if _, err := m.Install(t.Context(), Job{}); err != nil {
		t.Fatal(err)
	}
	m.whilePlay = nil
	m.wantVersion(app, "newer")
	wantOnly(t, m.shared, "Rootcellar.app")
	if m.loaded {
		t.Error("the old job is still there")
	}

	// From the installed copy, only the job is written.
	before, err := os.Stat(app)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(m.jobFile()); err != nil {
		t.Fatal(err)
	}
	m.app = app
	installed.Version = "newer" // and nothing is replaced
	if again, err := m.Install(t.Context(), Job{}); err != nil || again != installed {
		t.Errorf("%+v, %v", again, err)
	}
	if after, err := os.Stat(app); err != nil || !os.SameFile(before, after) {
		t.Errorf("the app was replaced with itself: %v", err)
	}

	if err := m.Uninstall(t.Context()); err != nil {
		t.Fatal(err)
	}
	if status, err := m.Query(); status != (Status{}) || err != nil {
		t.Errorf("uninstalled: %+v, %v", status, err)
	}
	if err := m.Uninstall(t.Context()); err != nil {
		t.Errorf("a second time: %v", err)
	}
	m.wantVersion(app, "newer") // it can still restore
}

func TestInstallWithoutTheSharedFolder(t *testing.T) {
	m := newMac(t)
	m.launchAgent.replace = func(app, folder string) error {
		if folder == m.shared {
			return &os.PathError{Op: "mkdir", Path: folder, Err: os.ErrPermission}
		}
		return twoRenames.replaceApp(app, folder)
	}
	shared := filepath.Join(m.shared, "Rootcellar.app")
	m.makeApp(shared, "of another user")
	own := filepath.Join(m.home, "Applications")
	for _, before := range []string{"", ""} { // the second time from the installed copy
		installed, err := m.Install(t.Context(), Job{})
		if want := (Installed{Program: filepath.Join(own, "Rootcellar.app", programInApp), Version: "new", Before: before, Other: shared}); err != nil || installed != want {
			t.Fatalf("%+v, %v, want %+v", installed, err, want)
		}
		m.app = filepath.Join(own, "Rootcellar.app")
		m.wantVersion(m.app, "new")
		m.wantVersion(shared, "of another user")
	}

	// Any other problem is told, and nothing is put elsewhere.
	m = newMac(t)
	full := errors.New("no space left")
	m.launchAgent.replace = func(string, string) error { return full }
	if _, err := m.Install(t.Context(), Job{}); !errors.Is(err, full) {
		t.Errorf("got %v", err)
	}
	if _, err := os.Stat(m.jobFile()); err == nil {
		t.Error("a job was written without an app")
	}
}

func TestReplaceAppKeepsTheOldOne(t *testing.T) {
	m := newMac(t)
	old := filepath.Join(m.shared, "Rootcellar.app")
	m.makeApp(old, "old")

	// It has something that cannot be copied, after files that can. The path of a socket
	// must be short.
	t.Chdir(filepath.Join(m.app, "Contents"))
	socket, err := net.Listen("unix", "z")
	if err != nil {
		t.Fatal(err)
	}
	defer socket.Close()
	if err := twoRenames.replaceApp(m.app, m.shared); err == nil {
		t.Error("the copy did not fail")
	}
	m.wantVersion(old, "old")
	wantOnly(t, m.shared, "Rootcellar.app")

	socket.Close()

	// The new one cannot be moved into place.
	broken := mover{exchange: twoRenames.exchange, rename: func(from, to string) error {
		if to == old && filepath.Base(from) == "Rootcellar.app" {
			return os.ErrPermission
		}
		return os.Rename(from, to)
	}}
	if err := broken.replaceApp(m.app, m.shared); !errors.Is(err, os.ErrPermission) || errors.Is(err, ErrNoApp) {
		t.Errorf("got %v", err)
	}
	m.wantVersion(old, "old")
	wantOnly(t, m.shared, "Rootcellar.app")

	// And the old one cannot be moved back. It must not be lost, and nothing may be
	// installed elsewhere as if it had only been refused.
	broken.rename = func(from, to string) error {
		if to == old {
			return os.ErrPermission
		}
		return os.Rename(from, to)
	}
	m.launchAgent.replace = broken.replaceApp
	_, err = m.Install(t.Context(), Job{})
	kept, globErr := filepath.Glob(filepath.Join(m.shared, ".rootcellar-*", "Old Rootcellar.app"))
	if len(kept) != 1 || globErr != nil {
		t.Fatalf("the old app is at %q, %v", kept, globErr)
	}
	m.wantVersion(kept[0], "old")
	if !errors.Is(err, ErrNoApp) || !strings.Contains(err.Error(), kept[0]) {
		t.Errorf("it does not say where the old app is: %v", err)
	}
	if exists(filepath.Join(m.home, "Applications")) {
		t.Error("it was installed elsewhere")
	}

	// It goes when a new one is in place.
	m.launchAgent.replace = twoRenames.replaceApp
	if _, err := m.Install(t.Context(), Job{}); err != nil {
		t.Fatal(err)
	}
	m.wantVersion(old, "new")
	wantOnly(t, m.shared, "Rootcellar.app")
}

func TestReplaceAppInOneStep(t *testing.T) {
	m := newMac(t)
	installed := filepath.Join(m.shared, "Rootcellar.app")
	m.makeApp(installed, "old")
	if err := oneStep(t).replaceApp(m.app, m.shared); err != nil {
		t.Fatal(err)
	}
	m.wantVersion(installed, "new")
	wantOnly(t, m.shared, "Rootcellar.app")
}

func TestCopyKeepsPermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no such permissions")
	}
	m := newMac(t)
	want := map[string]os.FileMode{".": 0o777, "Contents": 0o775, "Contents/Info.plist": 0o666, programInApp: 0o777}
	for name, mode := range want { // more than the usual umask lets through
		if err := os.Chmod(filepath.Join(m.app, name), mode); err != nil {
			t.Fatal(err)
		}
	}
	if err := twoRenames.replaceApp(m.app, m.shared); err != nil {
		t.Fatal(err)
	}
	for name, mode := range want {
		if info, err := os.Stat(filepath.Join(m.shared, "Rootcellar.app", name)); err != nil || info.Mode().Perm() != mode {
			t.Errorf("%s: %v, %v, want %v", name, info.Mode(), err, mode)
		}
	}
}

// With sudo, launchd is asked about the jobs of root, where there is none.
func TestRootIsRefused(t *testing.T) {
	m := newMac(t)
	if _, err := m.Install(t.Context(), Job{}); err != nil {
		t.Fatal(err)
	}
	m.loaded, m.uid, m.calls = true, 0, nil
	_, query := m.Query()
	_, install := m.Install(t.Context(), Job{})
	for name, err := range map[string]error{"check": m.Check(), "install": install, "uninstall": m.Uninstall(t.Context()),
		"start": m.Start(t.Context()), "stop": m.Stop(t.Context()), "query": query} {
		if !errors.Is(err, errRoot) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if len(m.calls) > 0 || !exists(m.jobFile()) {
		t.Errorf("it did something: %q", m.calls)
	}
}

func TestQueryReadsTheJob(t *testing.T) {
	m := newMac(t)
	if err := os.MkdirAll(filepath.Dir(m.jobFile()), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, dataDir := range []string{"", `/Users/anna/a <b> & "c" 'd' æ`} {
		if err := os.WriteFile(m.jobFile(), jobPlist("/gone/Rootcellar.app/"+programInApp, dataDir), 0o600); err != nil {
			t.Fatal(err)
		}
		if got, err := m.Query(); err != nil || got != (Status{Installed: true, DataDir: dataDir}) {
			t.Errorf("%+v, %v", got, err)
		}
	}
	if err := os.WriteFile(m.jobFile(), []byte("nonsense"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Query(); err == nil || !strings.Contains(err.Error(), m.jobFile()) {
		t.Errorf("got %v", err)
	}

	// The file was removed by hand, but launchd still knows the job.
	if err := os.Remove(m.jobFile()); err != nil {
		t.Fatal(err)
	}
	m.loaded, m.args = true, []string{"/x/Rootcellar.app/" + programInApp, "run", "--data-dir", "/data & <more>"}
	if got, err := m.Query(); err != nil || got != (Status{Installed: true, Running: true, DataDir: "/data & <more>"}) {
		t.Errorf("%+v, %v", got, err)
	}
}

func TestStopWaits(t *testing.T) {
	m := newMac(t)
	if err := m.Stop(t.Context()); err != nil || slices.ContainsFunc(m.calls, func(c string) bool { return strings.HasPrefix(c, "bootout") }) {
		t.Errorf("without a job: %v, %q", err, m.calls)
	}
	m.loaded, m.slow = true, 7
	if err := m.Stop(t.Context()); err != nil || m.loaded || m.paused != 7*jobPoll {
		t.Errorf("%v, loaded %t, after %s", err, m.loaded, m.paused)
	}
	m.loaded, m.slow, m.paused = true, 1e6, 0
	if err := m.Stop(t.Context()); err == nil || !strings.Contains(err.Error(), "did not stop") || m.paused != stopLimit {
		t.Errorf("%v, after %s", err, m.paused)
	}
}

func TestStart(t *testing.T) {
	m := newMac(t)
	m.refuse = 2
	if err := m.Start(t.Context()); err != nil || !m.loaded {
		t.Errorf("macOS was not ready: %v, loaded %t", err, m.loaded)
	}
	m.calls = nil
	if err := m.Start(t.Context()); err != nil || !slices.Equal(m.calls, []string{"print " + target}) {
		t.Errorf("it runs already: %v, %q", err, m.calls)
	}
	m.state = "not running" // it has ended by itself
	if status, err := m.Query(); status != (Status{Installed: true}) || err != nil {
		t.Errorf("it has ended, and its file is gone: %+v, %v", status, err)
	}
	m.calls = nil
	if err := m.Start(t.Context()); err != nil || !slices.Contains(m.calls, "bootout "+target) || !m.loaded {
		t.Errorf("it has ended: %v, %q", err, m.calls)
	}

	m = newMac(t)
	m.refuse = 1e6
	err := m.Start(t.Context())
	if err == nil || !strings.Contains(err.Error(), "Input/output error") || strings.Contains(err.Error(), "as root") {
		t.Errorf("got %v", err)
	}
	m.code = 125
	if err := m.Start(t.Context()); err == nil || !strings.Contains(err.Error(), "logged in") {
		t.Errorf("got %v", err)
	}
}

func TestStartOfJobThatIsTurnedOff(t *testing.T) {
	for _, word := range []string{"disabled", "true"} { // the second is from older versions
		m := newMac(t)
		m.disabled = "\t\t\"dk.rootcellar.agent\" => " + word + "\n"
		err := m.Start(t.Context())
		if err == nil || !strings.Contains(err.Error(), "System Settings, General, Login Items") || m.loaded {
			t.Errorf("%s: %v, loaded %t", word, err, m.loaded)
		}
	}
	for _, word := range []string{"enabled", "false"} {
		m := newMac(t)
		m.disabled = "\t\t\"dk.rootcellar.agent\" => " + word + "\n"
		if err := m.Start(t.Context()); err != nil {
			t.Errorf("%s: %v", word, err)
		}
	}
}

func TestCheckLaunchAgent(t *testing.T) {
	m := newMac(t)
	if err := m.Check(); err != nil {
		t.Error(err)
	}
	m.uid = 0
	if err := m.Check(); err == nil || !strings.Contains(err.Error(), "sudo") {
		t.Errorf("as root: %v", err)
	}
	m.uid = 501
	m.app = filepath.Join(m.home, "somewhere") // no Info.plist
	if err := os.MkdirAll(filepath.Join(m.app, "Contents", "MacOS"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(m.app, programInApp), nil, 0o700); err != nil {
		t.Fatal(err)
	}
	const link = "https://github.com/tn8or/rootcellar/releases/latest/download/Rootcellar-mac.zip"
	if err := m.Check(); err == nil || !strings.Contains(err.Error(), link) {
		t.Errorf("outside the app: %v", err)
	}
	if _, err := m.Install(t.Context(), Job{}); err == nil {
		t.Error("it was installed without an app")
	}
}

// An old download can be installed by mistake, so a person must see which one it was.
func TestInstallTellsTheVersions(t *testing.T) {
	m := newMac(t)
	want := func(version, before string) {
		t.Helper()
		if got, err := m.Install(t.Context(), Job{}); err != nil || got.Version != version || got.Before != before {
			t.Errorf("%+v, %v, want %q before %q", got, err, version, before)
		}
	}
	want("new", "")
	m.makeApp(m.app, "0.1.7")
	want("0.1.7", "new")
	want("0.1.7", "0.1.7")
	if err := os.WriteFile(filepath.Join(m.shared, "Rootcellar.app", "Contents", "Info.plist"), []byte("nonsense"), 0o600); err != nil {
		t.Fatal(err)
	}
	want("0.1.7", "")
}

// An older download is known as that before it takes the place of a newer app.
func TestMacCopies(t *testing.T) {
	m := newMac(t)
	shared, own := filepath.Join(m.shared, "Rootcellar.app"), filepath.Join(m.home, "Applications", "Rootcellar.app")
	want := func(newest string, placed ...Copy) {
		t.Helper()
		got, err := m.Copies("")
		if err != nil || !sameFile(got.This.Path, m.app) || !slices.Equal(got.Placed, placed) {
			t.Errorf("%+v, %v, want %+v", got, err, placed)
		}
		if copy, found := got.Newer(); copy.Path != newest || found != (newest != "") {
			t.Errorf("newer: %+v, %v", copy, found)
		}
	}
	want("")
	m.makeApp(m.app, "0.1.42")
	m.makeApp(shared, "0.1.41")
	want("", Copy{shared, "0.1.41", false})
	m.makeApp(own, "0.1.43")
	want(own, Copy{shared, "0.1.41", false}, Copy{own, "0.1.43", false})
	m.makeApp(shared, "0.1.50")
	want(shared, Copy{shared, "0.1.50", false}, Copy{own, "0.1.43", false})
	m.app = own // which install leaves where it is
	want("", Copy{shared, "0.1.50", false}, Copy{own, "0.1.43", true})
}
