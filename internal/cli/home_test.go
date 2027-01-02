// SPDX-License-Identifier: MPL-2.0

package cli

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/tn8or/rootcellar/internal/state"
	"github.com/tn8or/rootcellar/internal/transfer"
)

// setHome makes path the home folder of the person who runs the program.
func setHome(t *testing.T, path string) {
	t.Setenv("HOME", path)
	t.Setenv("USERPROFILE", path)
}

// withoutHome makes the setup one from before the home folder was saved.
func (m *machine) withoutHome() {
	m.t.Helper()
	if err := os.Remove(m.dir.HomeFile()); err != nil {
		m.t.Fatal(err)
	}
}

func (m *machine) wantHome(want string) {
	m.t.Helper()
	b, err := os.ReadFile(m.dir.HomeFile())
	if want == "" {
		if !errors.Is(err, fs.ErrNotExist) {
			m.t.Errorf("the home folder %q is saved, %v", b, err)
		}
		return
	}
	if got, homeErr := m.dir.Home(); err != nil || homeErr != nil || got != want {
		m.t.Errorf("home %q, %v, %v, want %q", got, err, homeErr, want)
	}
}

// SYSTEM, or an administrator who helps, has another home folder than the person who made
// the setup.
func TestHomeIsThatOfTheSetup(t *testing.T) {
	m := newMachine(t)
	root := filepath.Dir(m.folder)
	anna, other := filepath.Join(root, "anna"), filepath.Join(root, "other")
	m.configure("target: '" + filepath.Join(root, "backup") + "'\nfolders: [{path: ~/Documents}]\nexclude: [~/Documents/cache]\n")
	if err := m.dir.SetHome(anna); err != nil {
		t.Fatal(err)
	}
	setHome(t, other)
	documents := filepath.Join(anna, "Documents")
	m.want(0, "status", nil, "\n"+documents+"\n")
	if strings.Contains(m.out.String(), other) {
		t.Errorf("status said:\n%s", &m.out)
	}
	m.want(0, "install", []string{"check", "install while install has the lock", "start"}, "  "+documents+"\n")

	c := &call{Program: m.program, dir: m.dir}
	s, err := c.loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if s.home != anna || s.cfg.Exclude[0] != filepath.Join(documents, "cache") {
		t.Errorf("home %q, rules %q", s.home, s.cfg.Exclude)
	}
	for given, want := range map[string]string{"~": anna, "~/letter": filepath.Join(anna, "letter"), other: other} {
		if got, err := c.localPath(given); err != nil || got != want {
			t.Errorf("%s is %q, %v, want %q", given, got, err, want)
		}
	}
	if err := os.WriteFile(m.dir.HomeFile(), []byte("anna"), 0o600); err != nil {
		t.Fatal(err)
	}
	m.want(1, "status", nil, m.dir.HomeFile())
}

func TestSetupAndImportSaveHome(t *testing.T) {
	// as runs a command that ends early, as there is no restic. A file for import is a
	// real one, so its password is asked for.
	as := func(m *machine, home, input string, command ...string) {
		t.Helper()
		setHome(t, home)
		m.program.In = strings.NewReader(input)
		m.out.Reset()
		m.errOut.Reset()
		if code := m.program.Main(t.Context(), append([]string{"--data-dir", string(m.dir)}, command...)); code != 1 {
			t.Errorf("%q: exit code %d\n%s%s", command, code, &m.out, &m.errOut)
		}
	}
	unfinished := func(m *machine) {
		if err := os.Remove(m.dir.State()); err != nil {
			t.Fatal(err)
		}
	}
	folders := func() (anna, other string) {
		return filepath.Join(t.TempDir(), "anna"), filepath.Join(t.TempDir(), "other")
	}

	t.Run("setup", func(t *testing.T) {
		m := newMachine(t)
		m.withoutHome()
		anna, other := folders()
		if err := errors.Join(os.Remove(m.dir.State()), os.Remove(m.dir.Config())); err != nil {
			t.Fatal(err)
		}
		as(m, anna, "", "setup") // writes the example
		m.wantHome(anna)
		as(m, other, "", "setup")
		m.wantHome(anna)
	})
	t.Run("setup with a configuration that is there", func(t *testing.T) {
		m := newMachine(t)
		m.withoutHome()
		anna, _ := folders()
		unfinished(m)
		as(m, anna, "", "setup")
		m.wantHome(anna)
	})
	t.Run("setup of an older version", func(t *testing.T) {
		m := newMachine(t)
		m.withoutHome()
		_, other := folders()
		as(m, other, "", "setup", "--new-repository") // install asks which home folder is right
		m.wantHome("")
	})
	t.Run("setup --join after a damaged state", func(t *testing.T) {
		m := newMachine(t)
		m.withoutHome()
		_, other := folders()
		if err := os.WriteFile(m.dir.State(), []byte("{damaged"), 0o600); err != nil {
			t.Fatal(err)
		}
		for range 2 { // the second time, the damaged file has been moved
			as(m, other, "", "setup", "--join")
			m.wantHome("")
		}
	})
	t.Run("import", func(t *testing.T) {
		m := newMachine(t)
		m.withoutHome()
		anna, other := folders()
		target := filepath.Join(filepath.Dir(m.folder), "backup")
		sealed, err := transfer.Seal(transfer.Bundle{System: runtime.GOOS, RepoKey: "key", RepositoryID: "r", RecoveryKey: "k",
			Config: "target: '" + target + "'\nfolders: [{path: ~/Documents}]\n", Offered: "node_modules\nGPUCache"}, "pass-word")
		if err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(t.TempDir(), "setup")
		if err := os.WriteFile(file, sealed, 0o600); err != nil {
			t.Fatal(err)
		}
		// A setup that is there is not replaced, and nothing is changed.
		as(m, other, "pass-word\n", "import", file)
		m.wantHome("")

		unfinished(m)
		if err := os.Remove(m.dir.Config()); err != nil {
			t.Fatal(err)
		}
		as(m, anna, "pass-word\n", "import", file)
		m.wantHome(anna)
		if st, err := state.Load(m.dir.State()); err != nil || !st.RecoveryConfirmed {
			t.Fatalf("not imported: %+v, %v\n%s%s", st, err, &m.out, &m.errOut)
		}
		// What was decided on the other computer is not asked about here.
		if got := m.c().readOffered(); !slices.Equal(got, []string{"GPUCache", "node_modules"}) {
			t.Errorf("offered %q", got)
		}
		as(m, other, "pass-word\n", "import", file)
		m.wantHome(anna)
		if documents := filepath.Join(anna, "Documents"); !strings.Contains(m.out.String(), "  "+documents+"\n") {
			t.Errorf("import does not say %s:\n%s%s", documents, &m.out, &m.errOut)
		}
	})
}
