// SPDX-License-Identifier: MPL-2.0

package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/tn8or/rootcellar/internal/alert"
	"github.com/tn8or/rootcellar/internal/config"
	"github.com/tn8or/rootcellar/internal/datadir"
	"github.com/tn8or/rootcellar/internal/engine"
	"github.com/tn8or/rootcellar/internal/service"
	"github.com/tn8or/rootcellar/internal/transfer"
)

// App offers what the commands do to the window: without questions or printed text, and
// with errors that say what to do. Only Overview and what is in app_restore.go may be called
// while another call is not done, and OldBackups.
type App struct {
	program Program
	dataDir string
	tool    string // the program rootcellar beside this one, or ""
	now     func() time.Time
	opened  *transfer.Bundle // from OpenSetup, until UseSetup has put it in place

	// hasAccess tells whether this program can read what macOS keeps from others.
	hasAccess     func(*session) bool
	accessTried   bool // the job was started again as hasAccess said yes
	versionOf     func(program string) string
	installChecks sync.Once
	canInstall    bool // what Service.Check said, which does not change

	history history // for what is in app_restore.go

	mu       sync.Mutex // for what Overview remembers
	setup    *loadedSetup
	checking *loadedSetup // the same again, until its result is known
	home     string       // what Dir.Home said while no file tells it
	job      askedJob
	read     readVersion
	starting awake // since the job has started, but does nothing yet
}

// AppError is an error for the person.
type AppError struct {
	Code string // for the window
	Text string // what went wrong
	Do   string // what the person can do about it
}

func (e *AppError) Error() string { return e.Text }

// Explain returns any error of App as one for the person.
func Explain(err error) *AppError {
	known, noted := (*AppError)(nil), notedError{}
	switch {
	case errors.As(err, &known):
		return known
	case errors.As(err, &noted):
		return &AppError{"other", err.Error(), noted.note}
	}
	return &AppError{"other", err.Error(), alert.Advice(err)}
}

// NewApp returns an App for the setup in dataDir, or in the usual place if that is "".
// From p, it uses neither In nor Out.
func NewApp(p Program, dataDir string) *App {
	a := &App{program: p, dataDir: dataDir, now: time.Now, hasAccess: readsAll, versionOf: service.BuildVersion}
	if own, err := os.Executable(); err == nil {
		a.tool = toolBeside(own)
		a.program.tool = a.tool
	}
	return a
}

// toolBeside returns the program rootcellar that belongs to the app own, or "". On the page with
// the downloads, each has its system in its name. The one that is named like the app is first, as
// one from before may be there too.
func toolBeside(own string) string {
	dir, name := filepath.Split(own)
	exe := ""
	if onWindows {
		exe = ".exe"
	}
	for _, name := range []string{
		strings.Replace(name, "rootcellar-app", "rootcellar", 1),
		"rootcellar" + exe,
		"rootcellar-" + runtime.GOOS + "-" + runtime.GOARCH + exe,
	} {
		tool := filepath.Join(dir, name)
		if info, err := os.Stat(tool); err == nil && info.Mode().IsRegular() && tool != filepath.Clean(own) {
			return tool
		}
	}
	return ""
}

// call is for one thing to do.
func (a *App) call(ctx context.Context) (*call, error) {
	c := &call{Program: a.program, options: options{dataDir: a.dataDir}, ctx: ctx, dir: datadir.Dir(a.dataDir)}
	if a.dataDir != "" {
		return c, nil
	}
	dir, err := datadir.Default()
	c.dir = dir
	return c, err
}

// command returns a command for the person, who may not have one called rootcellar.
func (a *App) command(c *call, rest string) string {
	return a.commandName() + strings.TrimPrefix(c.command(rest), "rootcellar")
}

func (a *App) commandName() string {
	if a.tool == "" {
		return "rootcellar"
	}
	return quotedProgram(a.tool)
}

// installAdvice says how to make Rootcellar run in the background.
func (a *App) installAdvice(c *call) string { return a.inTerminal(c, "install") }

// inTerminal says how to run a command that may need an administrator.
func (a *App) inTerminal(c *call, command string) string {
	where := "Open a terminal"
	switch {
	case onMac:
		where = "Open Terminal"
	case onWindows:
		where = `Search for PowerShell in the Start menu, choose "Run as administrator"`
	}
	return fmt.Sprintf("%s and run: %s", where, a.command(c, command))
}

const (
	otherSetup    = "The background job on this computer backs up another setup, with the data folder %s."
	leaveWindow   = `Stop the command in its window first. Then press Start.`
	notInstalled  = "Rootcellar is not installed to run in the background."
	tryAgainLater = "Wait until it is done, and try again."
)

// BackUpNow asks the copy that runs to back up folder, or all folders if it is "". It sees
// that within a minute. If none runs, nothing is asked for.
func (a *App) BackUpNow(ctx context.Context, folder string) (err error) {
	defer a.shown(&err)
	c, err := a.call(ctx)
	if err != nil {
		return err
	}
	s, err := c.loadSetUp()
	if errors.Is(err, errNotSetUp) {
		return &AppError{"not-set-up", "Nothing was backed up, as Rootcellar is not set up yet.", ""}
	} else if err != nil {
		return err
	}
	holder, held := c.dir.Holder()
	switch {
	case held && holder.Command != "run":
		return busyWith(holder.Command)
	case !held:
		return &AppError{"not-running", "Nothing was backed up, as Rootcellar is stopped.", "Press Start. What is due is then backed up by itself."}
	case holder.Config == "":
		return &AppError{"starting", "Rootcellar is just starting.", "Try again in a moment."}
	case holder.Config != s.version:
		return &AppError{"older", "Rootcellar runs with older settings than those that are saved now.", restartAdvice(holder)}
	}
	folders := s.cfg.Folders
	if folder != "" {
		f, ok := findFolder(folders, c.fromApp(folder))
		if !ok {
			return &AppError{"no-folder", fmt.Sprintf("%s is not among the folders that are backed up.", c.folderName(c.fromApp(folder))), ""}
		}
		folders = []config.Folder{f}
	}
	if err := c.requestBackups(folders); err != nil {
		return err
	}
	if waitsToStart(holder) {
		return &AppError{"waits", "Rootcellar runs, but cannot start the backups yet.", "It makes this backup when that is solved."}
	}
	return nil
}

// restartAdvice is restart for someone who has the window.
func restartAdvice(running datadir.HeldError) string {
	if running.Hosted {
		return "Press Start again. Until then, the changes are not used."
	}
	return `Stop the command in the window that it runs in, and run it again. Until then, the changes are not used.`
}

// Start starts the background job.
func (a *App) Start(ctx context.Context) (err error) {
	defer a.shown(&err)
	c, err := a.ownJob(ctx)
	if err != nil {
		return err
	}
	if holder, held := c.dir.Holder(); held && holder.Command == "run" && !holder.Hosted {
		return &AppError{"window", "Rootcellar runs in a window already.", leaveWindow}
	}
	defer a.forgetJob()
	return c.Service.Start(ctx)
}

// Stop stops the background job until the next restart or login, and returns when it has
// stopped.
func (a *App) Stop(ctx context.Context) (err error) {
	defer a.shown(&err)
	c, err := a.ownJob(ctx)
	if err != nil {
		return err
	}
	defer a.forgetJob()
	return c.Service.Stop(ctx)
}

// Restart stops the background job and starts it, so that it reads the settings again and gets
// what the system allows it since. It is not left stopped if the stop fails. A backup that was
// cut off goes on.
func (a *App) Restart(ctx context.Context) (err error) {
	defer a.shown(&err)
	c, err := a.ownJob(context.WithoutCancel(ctx))
	if err != nil {
		return err
	}
	holder, held := c.dir.Holder()
	if held && holder.Command == "run" && !holder.Hosted {
		return &AppError{"window", "Rootcellar runs in a window already.", leaveWindow}
	}
	s, err := c.loadSetUp()
	if err != nil { // with which the job would end its backups
		return &AppError{"not-restarted", "The settings cannot be used: " + err.Error(), "Rootcellar was not started again. If it runs, it goes on with the settings it has."}
	}
	again := s.cutOff(holder, held, a.now())
	defer a.forgetJob()
	if err := c.Service.Stop(c.ctx); err != nil && c.runsNow() {
		return err
	} // or it has stopped all the same, and must be started
	if err := c.Service.Start(c.ctx); err != nil {
		return &AppError{"not-started", "Rootcellar was stopped, and did not start again: " + err.Error() + ". No backups are made until this is solved.", "Press Start."}
	}
	return c.goOn(again)
}

// cutOff returns the folder of the backup that stops with the copy that runs, if it must be
// asked for again. One that is due is tried again by itself.
func (s *session) cutOff(holder datadir.HeldError, held bool, now time.Time) (folder string) {
	b := background{running: held && holder.Command == "run", held: held, holder: holder}
	runs, _ := s.turns(b, now)
	for _, f := range s.cfg.Folders {
		if f.Path == runs && engine.NextBackup(f, s.state.Folders[runs], now).After(now) {
			folder = runs
		}
	}
	return folder
}

// goOn asks for the backup from cutOff.
func (c *call) goOn(folder string) error {
	if folder == "" {
		return nil
	}
	if err := c.dir.RequestBackup(folder); err != nil {
		return &AppError{"not-resumed", "Rootcellar runs again, but the backup that was stopped does not go on by itself before it is due: " + err.Error(), "Press Back up now on the first page."}
	}
	return nil
}

// ownJob returns a call if there is a job for this setup. The window must not stop or start
// that of another one.
func (a *App) ownJob(ctx context.Context) (*call, error) {
	c, err := a.call(ctx)
	if err != nil {
		return nil, err
	}
	switch job, other, err := c.job(); {
	case err != nil:
		return nil, err
	case !job.Installed:
		return nil, &AppError{"not-installed", notInstalled, a.installAdvice(c)}
	case other != "":
		return nil, &AppError{"other-setup", fmt.Sprintf(otherSetup, other), ""}
	}
	return c, nil
}

// askedJob is what the system said about the job. To ask starts a program on a Mac, so it
// is kept for a while.
type askedJob struct {
	at     time.Time
	holder datadir.HeldError // the lock at that time. If it changes, so may the job
	held   bool
	status service.Status
	other  string
	err    error
}

const askJobEvery = 10 * time.Second

func (a *App) forgetJob() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.job, a.starting = askedJob{}, awake{}
}

// background is how the job is, as it was told within askJobEvery.
func (a *App) background(c *call) background {
	holder, held := c.dir.Holder()
	return backgroundOf(holder, held, func() (service.Status, string, error) {
		j, now := &a.job, a.now()
		if age := now.Sub(j.at); age < 0 || age >= askJobEvery || j.held != held || j.holder != holder {
			*j = askedJob{at: now, holder: holder, held: held}
			j.status, j.other, j.err = c.job()
		}
		return j.status, j.other, j.err
	})
}
