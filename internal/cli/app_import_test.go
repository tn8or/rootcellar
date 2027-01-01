// SPDX-License-Identifier: MPL-2.0

package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/tn8or/rootcellar/internal/access"
	"github.com/tn8or/rootcellar/internal/datadir"
	"github.com/tn8or/rootcellar/internal/elevate"
	"github.com/tn8or/rootcellar/internal/engine"
	"github.com/tn8or/rootcellar/internal/restic"
	"github.com/tn8or/rootcellar/internal/service"
	"github.com/tn8or/rootcellar/internal/state"
)

var installedByApp = []string{"check", "install while install has the lock", "start"}

func TestAppInstall(t *testing.T) {
	setOnWindows(t, false)
	m := newMachine(t)
	m.save(nil)
	m.job.app = "/Applications/Rootcellar.app"
	a := m.app()
	got, err := a.Install(t.Context())
	if want := (Installed{State: "opened", App: m.job.app}); err != nil || got != want {
		t.Errorf("%+v, %v, want %+v", got, err, want)
	}
	if !slices.Equal(m.job.did, installedByApp) {
		t.Errorf("did %q", m.job.did)
	}
	if o := m.overview(a); o.Level != "ok" {
		t.Errorf("after install: %+v", o)
	}
	// Again, as after an app that was closed halfway.
	got, err = a.Install(t.Context())
	if err != nil || got.State != "opened" {
		t.Errorf("again: %+v, %v", got, err)
	}
}

func TestAppInstallTellsHowItWent(t *testing.T) {
	setOnWindows(t, false)
	for name, tc := range map[string]struct {
		change func(*machine)
		want   Installed
		code   string
		said   string
	}{
		"no access":        {func(m *machine) { m.job.refused = 1 }, Installed{State: "opened", NoFullAccess: true}, "", ""},
		"a share":          {func(m *machine) { m.job.noShare = true }, Installed{State: "opened", NoShare: true}, "", ""},
		"still starting":   {func(m *machine) { m.job.silent = true }, Installed{State: "starting"}, "", ""},
		"no network":       {func(m *machine) { m.job.found = restic.Offline.String() }, Installed{State: "waiting"}, "", ""},
		"does not run":     {func(m *machine) { m.job.broken = true }, Installed{}, "does-not-start", "service.log"},
		"does not start":   {func(m *machine) { m.job.fails = map[string]error{"start": errors.New("no luck")} }, Installed{}, "other", "no luck"},
		"cannot install":   {func(m *machine) { m.job.fails = map[string]error{"install": errors.New("no room")} }, Installed{}, "other", "no room"},
		"no app is left":   {func(m *machine) { m.job.fails = map[string]error{"install": service.ErrNoApp} }, Installed{}, "other", "downloaded app again"},
		"not the Mac app":  {func(m *machine) { m.job.fails = map[string]error{"check": errors.New("only the Mac app")} }, Installed{}, "other", "only the Mac app"},
		"another setup":    {func(m *machine) { m.job.status = service.Status{Installed: true, DataDir: "/other"} }, Installed{}, "other-setup", "/other"},
		"a window":         {func(m *machine) { m.job.takeLock("run", true) }, Installed{}, "window", "Stop the command"},
		"another command":  {func(m *machine) { m.job.takeLock("check", true) }, Installed{}, "busy", "check"},
		"not set up":       {func(m *machine) { os.Remove(m.dir.State()) }, Installed{}, "not-set-up", "set up"},
		"from before home": {func(m *machine) { m.withoutHome() }, Installed{}, "other", "whose folders"},
	} {
		t.Run(name, func(t *testing.T) {
			m := newMachine(t)
			m.save(nil)
			tc.change(m)
			got, err := m.app().Install(t.Context())
			if code(err) != tc.code || got != tc.want {
				t.Errorf("%+v, %q, want %+v, %q", got, code(err), tc.want, tc.code)
			}
			if err == nil {
				return
			}
			if e := Explain(err); !strings.Contains(e.Text+e.Do, tc.said) || strings.Contains(e.Do, "run this again") {
				t.Errorf("%q is not in %+v", tc.said, e)
			}
			if !slices.Contains([]string{"does-not-start", "other"}, tc.code) && slices.ContainsFunc(m.job.did, func(d string) bool { return !strings.HasPrefix(d, "check") }) {
				t.Errorf("did %q", m.job.did)
			}
		})
	}
}

// What was stopped is started again, whether the page waits for it or not.
func TestAppInstallIsNotCutOff(t *testing.T) {
	setOnWindows(t, false)
	m := newMachine(t)
	m.save(nil)
	m.job.status = service.Status{Installed: true}
	m.job.Start(t.Context())
	m.job.did = nil
	ctx, cancel := context.WithCancel(t.Context())
	m.job.onNote = func(what string) {
		if strings.HasPrefix(what, "stop") {
			cancel()
		}
	}
	if _, err := m.app().Install(ctx); err != nil {
		t.Error(err)
	}
	if m.job.ended != nil {
		t.Errorf("the install was cut off: %v", m.job.ended)
	}
	if !m.job.status.Running {
		t.Errorf("it is left stopped: %q", m.job.did)
	}
}

// elevated makes the app start the command install in this process, as Windows does in
// another one.
func (m *machine) elevated(a *App, before func(args []string) (int, error)) {
	a.tool = filepath.Join("app", "rootcellar.exe")
	a.program.tool = a.tool
	a.program.elevate = func(_ context.Context, program string, args []string) (int, error) {
		if program != a.tool {
			m.t.Errorf("started %q", program)
		}
		if before != nil {
			if code, err := before(args); code != 0 || err != nil {
				return code, err
			}
		}
		code := m.program.Main(m.t.Context(), args)
		return code, nil
	}
}

func TestAppInstallOnWindows(t *testing.T) {
	setOnWindows(t, true)
	m := newMachine(t)
	m.save(nil)
	a := m.app()
	var used []string
	m.elevated(a, func(args []string) (int, error) { used = args; return 0, nil })
	got, err := a.Install(t.Context())
	if err != nil || got.State != "opened" {
		t.Fatalf("%+v, %v\n%s%s", got, err, &m.out, &m.errOut)
	}
	if len(used) != 5 || used[0] != "install" || used[1] != "--report" || !regexp.MustCompile(`^[0-9a-f]{32}$`).MatchString(used[2]) ||
		used[3] != "--data-dir" || used[4] != string(m.dir) {
		t.Errorf("started with %q", used)
	}
	if m.job.job.Approved.Folder == "" {
		t.Errorf("installed %+v", m.job.job)
	}
	if m.waited != 0 {
		t.Errorf("waited %v", m.waited)
	}
	if len(m.job.reports) != 0 {
		t.Errorf("reported %q", m.job.reports)
	}
}

func TestAppInstallOnWindowsFails(t *testing.T) {
	setOnWindows(t, true)
	for name, tc := range map[string]struct {
		change func(*machine)
		before func([]string) (int, error)
		code   string
		said   string
	}{
		"the person says no": {nil, func([]string) (int, error) { return 0, elevate.ErrRefused }, "cancelled", "Nothing was changed"},
		"it cannot start":    {nil, func([]string) (int, error) { return 0, errors.New("blocked") }, "other", "blocked"},
		"it ends, silently":  {nil, func([]string) (int, error) { return 3, nil }, "other", "exit code 3"},
		"it tells why":       {func(m *machine) { m.job.fails = map[string]error{"install": errors.New("no room <b>")} }, nil, "other", "no room <b>"},
		"no answer is stored": {func(m *machine) {
			m.job.fails = map[string]error{"install": errors.New("x"), "report": errors.New("y")}
		}, nil, "other", "exit code 1"},
		"it must not ask": {nil, nil, "other", "whose folders"},
	} {
		t.Run(name, func(t *testing.T) {
			m := newMachine(t)
			m.save(nil)
			if tc.change != nil {
				tc.change(m)
			}
			before := tc.before
			if name == "it must not ask" { // as it was removed while the question was open
				before = func([]string) (int, error) { m.withoutHome(); return 0, nil }
			}
			a := m.app()
			m.elevated(a, before)
			_, err := a.Install(t.Context())
			if e := Explain(errors.Join(err)); code(err) != tc.code || !strings.Contains(e.Text+" "+e.Do, tc.said) {
				t.Errorf("%q, want %q with %q: %+v", code(err), tc.code, tc.said, e)
			}
			if m.job.status.Installed {
				t.Error("it is installed")
			}
		})
	}
	t.Run("no program", func(t *testing.T) {
		m := newMachine(t)
		m.save(nil)
		if _, err := m.app().Install(t.Context()); code(err) != "no-program" {
			t.Error(err)
		}
	})
	t.Run("before the question", func(t *testing.T) { // which is only asked if the rest is well
		m := newMachine(t)
		m.save(nil)
		m.withoutHome()
		a := m.app()
		m.elevated(a, func([]string) (int, error) { t.Error("asked"); return 1, nil })
		if _, err := a.Install(t.Context()); code(err) != "other" {
			t.Error(err)
		}
	})
}

// The flag is for the app. Another text than what it makes is refused.
func TestInstallReport(t *testing.T) {
	m := newMachine(t)
	for _, id := range []string{"x", "../../0123456789abcdef0123456789ab", strings.Repeat("A", 32)} {
		if code := m.program.Main(t.Context(), []string{"install", "--report", id, "--data-dir", string(m.dir)}); code != misuse {
			t.Errorf("%q: exit code %d", id, code)
		}
	}
	if len(m.job.did) > 0 {
		t.Errorf("did %q", m.job.did)
	}
}

func TestAppAccess(t *testing.T) {
	m := newMachine(t)
	m.save(nil)
	m.job.refused = 1
	home, was := filepath.Dir(m.folder), access.Probes
	m.withoutHome()
	if err := m.dir.SetHome(home); err != nil {
		t.Fatal(err)
	}
	access.Probes = []string{"docs/Mail"}
	t.Cleanup(func() { access.Probes = was })
	a := m.app()
	own := false // whether this program has the access
	a.hasAccess = func(*session) bool { return own }
	want := func(again bool, want Access, did ...string) {
		t.Helper()
		m.job.did = nil
		got, err := a.Access(t.Context(), again)
		if err != nil || got != want || !slices.Equal(m.job.did, did) {
			t.Errorf("%+v, %v, did %q, want %+v and %q", got, err, m.job.did, want, did)
		}
	}
	want(false, Access{})
	m.job.status.Installed = true
	m.job.Start(t.Context())
	want(false, Access{Known: true})
	m.job.refused = 1
	again := []string{"stop while run has the lock", "start"}
	want(true, Access{Known: true}, again...) // the person came back without turning it on
	own = true
	m.job.refused = 1
	want(false, Access{Known: true}, again...) // seen without a word, but only tried once
	want(false, Access{Known: true})
	want(true, Access{Known: true, Granted: true}, again...)
	want(true, Access{Known: true, Granted: true})

	if err := a.OpenAccessSettings(); err != nil || m.settings != 1 {
		t.Errorf("%v, opened %d times", err, m.settings)
	}
}

// The window can solve what it is asked to solve.
func TestOverviewOffersToInstall(t *testing.T) {
	for _, windows := range []bool{false, true} {
		setOnWindows(t, windows)
		m := newMachine(t)
		m.save(nil)
		a := m.app()
		if windows {
			m.elevated(a, nil)
		}
		o := m.overview(a)
		if p := o.Problems[0]; p.Code != "missing" || p.Fix != "install" || strings.Contains(p.Do, "install") && strings.Contains(p.Do, "run:") {
			t.Errorf("on Windows %v: %+v", windows, p)
		}
		m.job.status = service.Status{Installed: true, DataDir: t.TempDir()}
		a.forgetJob()
		if p := m.overview(a).Problems[0]; p.Code != "missing" || p.Fix != "" {
			t.Errorf("another setup: %+v", p)
		}
	}
	setOnWindows(t, false)
	m := newMachine(t)
	m.save(nil)
	m.job.fails = map[string]error{"check": errors.New("not the app")}
	if p := m.overview(m.app()).Problems[0]; p.Fix != "" || !strings.Contains(p.Do, "install") {
		t.Errorf("without the app: %+v", p)
	}
}

func TestOverviewOffersAccess(t *testing.T) {
	m := newMachine(t)
	m.job.status = service.Status{Installed: true, Running: true}
	m.save(func(s *state.State) {
		s.Problems = map[string]state.Problem{engine.AccessProblem: {Kind: restic.NoFullAccess.String(), Since: s.Folders[m.folder].LastSuccess}}
	})
	m.job.takeLock("run"+datadir.Hosted, true)
	o := m.overview(m.app())
	i := slices.IndexFunc(o.Problems, func(p Problem) bool { return p.Code == restic.NoFullAccess.String() })
	if i < 0 || o.Problems[i].Fix != "access" || o.Level != "attention" {
		t.Errorf("%+v", o)
	}
}
