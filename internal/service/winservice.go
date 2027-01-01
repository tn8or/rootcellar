// SPDX-License-Identifier: MPL-2.0

package service

import (
	"context"
	"debug/buildinfo"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	// serviceName is how Windows knows Rootcellar. It cannot change later.
	serviceName = "Rootcellar"
	programExe  = "rootcellar.exe"

	// restartAfter is how long after a failure the service starts again.
	restartAfter = time.Minute
	startLimit   = time.Minute

	// delayed is how long after the computer Windows has started all services. It waits two
	// minutes with ours, and longer on a busy computer.
	delayed = 10 * time.Minute
)

// winService is the Manager on Windows. The service runs as SYSTEM, so its program is in a
// folder that only administrators can change. This file has nothing that needs Windows, so
// that it can be tested anywhere.
type winService struct {
	folder        string // for the program, restic and what it writes
	administrator func() bool
	executable    func() (string, error)
	makeFolder    func(path string) error // or limits who can change the one that is there
	check         func(path string) error // whether only administrators can change it
	services      winServices
	rename        func(from, to string) error
	remove        func(path string) error // a file or a whole folder
	removeLater   func(path string) error // at the next restart
	path          winPath
	pause         func(context.Context, time.Duration) error
	uptime        func() time.Duration // of the computer
}

// winPath is the PATH of the computer, where the shells look for commands.
type winPath interface {
	add(folder string) error
	remove(folder string) error // no error if it is not there
}

// winServices is what winService needs from the service manager of Windows, for the one
// service.
type winServices interface {
	state() (winState, error)
	save(command []string, user string) error // makes the service, or changes it
	delete() error
	start() error // these two return when it has been asked
	stop() error
}

type winPhase int

const (
	stopped winPhase = iota
	starting
	running
	stopping
)

type winState struct {
	installed bool
	phase     winPhase
	crashed   bool     // it is stopped as its process is gone, and Windows starts it again soon
	waits     bool     // Windows has not started it since the computer started, but does it by itself
	command   []string // the program and its arguments
}

func (w winService) program() string { return filepath.Join(w.folder, programExe) }

func (w winService) Check() error {
	if !w.administrator() {
		return fmt.Errorf("%w. Nothing was changed", ErrNotAdministrator)
	}
	return nil
}

// Copies has the one in the folder that the service uses.
func (w winService) Copies(program string) (Copies, error) {
	found := Copies{This: Copy{Path: program, Version: buildVersion(program), Same: true}}
	if installed := w.program(); exists(installed) {
		found.Placed = []Copy{{installed, buildVersion(installed), sameFile(program, installed)}}
	}
	return found, nil
}

func (w winService) Install(ctx context.Context, j Job) (Installed, error) {
	if err := w.Check(); err != nil {
		return Installed{}, err
	}
	if err := w.makeFolder(w.folder); err != nil {
		return Installed{}, fmt.Errorf("the folder for the program was not made: %w", err)
	}
	if err := w.Stop(ctx); err != nil {
		return Installed{}, err
	}
	installed, err := w.installProgram()
	if err != nil {
		return Installed{}, fmt.Errorf("the program was not installed: %w", err)
	}
	if err := writeApproval(w.folder, j.Approved); err != nil {
		return Installed{}, fmt.Errorf("the approval of the setup was not saved: %w", err)
	}
	if err := w.check(w.folder); err != nil {
		return Installed{}, fmt.Errorf("the program is not safe to run in the background: %w", err)
	}
	command := []string{installed.Program, "run"}
	if j.DataDir != "" {
		command = append(command, "--data-dir", j.DataDir)
	}
	if err := w.services.save(command, j.Approved.Person); err != nil {
		return Installed{}, fmt.Errorf("the service was not written: %w", err)
	}
	installed.NoPath = w.path.add(w.folder) // it works without
	return installed, nil
}

// installProgram puts the program that runs in place, unless it is the installed one.
func (w winService) installProgram() (Installed, error) {
	program, err := w.executable()
	if err != nil {
		return Installed{}, err
	}
	installed := Installed{Program: w.program(), Version: buildVersion(program)}
	if sameFile(program, w.program()) {
		removeLeftovers(w.folder)
		return installed, nil
	}
	installed.Before = buildVersion(w.program())
	work, err := os.MkdirTemp(w.folder, workPrefix+"*")
	if err != nil {
		return Installed{}, err
	}
	copied := filepath.Join(work, "new.exe")
	if err = copyProgram(program, copied); err == nil {
		// Windows can move a program that runs, but not replace it.
		err = mover{exchange: func(string, string) error { return errors.ErrUnsupported }, rename: w.rename, program: true}.swap(copied, w.program(), filepath.Join(work, programExe))
	}
	if err != nil {
		if !errors.As(err, new(strandedError)) {
			w.remove(work)
		}
		return Installed{}, err
	}
	w.remove(work) // if somebody still runs the old one, the next install does it
	removeLeftovers(w.folder)
	return installed, nil
}

func copyProgram(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o700)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Sync(), out.Close())
}

// buildVersion returns the version of a program that was made with Go, or "" if it does
// not tell.
func buildVersion(program string) string {
	info, err := buildinfo.ReadFile(program)
	if err != nil || info.Main.Version == "(devel)" {
		return ""
	}
	return info.Main.Version
}

func (w winService) Uninstall(ctx context.Context) error {
	if err := w.Check(); err != nil {
		return err
	}
	state, err := w.services.state()
	if err != nil {
		return err
	}
	if state.installed {
		if err := w.Stop(ctx); err != nil {
			return err
		}
		if err := w.services.delete(); err != nil {
			return err
		}
	}
	pathErr := w.path.remove(w.folder)
	if err := w.removeFolder(); err != nil {
		return fmt.Errorf("Rootcellar no longer runs in the background, but its program was not removed. Delete the folder %s yourself: %w", w.folder, errors.Join(err, pathErr))
	}
	if pathErr != nil {
		return fmt.Errorf("Rootcellar no longer runs in the background, and its program is removed. But its folder %s is still in the PATH of this computer, which does no harm: %w", w.folder, pathErr)
	}
	return nil
}

// removeFolder removes the folder with the program. A program that runs, as this one may,
// can only be removed at the next restart. It gets another name for that, so that it does
// not take one with it that is installed before then.
func (w winService) removeFolder() error {
	if w.remove(w.folder) == nil {
		return nil
	}
	if exists(w.program()) {
		work, err := os.MkdirTemp(w.folder, workPrefix+"*")
		if err != nil {
			return err
		}
		if err := w.rename(w.program(), filepath.Join(work, "old.exe")); err != nil {
			return err
		}
	}
	entries, err := os.ReadDir(w.folder)
	if err != nil {
		return err
	}
	var later []string
	for _, e := range entries {
		path := filepath.Join(w.folder, e.Name())
		err := w.remove(path)
		if err == nil {
			continue
		}
		if !strings.HasPrefix(e.Name(), workPrefix) {
			return err
		}
		programs, err := os.ReadDir(path)
		if err != nil {
			return err
		}
		for _, p := range programs {
			later = append(later, filepath.Join(path, p.Name()))
		}
		later = append(later, path)
	}
	for _, path := range append(later, w.folder) { // which must be empty by then
		if err := w.removeLater(path); err != nil {
			return err
		}
	}
	return nil
}

func (w winService) Start(ctx context.Context) error {
	asked := false
	return w.until(ctx, startLimit, "the service did not start", func(s winState) (bool, error) {
		switch {
		case s.phase == running:
			return true, nil
		case s.phase != stopped:
			return false, nil
		case asked:
			return false, errors.New("the service was started, but ended at once")
		}
		asked = true
		return false, w.services.start()
	})
}

func (w winService) Stop(ctx context.Context) error {
	// Nothing keeps Windows from starting it again after a crash, so that is waited for.
	var again time.Duration
	return w.until(ctx, stopLimit+restartAfter, "the service did not stop", func(s winState) (bool, error) {
		switch {
		case !s.installed, s.phase == stopped && !s.crashed:
			return true, nil
		case s.phase == stopped:
			again += jobPoll
			return again > restartAfter+10*time.Second, nil
		case s.phase == running:
			return false, w.services.stop()
		}
		return false, nil
	})
}

// until calls done with the state of the service until it returns true or an error.
func (w winService) until(ctx context.Context, limit time.Duration, failed string, done func(winState) (bool, error)) error {
	for waited := time.Duration(0); ; waited += jobPoll {
		state, err := w.services.state()
		if err != nil {
			return err
		}
		if ok, err := done(state); ok || err != nil {
			return err
		}
		if waited >= limit {
			return fmt.Errorf("%s in time", failed)
		}
		if err := w.pause(ctx, jobPoll); err != nil {
			return err
		}
	}
}

func (w winService) Query() (Status, error) {
	state, err := w.services.state()
	if err != nil || !state.installed {
		return Status{}, err
	}
	status := Status{Installed: true, Running: state.phase != stopped || state.crashed, DataDir: dataDirIn(state.command),
		Soon: state.phase == stopped && state.waits && w.uptime() < delayed}
	if _, err := os.Stat(w.folder); !errors.Is(err, fs.ErrNotExist) {
		status.Folder = w.folder
	}
	return status, nil
}

// dataDirIn returns the data folder in the command of the job, or "" for the default.
func dataDirIn(command []string) string {
	if at := slices.Index(command, "--data-dir") + 1; at > 0 && at < len(command) {
		return command[at]
	}
	return ""
}
