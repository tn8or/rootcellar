// SPDX-License-Identifier: MPL-2.0

package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/tn8or/rootcellar/internal/atomicfile"
)

const unitName = "rootcellar.service"

const (
	busTries = 20 // for the systemd of a user who was not logged in to start
	busPause = 500 * time.Millisecond
)

// systemd is the Manager on Linux. Root has a job of the system, and everybody else one of
// their own, which needs no other rights. This file has nothing that needs Linux, so that
// it can be tested anywhere but on Windows.
type systemd struct {
	None // for what only the desktop app needs, which is not on Linux yet

	uid        int
	home       string
	root       string // "/"; tests have a folder of their own
	path       string // PATH of the person
	dataDir    func() (string, error)
	executable func() (string, error)
	systemctl  func(ctx context.Context, args ...string) (output string, code int, err error) // of the user, if that is not root
	owner      func(path string) (uid int, err error)
	// The jobs of a user who lingers run from when the computer starts. Those of others only
	// run while they are logged in.
	lingers func() bool
	linger  func(context.Context) error
	pause   func(context.Context, time.Duration) error
}

func (s systemd) at(path string) string { return filepath.Join(s.root, filepath.FromSlash(path)) }

func (s systemd) unitPath() string {
	if s.uid == 0 {
		return s.at("etc/systemd/system/" + unitName)
	}
	return filepath.Join(s.home, ".config", "systemd", "user", unitName)
}

// packaged is where a package has the program, and updates it.
func (s systemd) packaged() string { return s.at("usr/bin/rootcellar") }

// copied is where Install puts a program that is not from a package.
func (s systemd) copied() string {
	if s.uid == 0 {
		return s.at("usr/local/bin/rootcellar")
	}
	return filepath.Join(s.home, ".local", "bin", "rootcellar")
}

func (s systemd) Check() error {
	if !exists(s.at("run/systemd/system")) {
		return errors.New(`running in the background needs systemd, which does not run on this computer. Let something else start "rootcellar run" instead`)
	}
	return nil
}

func (s systemd) Install(ctx context.Context, j Job) (Installed, error) {
	usual, err := s.dataDir()
	if err != nil {
		return Installed{}, err
	}
	dir := j.DataDir
	if dir == "" {
		dir = usual
		if usual != filepath.Join(s.home, ".config", "Rootcellar") {
			j.DataDir = usual // from a setting of this shell, which the job does not have
		}
	}
	if s.uid == 0 {
		if owner, err := s.owner(dir); err != nil {
			return Installed{}, err
		} else if owner != 0 {
			return Installed{}, fmt.Errorf("the data folder %s belongs to another user, who could then have any file on this computer read and changed. Run this again as that user, without sudo", dir)
		}
	}
	program, err := s.executable()
	if err != nil {
		return Installed{}, err
	}
	if err := s.Stop(ctx); err != nil {
		return Installed{}, err
	}
	var onlyLoggedIn error
	if s.uid != 0 && !s.lingers() {
		onlyLoggedIn = s.linger(ctx)
	}
	if err := s.waitForBus(ctx); err != nil {
		return Installed{}, err
	}
	installed, err := s.installProgram(program)
	if err != nil {
		return Installed{}, fmt.Errorf("the program was not installed: %w", err)
	}
	installed.OnlyLoggedIn = onlyLoggedIn
	home := ""
	if s.uid == 0 {
		home = s.home
	}
	path := s.unitPath()
	if err := atomicfile.Write(path, unitFile(installed.Program, j.DataDir, home), nil); err != nil {
		return Installed{}, fmt.Errorf("the background job was not written: %w", err)
	}
	if err := os.Chmod(path, 0o644); err != nil { // as such files are, and it has no secrets
		return Installed{}, err
	}
	if err := s.do(ctx, "systemd did not read the background job", "daemon-reload"); err != nil {
		return Installed{}, err
	}
	return installed, s.do(ctx, "systemd will not start the background job by itself", "enable", unitName)
}

// waitForBus waits until the systemd of the user answers.
func (s systemd) waitForBus(ctx context.Context) error {
	for try := 1; ; try++ {
		_, err := s.state(ctx)
		if err == nil || try == busTries || !errors.Is(err, errNoBus) {
			return err
		}
		if err := s.pause(ctx, busPause); err != nil {
			return err
		}
	}
}

// installProgram puts the program in place, unless it is there or is from a package.
func (s systemd) installProgram(program string) (Installed, error) {
	installed := Installed{Version: BuildVersion(program)}
	elsewhere := s.packaged()
	if sameFile(program, s.packaged()) {
		installed.Program, elsewhere = s.packaged(), s.copied()
	} else {
		installed.Program = s.copied()
		if !sameFile(program, installed.Program) {
			installed.Before = BuildVersion(installed.Program)
			if err := replaceProgram(program, installed.Program); err != nil {
				return Installed{}, err
			}
		}
	}
	if exists(elsewhere) {
		installed.Other = elsewhere
	}
	if folder := filepath.Dir(installed.Program); !slices.Contains(filepath.SplitList(s.path), folder) {
		installed.NoPath = fmt.Errorf("%s is not in your PATH", folder)
	}
	return installed, nil
}

// replaceProgram puts a copy of program at path in one step. One that runs goes on.
func replaceProgram(program, path string) (err error) {
	in, err := os.Open(program)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	out, err := os.CreateTemp(filepath.Dir(path), workPrefix+"*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			out.Close()
			os.Remove(out.Name())
		}
	}()
	if _, err := io.Copy(out, in); err != nil {
		return err
	}
	if err := errors.Join(out.Chmod(0o755), out.Sync(), out.Close()); err != nil {
		return err
	}
	return os.Rename(out.Name(), path)
}

// Uninstall leaves the program, as it may be the only one here that can restore.
func (s systemd) Uninstall(ctx context.Context) error {
	path := s.unitPath()
	if !exists(path) {
		return nil
	}
	if s.Check() != nil { // then there is nothing that runs it
		return os.Remove(path)
	}
	if err := s.Stop(ctx); err != nil {
		return err
	}
	if err := s.do(ctx, "systemd did not let go of the background job", "disable", unitName); err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return s.do(ctx, "systemd did not forget the background job", "daemon-reload")
}

func (s systemd) Start(ctx context.Context) error {
	return s.do(ctx, "systemd did not start the background job", "start", unitName)
}

// Stop returns when the job has ended, as systemctl waits for that.
func (s systemd) Stop(ctx context.Context) error {
	if !exists(s.unitPath()) {
		return nil
	}
	if running, err := s.state(ctx); err != nil || !running {
		return err
	}
	return s.do(ctx, "the background job did not stop", "stop", unitName)
}

func (s systemd) Query() (Status, error) {
	path := s.unitPath()
	unit, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Status{}, nil
	} else if err != nil {
		return Status{}, err
	}
	job, err := jobInUnit(unit)
	if err != nil {
		return Status{}, fmt.Errorf(`the background job in %s cannot be read: %w. "rootcellar uninstall" removes it`, path, err)
	}
	status := Status{Installed: true, DataDir: job.DataDir, Lingers: s.uid != 0 && s.lingers()}
	if exists(job.Program) {
		status.App = job.Program
	}
	if s.Check() != nil {
		return status, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	status.Running, err = s.state(ctx)
	if err != nil {
		return Status{}, err
	}
	return status, nil
}

// state tells whether the job runs, or is about to, as after a failure.
func (s systemd) state(ctx context.Context) (running bool, err error) {
	output, err := s.ask(ctx, "systemd does not tell about the background job", "show", "--property=ActiveState", unitName)
	if err != nil {
		return false, err
	}
	_, state, _ := strings.Cut(strings.TrimSpace(output), "=")
	return state != "inactive" && state != "failed", nil
}

func (s systemd) do(ctx context.Context, what string, args ...string) error {
	_, err := s.ask(ctx, what, args...)
	return err
}

var errNoBus = errors.New("the systemd of your user does not answer. Log in as yourself, and not with su or sudo, and try again")

// ask calls systemctl. what says what is wrong if it fails.
func (s systemd) ask(ctx context.Context, what string, args ...string) (string, error) {
	output, code, err := s.systemctl(ctx, args...)
	if err != nil || code == 0 {
		return output, err
	}
	if s.uid != 0 && strings.Contains(output, "connect to") && strings.Contains(output, "bus") {
		return "", fmt.Errorf("%s: %w", what, errNoBus)
	}
	line, _, _ := strings.Cut(strings.TrimSpace(output), "\n")
	if line == "" {
		line = fmt.Sprintf("systemctl ended with %d", code)
	}
	return "", fmt.Errorf("%s: %s", what, line)
}

// unitJob is what Query needs from a unit.
type unitJob struct {
	Program string `json:"program"`
	DataDir string `json:"dataDir"` // as in Job
}

// jobKey begins the line with the unitJob. systemd ignores sections with X- in front.
const jobKey = "Job="

// unitFile returns the job as systemd reads it. dataDir may be "". home is only for the job
// of the system, which systemd gives no home folder. systemd starts the job again when it has
// failed, but not when it has stopped as asked. Without the program, as when its package was
// removed, it is not started at all.
func unitFile(program, dataDir, home string) []byte {
	percent := strings.NewReplacer("%", "%%")
	quote := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`, "%", "%%")
	command := `"` + quote.Replace(program) + `" run` // a $ has no meaning in the first word
	if dataDir != "" {
		command += ` --data-dir "` + strings.ReplaceAll(quote.Replace(dataDir), "$", "$$") + `"`
	}
	after, environment, wantedBy := "", "", "default.target"
	if home != "" {
		// It is then also stopped while there still is a network, and restic can remove its lock.
		after = "After=network.target\n"
		environment = `Environment="HOME=` + quote.Replace(home) + "\"\n"
		wantedBy = "multi-user.target"
	}
	job, _ := json.Marshal(unitJob{program, dataDir}) // two strings cannot fail
	return fmt.Appendf(nil, `# Made by "rootcellar install", which replaces it.
[Unit]
Description=Rootcellar backup
Documentation=https://rootcellar.dk
%sConditionFileIsExecutable=%s
StartLimitIntervalSec=0

[Service]
Type=exec
ExecStart=%s
Environment=%s=1
%sRestart=on-failure
RestartSec=60
KillMode=mixed
TimeoutStopSec=45

[Install]
WantedBy=%s

[X-Rootcellar]
%s%s
`, after, percent.Replace(program), command, HostedEnv, environment, wantedBy, jobKey, job)
}

func jobInUnit(unit []byte) (j unitJob, err error) {
	for line := range bytes.Lines(unit) {
		if text, ok := bytes.CutPrefix(line, []byte(jobKey)); ok {
			return j, json.Unmarshal(text, &j)
		}
	}
	return j, errors.New("Rootcellar did not make it")
}
