// SPDX-License-Identifier: MPL-2.0

package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tn8or/rootcellar/internal/config"
	"github.com/tn8or/rootcellar/internal/datadir"
	"github.com/tn8or/rootcellar/internal/engine"
	"github.com/tn8or/rootcellar/internal/restic"
	"github.com/tn8or/rootcellar/internal/state"
)

func TestUsage(t *testing.T) {
	for _, tc := range []struct {
		args string
		code int
		text string
	}{
		{"", 2, "command is needed"},
		{"frobnicate", 2, `"frobnicate"`},
		{"status --frobnicate", 2, "frobnicate"},
		{"--frobnicate status", 2, "frobnicate"},
		{"status extra", 2, "rootcellar status"},
		{"restore latest --to x", 2, "restore <snapshot> <path>"},
		{"restore latest x", 2, "--to"},
		{"snapshots", 2, "<folder>"},
		{"help", 0, "resume-cleanup"},
		{"export", 2, "export <file>"},
		{"import a b", 2, "import <file>"},
		{"help restore", 0, "restore <snapshot> <path>"},
		{"help nothing", 2, `"nothing"`},
		{"help restore check", 2, "help [<command>]"},
		{"--help", 0, "resume-cleanup"},
		{"backup -h", 0, "resume-cleanup"},
		{"version", 0, "restic 0.19.1"},
	} {
		var out, errOut bytes.Buffer
		p := Program{In: strings.NewReader(""), Out: &out, Err: &errOut, Version: "1"}
		code := p.Main(t.Context(), strings.Fields(tc.args))
		shown, other := &out, &errOut
		if tc.code != 0 {
			shown, other = other, shown
		}
		if code != tc.code || !strings.Contains(shown.String(), tc.text) || other.Len() != 0 {
			t.Errorf("%q: exit code %d, output %q, errors %q", tc.args, code, &out, &errOut)
		}
	}
}

func TestFlagsAnywhere(t *testing.T) {
	dir := t.TempDir()
	for _, args := range [][]string{
		{"--data-dir", dir, "do", "--to", "x", "a", "--", "-b"},
		{"do", "a", "--to=x", "--data-dir", dir, "--", "-b"},
		{"do", "--data-dir=" + dir, "--to", "x", "--", "a", "-b"},
	} {
		var got *call
		cmd := command{name: "do", least: 2, most: 2, flags: commandNamed("restore").flags, run: func(c *call) error {
			got = c
			return nil
		}}
		c := &call{}
		global := c.flagSet()
		if err := parse(global, args); err != nil {
			t.Fatal(err)
		}
		if err := c.start(cmd, global.Args()[1:]); err != nil {
			t.Errorf("%q: %v", args, err)
		} else if got.to != "x" || string(got.dir) != dir || !slices.Equal(got.args, []string{"a", "-b"}) {
			t.Errorf("%q: to %q, folder %q, arguments %q", args, got.to, got.dir, got.args)
		}
	}
}

func TestCommandText(t *testing.T) {
	for folder, want := range map[string]string{
		"":               "rootcellar run",
		"/data/anna-1.x": "rootcellar run --data-dir /data/anna-1.x",
		"/data/bo's $x":  `rootcellar run --data-dir '/data/bo'\''s $x'`,
		"/data/a;b":      "rootcellar run --data-dir '/data/a;b'",
	} {
		if runtime.GOOS == "windows" {
			want = strings.NewReplacer("'/", `"/`, `'\''`, "'").Replace(want)
			if strings.HasSuffix(want, "'") {
				want = want[:len(want)-1] + `"`
			}
		}
		c := &call{options: options{dataDir: folder}}
		if got := c.command("run"); got != want {
			t.Errorf("%q: %s, want %s", folder, got, want)
		}
	}
	if runtime.GOOS == "windows" {
		c := &call{options: options{dataDir: `C:\Users\bo`}}
		if got := c.command("run"); got != `rootcellar run --data-dir C:\Users\bo` {
			t.Error(got)
		}
	}
}

func commandNamed(name string) command {
	return commands[slices.IndexFunc(commands, func(c command) bool { return c.name == name })]
}

func TestExample(t *testing.T) {
	for _, system := range []string{"darwin", "windows", "linux"} {
		t.Run(system, func(t *testing.T) { testExample(t, exampleFor(system)) })
	}
}

func testExample(t *testing.T, example []byte) {
	home := t.TempDir()
	if _, err := config.Parse(example, home); err == nil || !strings.Contains(err.Error(), "target") {
		t.Errorf("before it is filled in: %v", err)
	}
	filled := strings.Replace(string(example), "#target: sftp", "target: sftp", 1)
	for _, name := range []string{"mail_to", "mail_from", "smtp_host", "smtp_port", "smtp_user"} {
		filled = strings.Replace(filled, "#"+name, name, 1)
	}
	cfg, err := config.Parse([]byte(filled), home)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Alert.SMTPPort != 587 || len(cfg.Folders) != 2 || !slices.Contains(cfg.Exclude, "node_modules") {
		t.Errorf("got %+v", cfg)
	}
	const url = "sftp://u12345-sub1@u12345-sub1.your-storagebox.de:23/backup"
	if got := address(cfg.Target); got != url {
		t.Errorf("address %q, want %q", got, url)
	}
}

func TestLeaveOut(t *testing.T) {
	dir := t.TempDir()
	own := filepath.Join(dir, "a", "own [1]")
	cfg := &config.Config{Folders: []config.Folder{{Path: filepath.Join(dir, "a")}, {Path: filepath.Join(dir, "b")}}}
	if err := leaveOut(cfg, own); err != nil {
		t.Fatal(err)
	}
	want := restic.EscapePattern(filepath.Join(dir, "a")) + string(filepath.Separator) + "own [[]1]"
	if got := cfg.Folders[0].Exclude; !slices.Equal(got, []string{want}) || cfg.Folders[1].Exclude != nil {
		t.Errorf("rules %q and %q, want %q", got, cfg.Folders[1].Exclude, want)
	}
	for _, folder := range []string{own, filepath.Join(own, "cache")} {
		if err := leaveOut(&config.Config{Folders: []config.Folder{{Path: folder}}}, own); err == nil {
			t.Errorf("%s is accepted", folder)
		}
	}
}

func TestItemIn(t *testing.T) {
	type test struct{ folder, given, want string } // want is "" if it is not inside
	tests := []test{
		{"/data/docs", "/data/docs/a b/c", "/data/docs/a b/c"},
		{"/data/docs", "/data/docs/", "/data/docs"},
		{"/data/docs", "/data/docs2/a", ""},
		{"/data/docs", "/data", ""},
		{"/", "/a", "/a"},
		{`C:\Users\anna`, "/C/Users/anna/a.txt", "/C/Users/anna/a.txt"},
		{`C:\Users\anna`, `C:\Users\anna\a.txt`, "/C/Users/anna/a.txt"},
		{`C:\Users\anna`, `C:\Users\bo\a.txt`, ""},
	}
	if runtime.GOOS == "windows" {
		tests = append(tests[5:], test{`C:\Users\anna`, `c:\users\ANNA\a.txt`, "/C/Users/anna/a.txt"})
	}
	for _, tc := range tests {
		if got, ok := itemIn(tc.folder, tc.given); got != tc.want || ok != (tc.want != "") {
			t.Errorf("%s in %s: %q, %v, want %q", tc.given, tc.folder, got, ok, tc.want)
		}
	}
}

func TestFindSources(t *testing.T) {
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	at := func(id, folder string, days int) restic.Snapshot {
		return restic.Snapshot{ID: id, Paths: []string{folder}, Time: now.AddDate(0, 0, days)}
	}
	all := []restic.Snapshot{at("aa11", "/home/docs", -9), at("ab22", "/home", -5), at("bb33", "/home/docs", -3),
		at("cc44", "/home", -1), at("dd55", "/other", 0), at("ee66", "/home", 300)}
	for _, tc := range []struct{ id, path, want string }{
		{"latest", "/home/docs/a", "cc44 bb33"},
		{"latest", "/home/x", "cc44"},
		{"latest", "/none/x", ""},
		{"aa", "/home/docs/a", "aa11"},
		{"AA11", "/home/docs/a", "aa11"},
		{"a", "/home/docs/a", ""},
		{"aa", "/home/x", ""},
		{"", "/home/x", ""},
	} {
		var got []string
		sources, err := findSources(all, tc.id, tc.path, now)
		for _, s := range sources {
			if s.item != tc.path {
				t.Errorf("item %q", s.item)
			}
			got = append(got, s.snapshot.ID)
		}
		if strings.Join(got, " ") != tc.want || (err == nil) != (tc.want != "") {
			t.Errorf("%s %s: %q, %v, want %q", tc.id, tc.path, got, err, tc.want)
		}
	}
}

// Another computer that has the path too makes "latest" a guess.
func TestFindSourcesOfTwoComputers(t *testing.T) {
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	at := func(id, machine, folder string, days int) restic.Snapshot {
		return restic.Snapshot{ID: id, Machine: machine, Paths: []string{folder}, Time: now.AddDate(0, 0, days)}
	}
	all := []restic.Snapshot{at("a1", "a", "/docs", -9), at("a2", "a", "/docs", -8), at("a3", "a", "/pictures", -8),
		at("b1", "b", "/docs", -3), at("b2", "b", "/", -2), at("b3", "b", "/music", -1), at("b4", "b", "/docs", 300)}
	for path, want := range map[string]string{"/docs/x": "b2 a2", "/pictures": "b2 a3", "/": ""} {
		_, err := findSources(all, "latest", path, now)
		var several *severalComputers
		var got []string
		if errors.As(err, &several) {
			for _, s := range several.newest {
				got = append(got, s.ID)
			}
		}
		if strings.Join(got, " ") != want || (want == "") != (err == nil) {
			t.Errorf("%s: %q, %v, want %q", path, got, err, want)
		}
	}
	// An ID is not a guess.
	if sources, err := findSources(all, "a2", "/docs", now); err != nil || len(sources) != 1 {
		t.Errorf("%v, %v", sources, err)
	}
}

func TestDoRequests(t *testing.T) {
	dir := datadir.Dir(filepath.Join(t.TempDir(), "data"))
	if err := dir.Create(); err != nil {
		t.Fatal(err)
	}
	folders := []config.Folder{{Path: "/a", Every: time.Hour}, {Path: "/b", Every: time.Hour}}
	now := time.Now()
	st := &state.State{MachineID: "m", RecoveryConfirmed: true, CleanupPaused: true, Folders: map[string]state.FolderState{
		"/a": {LastSuccess: now}, "/b": {LastSuccess: now}}}
	e := &engine.Engine{Cfg: &config.Config{Folders: folders}, State: st, StatePath: dir.State(), Now: time.Now, Report: func(engine.Event) {}}
	s := &session{call: &call{dir: dir}, cfg: e.Cfg, state: st}
	if err := errors.Join(dir.RequestBackup("/b"), dir.RequestBackup("/not known"), dir.RequestResume(false)); err != nil {
		t.Fatal(err)
	}
	var logged bytes.Buffer
	log.SetOutput(&logged)
	defer log.SetOutput(os.Stderr)
	s.doRequests(e)
	if !strings.Contains(logged.String(), "not know") {
		t.Errorf("logged %q", &logged)
	}
	// The damage may have been found after the person asked.
	if due := folderPaths(e.Due(now)); !slices.Equal(due, []string{"/b"}) || !st.CleanupPaused || !strings.Contains(logged.String(), "read all data") {
		t.Errorf("due %q, paused %v, logged %q", due, st.CleanupPaused, &logged)
	}
	if err := dir.RequestResume(true); err != nil {
		t.Fatal(err)
	}
	if s.doRequests(e); st.CleanupPaused {
		t.Error("still paused")
	}
	st.MailError.Text = "no such host"
	if s.doRequests(e); st.MailError.Text == "" {
		t.Error("the mail error is gone without a reason")
	}
	if err := dir.RequestMailWorks(); err != nil {
		t.Fatal(err)
	}
	if s.doRequests(e); st.MailError.Text != "" {
		t.Error("the mail error is left")
	}
}

func TestPrompter(t *testing.T) {
	var out bytes.Buffer
	p := newPrompter(strings.NewReader("one\r\n two \nthree"), &out)
	for _, want := range []string{"one", " two ", "three"} {
		if got, err := p.askSecret(t.Context(), "?"); err != nil || got != want {
			t.Errorf("got %q, %v, want %q", got, err, want)
		}
	}
	if _, err := p.ask(t.Context(), "?"); !errors.Is(err, errNoAnswer) {
		t.Errorf("at the end: %v", err)
	}

	silent, w := io.Pipe()
	defer w.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
	defer cancel()
	if _, err := newPrompter(silent, &out).ask(ctx, "?"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("after the end of the context: %v", err)
	}
}

func TestRestoreProblem(t *testing.T) {
	damaged := &restic.Error{Kind: restic.Damaged, Message: "a blob"}
	target := t.TempDir()
	if note := restoreNote(damaged, target); !strings.Contains(note, "Nothing was restored") || strings.Contains(note, "resume-cleanup") {
		t.Errorf("without content: %s", note)
	}
	if err := os.WriteFile(filepath.Join(target, "good"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if note := restoreNote(damaged, target); !strings.Contains(note, "cannot tell which") || !strings.Contains(note, target) {
		t.Errorf("without names: %s", note)
	}
	for i := range failedListed + 5 {
		damaged.Items = append(damaged.Items, fmt.Sprintf("/docs/f%d", i))
	}
	// Killed on the way, restic has told only what failed until then.
	if note := restoreNote(damaged, target); strings.Contains(note, "The other files are in") || !strings.Contains(note, "some may be missing or cut short") {
		t.Errorf("cut off: %s", note)
	}
	damaged.Ended = true
	note := restoreNote(damaged, target)
	if !strings.Contains(note, "The other files are in "+target) {
		t.Errorf("with the others: %s", note)
	}
	if !strings.Contains(note, filepath.Join("docs", "f0")+"\n") || strings.Contains(note, fmt.Sprintf("f%d\n", failedListed)) || !strings.Contains(note, "and 5 more") {
		t.Errorf("with names: %s", note)
	}
	offline := &restic.Error{Kind: restic.Offline, Message: "gone"}
	if note := restoreNote(offline, target); !strings.Contains(note, "online") {
		t.Errorf("offline: %s", note)
	}
}
