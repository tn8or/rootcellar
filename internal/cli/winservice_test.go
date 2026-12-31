// SPDX-License-Identifier: MPL-2.0

package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tn8or/rootcellar/internal/datadir"
	"github.com/tn8or/rootcellar/internal/restic"
	"github.com/tn8or/rootcellar/internal/service"
)

// setShare makes path a network share.
func setShare(t *testing.T, path string) {
	was := isShare
	isShare = func(p string) bool { return p == path }
	t.Cleanup(func() { isShare = was })
}

func setOnWindows(t *testing.T, on bool) {
	was := onWindows
	onWindows = on
	t.Cleanup(func() { onWindows = was })
}

// Whoever installs may not be the person who made the setup.
func TestInstallAsksWhoseFoldersTheyAre(t *testing.T) {
	const question = "Are these the right folders?"
	for name, tc := range map[string]struct {
		typed string
		code  int
	}{"yes": {"yes\n", 0}, "no": {"no\n", 1}, "nobody answers": {"", 1}} {
		t.Run(name, func(t *testing.T) {
			m := newMachine(t)
			anna := filepath.Join(filepath.Dir(m.folder), "anna")
			setHome(t, anna)
			m.withoutHome()
			m.configure("target: '" + filepath.Join(filepath.Dir(m.folder), "backup") + "'\nfolders: [{path: ~/Documents}]\n")
			m.program.In = strings.NewReader(tc.typed)
			did := installedAnew
			if tc.code != 0 {
				did = []string{"check"}
			}
			m.want(tc.code, "install", did, "  "+filepath.Join(anna, "Documents")+"\n", "  "+anna+"\n", question)
			if tc.code != 0 {
				m.wantHome("")
				if said := m.errOut.String(); !strings.Contains(said, "Nothing was changed") && !strings.Contains(said, "othing was changed") || !strings.Contains(said, m.dir.HomeFile()) {
					t.Errorf("said:\n%s", said)
				}
				return
			}
			m.wantHome(anna)
			m.want(0, "install", replacedWhileRunning)
			if strings.Contains(m.out.String(), question) {
				t.Errorf("asked again:\n%s", &m.out)
			}
		})
	}
	// A window has the lock, so nothing is changed.
	m := newMachine(t)
	m.withoutHome()
	m.job.takeLock("run", true)
	m.program.In = strings.NewReader("yes\n")
	m.want(1, "install", []string{"check while run has the lock"}, "window", "Nothing was changed")
	m.wantHome("")
}

func TestInstallTellsWhatThePersonCanRead(t *testing.T) {
	const note = "can have any file on this computer backed up, and can restore it"
	for _, on := range []bool{true, false} {
		setOnWindows(t, on)
		m := newMachine(t)
		m.want(0, "install", installedAnew)
		if strings.Contains(m.out.String(), note) != on {
			t.Errorf("on Windows %v, said:\n%s", on, &m.out)
		}
	}
}

func TestInstallRefusesADriveOfAPerson(t *testing.T) {
	for name, better := range map[string]string{"known": `\\server\share\docs`, "not known": ""} {
		for _, place := range []string{"docs", "backup"} {
			m := newMachine(t)
			path := filepath.Join(filepath.Dir(m.folder), place)
			m.program.unshared = func(p, _ string) (string, bool) { return better, p == path }
			want := better
			if better == "" {
				want = `\\server\share`
			}
			m.want(1, "install", []string{"check"}, path, want, m.dir.Config(), "Nothing was changed")
			if name == "known" && m.job.status.Installed {
				t.Error("it was installed")
			}
		}
	}
}

func TestIsShare(t *testing.T) {
	for path, want := range map[string]bool{
		`\\server\share\docs`: true, `\\?\UNC\server\share`: true, `C:\docs`: false, `\\?\C:\docs`: false, `\\.\C:\docs`: false, "/docs": false, `\docs`: false,
	} {
		if got := isShare(path); got != want {
			t.Errorf("%s: %v", path, got)
		}
	}
}

// The service reaches a share as the computer, which many servers refuse.
func TestInstallWithAShare(t *testing.T) {
	const warning = "as this computer, and not as you"
	folder := func(m *machine) string { return m.folder }
	target := func(m *machine) string { return filepath.Join(filepath.Dir(m.folder), "backup") }
	for name, tc := range map[string]struct {
		share   func(*machine) string
		noShare bool
		found   string
		code    int
		says    []string
	}{
		"a folder that opens":        {folder, false, "", 0, []string{"now runs in the background"}},
		"a folder that does not":     {folder, true, "", 1, []string{"is installed", "cannot open", "the reason\n", "are not backed up"}},
		"a target that opens":        {target, false, "", 0, []string{"now runs in the background"}},
		"a target that does not":     {target, false, restic.Offline.String(), 1, []string{"is installed", "cannot open", "the reason\n", "No backups are made"}},
		"a target that refuses":      {target, false, restic.TargetRefused.String(), 1, []string{"cannot open the network share", "No backups are made"}},
		"a target that is not right": {target, false, restic.WrongPassword.String(), 1, []string{"cannot open the backups"}},
	} {
		t.Run(name, func(t *testing.T) {
			m := newMachine(t)
			share := tc.share(m)
			setShare(t, share)
			m.job.noShare, m.job.found = tc.noShare, tc.found
			if err := os.WriteFile(m.dir.Log(), []byte("the reason\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			m.want(tc.code, "install", installedAnew, append(tc.says, warning, "  "+share+"\n")...)
		})
	}
	m := newMachine(t)
	m.want(0, "install", installedAnew)
	if strings.Contains(m.out.String(), warning) {
		t.Errorf("without a share, said:\n%s", &m.out)
	}
}

// What the service tells install about shares.
func TestRunTellsAboutAShare(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake restic is a shell script")
	}
	for _, there := range []bool{true, false} {
		m := newMachine(t)
		setShare(t, m.folder)
		if !there {
			if err := os.Remove(m.folder); err != nil {
				t.Fatal(err)
			}
		}
		bin := filepath.Join(t.TempDir(), "restic")
		if err := os.WriteFile(bin, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		m.program.Restic = func(context.Context, string) (string, error) { return bin, nil }
		m.program.Hosted = true
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan int)
		go func() { done <- m.run(ctx, "run") }()
		var holder datadir.HeldError
		for end := time.Now().Add(20 * time.Second); holder.Repository == "" && time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
			holder, _ = m.dir.Holder()
		}
		cancel()
		if code := <-done; code != 0 || holder.NoShare == there || holder.Repository != datadir.RepositoryOpened {
			t.Errorf("there %v: exit code %d, %+v", there, code, holder)
		}
		b, err := os.ReadFile(m.dir.Log())
		if err != nil || strings.Contains(string(b), "the share "+m.folder+" cannot be opened") == there {
			t.Errorf("there %v: logged %q, %v", there, b, err)
		}
	}
}

// A share that does not answer must not keep the backups from starting.
func TestSharesDoNotWait(t *testing.T) {
	never := make(chan struct{})
	defer close(never)
	open := func(path string) error {
		switch path {
		case "slow":
			<-never
		case "refused":
			return errors.New("access is denied")
		}
		return nil
	}
	closed := closedShares(t.Context(), []string{"good", "slow", "refused"}, 50*time.Millisecond, open)
	if len(closed) != 2 || closed["slow"] == nil || closed["refused"] == nil || closed["refused"].Error() != "access is denied" {
		t.Errorf("got %v", closed)
	}
}

func TestUninstallTellsAboutTheProgram(t *testing.T) {
	const later, again = "when the computer is restarted", "download it again"
	m := newMachine(t)
	folder := t.TempDir()
	for left, says := range map[string]bool{folder: true, filepath.Join(folder, "gone"): false} {
		m.job.status = service.Status{Installed: true, Folder: left}
		m.want(0, "uninstall", []string{"uninstall"}, string(m.dir), again)
		if said := m.out.String(); strings.Contains(said, later) != says || strings.Contains(said, left) != says {
			t.Errorf("left %v, said:\n%s", says, said)
		}
	}
}

// What runs as SYSTEM must not run a program, or write a file, where others can change it.
func TestToolsDir(t *testing.T) {
	m := newMachine(t)
	var asked []string
	m.program.Restic = func(_ context.Context, dir string) (string, error) {
		asked = append(asked, dir)
		return "restic", nil
	}
	tools := datadir.Dir(t.TempDir())
	for _, m.program.ToolsDir = range []string{"", string(tools)} {
		dir, logs := m.dir, m.dir.SSH()
		if m.program.ToolsDir != "" {
			dir, logs = tools, string(tools)
		}
		s, err := (&call{Program: m.program, ctx: t.Context(), dir: m.dir}).loadConfig()
		if err != nil {
			t.Fatal(err)
		}
		repo, err := s.open()
		if err != nil || repo.R.CacheDir != dir.Cache() || filepath.Dir(s.ssh.LogPath()) != logs {
			t.Errorf("%q: %v, the cache is %s and the log %s", m.program.ToolsDir, err, repo.R.CacheDir, s.ssh.LogPath())
		}
	}
	if !slices.Equal(asked, []string{m.dir.Restic(), tools.Restic()}) {
		t.Errorf("restic is in %q", asked)
	}
}

func TestQuotedProgram(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("elsewhere it is quoted")
	}
	for program, want := range map[string]string{
		`C:\rootcellar.exe`: `C:\rootcellar.exe`, `C:\Program Files\Rootcellar\rootcellar.exe`: `& "C:\Program Files\Rootcellar\rootcellar.exe"`,
	} {
		if got := quotedProgram(program); got != want {
			t.Errorf("%s is %s, want %s", program, got, want)
		}
	}
}
