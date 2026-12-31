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
	calls     []string
	paused    time.Duration
	leaving   bool
	whilePlay func(command string)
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
		replace:    replaceApp,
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
		"Contents/Info.plist":                   "<key>CFBundleIdentifier</key>\n\t<string>dk.rootcellar.app</string>",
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
		return target + " = {\n\tactive count = 1\n\ttype = LaunchAgent\n\tstate = " + m.state + "\n\n\tprogram = x\n\tendpoints = {\n\t\tstate = active\n\t}\n}\n", 0, nil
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
	program, err := m.Install(t.Context(), Job{DataDir: "/data & more"})
	app := filepath.Join(m.shared, "Rootcellar.app")
	if err != nil || program != filepath.Join(app, programInApp) {
		t.Fatalf("%q, %v", program, err)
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
	if status, err := m.Query(); status != (Status{Installed: true}) || err != nil {
		t.Errorf("installed: %+v, %v", status, err)
	}
	if err := m.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(m.calls, "bootstrap gui/501 "+m.jobFile()) {
		t.Errorf("launchctl was called with %q", m.calls)
	}
	if status, err := m.Query(); status != (Status{Installed: true, Running: true}) || err != nil {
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
	if again, err := m.Install(t.Context(), Job{}); err != nil || again != program {
		t.Errorf("%q, %v", again, err)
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
}

func TestInstallWithoutTheSharedFolder(t *testing.T) {
	m := newMac(t)
	m.launchAgent.replace = func(app, folder string) error {
		if folder == m.shared {
			return &os.PathError{Op: "mkdir", Path: folder, Err: os.ErrPermission}
		}
		return replaceApp(app, folder)
	}
	own := filepath.Join(m.home, "Applications")
	for range 2 { // the second time from the installed copy
		program, err := m.Install(t.Context(), Job{})
		if want := filepath.Join(own, "Rootcellar.app", programInApp); err != nil || program != want {
			t.Fatalf("%q, %v, want %q", program, err, want)
		}
		m.app = filepath.Join(own, "Rootcellar.app")
		m.wantVersion(m.app, "new")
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
	if err := replaceApp(m.app, m.shared); err == nil {
		t.Error("the copy did not fail")
	}
	m.wantVersion(old, "old")
	wantOnly(t, m.shared, "Rootcellar.app")

	// The new one cannot be moved into place.
	if err := swap(filepath.Join(m.home, "gone"), old, filepath.Join(m.home, "aside")); err == nil {
		t.Error("the swap did not fail")
	}
	m.wantVersion(old, "old")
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
	const link = "https://github.com/tn8or/rootcellar/releases/download/dev/Rootcellar-mac.zip"
	if err := m.Check(); err == nil || !strings.Contains(err.Error(), link) {
		t.Errorf("outside the app: %v", err)
	}
	if _, err := m.Install(t.Context(), Job{}); err == nil {
		t.Error("it was installed without an app")
	}
}
