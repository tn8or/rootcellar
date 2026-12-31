// SPDX-License-Identifier: MPL-2.0

package cli

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/tn8or/rootcellar/internal/access"
	"github.com/tn8or/rootcellar/internal/datadir"
	"github.com/tn8or/rootcellar/internal/engine"
	"github.com/tn8or/rootcellar/internal/logfile"
	"github.com/tn8or/rootcellar/internal/paths"
	"github.com/tn8or/rootcellar/internal/restic"
	"github.com/tn8or/rootcellar/internal/service"
	"github.com/tn8or/rootcellar/internal/state"
)

const (
	logSize      = 5_000_000 // of each of the two files
	logShown     = 20        // lines, when the job does not start
	startTimeout = time.Minute
	startPoll    = 500 * time.Millisecond
)

const macOS = "darwin"

var onMac = runtime.GOOS == macOS

// afterRestart is when the background job starts by itself.
var afterRestart = afterRestartOn(runtime.GOOS)

func afterRestartOn(system string) string {
	if system == macOS { // where it belongs to the user
		return "also after a restart, when you log in"
	}
	return "also after a restart"
}

// job returns the background job, of which there can be only one. other is its data
// folder if that is not the one of this call.
func (c *call) job() (job service.Status, other string, err error) {
	job, err = c.Service.Query()
	if err != nil || !job.Installed {
		return job, "", err
	}
	dir := datadir.Dir(job.DataDir)
	if dir == "" {
		if dir, err = datadir.Default(); err != nil {
			return job, "", err
		}
	}
	if !paths.Same(paths.Resolve(string(dir)), paths.Resolve(string(c.dir))) {
		other = string(dir)
	}
	return job, other, nil
}

func (c *call) install() error {
	if err := c.Service.Check(); err != nil {
		return err
	}
	s, err := c.loadSetUp()
	if err != nil {
		return err
	}
	job, other, err := c.job()
	if err != nil {
		return err
	} else if other != "" {
		return fmt.Errorf(`the background job on this computer backs up another setup, with the data folder %s. To use this one instead, run "rootcellar uninstall" first, which ends the backups of the other one`, other)
	}
	c.say("These folders will be backed up:\n")
	for _, f := range s.cfg.Folders {
		c.say("  %s", f.Path)
	}
	if job.Running {
		if err := c.Service.Stop(c.ctx); err != nil {
			return c.startAgain(true, err) // it may have stopped all the same
		}
	}
	installed, err := c.replace()
	if errors.Is(err, service.ErrNoApp) { // so there is nothing to start
		return notedError{err, "No backups are made until this is solved. Run the install command of the downloaded app\nagain, or move the old app back."}
	} else if err != nil {
		return c.startAgain(job.Running, err)
	}
	start := c.ctx
	if job.Running { // it must not be left stopped, also after Ctrl-C
		start = context.WithoutCancel(start)
	}
	if err := c.Service.Start(start); err != nil {
		return cannotStart(err)
	}
	opened := func(j datadir.HeldError) bool { return j.Repository == datadir.RepositoryOpened }
	now, runs := c.started(s.version, opened)
	about := "The installed program is"
	if installed.Version != "" {
		about += " version " + installed.Version
		if installed.Before != "" {
			about += ", in place of " + installed.Before
		}
	}
	about += fmt.Sprintf(":\n\n  %s\n\n", installed.Program)
	if installed.Other != "" {
		about += fmt.Sprintf("There is another copy of the app, which this background job does not use:\n\n  %s\n\n", installed.Other)
	}
	if onMac {
		about += fmt.Sprintf("The command rootcellar is only known in Terminal when you have pasted this line there\nonce, and opened a new window:\n\n  %s\n\n", aliasLine(installed.Program))
	}
	about += "See how it goes with\n\n  " + c.command("status")
	switch {
	case opened(now):
		c.say("\nRootcellar now runs in the background, %s. %s", afterRestart, about)
		return c.fullAccess(s.version, now)
	case c.ctx.Err() != nil:
		return c.ctx.Err()
	case !runs:
		return c.notStarted()
	}
	c.say("\nRootcellar is installed and runs in the background, %s,\nbut has not opened the backups yet. It keeps trying. %s", afterRestart, about)
	c.sayLog()
	if now.Repository == restic.Offline.String() { // the connection may be back later
		return c.fullAccess(s.version, now)
	}
	return fmt.Errorf("Rootcellar cannot open the backups. No backups are made until this is solved. The log %s may tell why", c.dir.Log())
}

// replace installs the job while no copy runs, which the lock makes sure of.
func (c *call) replace() (installed service.Installed, err error) {
	lock, err := c.dir.Lock("install")
	var held *datadir.HeldError
	if errors.As(err, &held) {
		return installed, inTheWay(held, "install")
	} else if err != nil {
		return installed, err
	}
	defer lock.Unlock()
	return c.Service.Install(c.ctx, service.Job{DataDir: c.dataDir})
}

// inTheWay is the error when another copy keeps command from its work.
func inTheWay(held *datadir.HeldError, command string) error {
	todo := "Wait until it is done"
	if held.Command == "run" {
		todo = "It may be in another window. Stop it there"
	}
	return fmt.Errorf(`%w. %s, and run "rootcellar %s" again. Nothing was changed`, held, todo, command)
}

// startAgain starts the job if install has stopped it, and returns err, which is why
// install cannot go on.
func (c *call) startAgain(ran bool, err error) error {
	if !ran {
		return err
	}
	if startErr := c.Service.Start(context.WithoutCancel(c.ctx)); startErr != nil {
		return notedError{err, fmt.Sprintf(`The background job was stopped, and could not be started again: %v. Start it with "rootcellar start".`, startErr)}
	}
	return err
}

func cannotStart(err error) error {
	return fmt.Errorf("Rootcellar was installed, but did not start: %w. No backups are made until this is solved", err)
}

// notStarted shows the log, and returns the error for a job that does not run in time.
func (c *call) notStarted() error {
	c.sayLog()
	return fmt.Errorf("Rootcellar was installed, but did not start within %s. No backups are made until this is solved. The log %s may tell why", duration(startTimeout), c.dir.Log())
}

// started waits until the job, which runs with this configuration, has told enough. It
// returns what the job last told, and whether it runs.
func (c *call) started(version string, enough func(datadir.HeldError) bool) (job datadir.HeldError, runs bool) {
	for waited := time.Duration(0); ; waited += startPoll {
		holder, held := c.dir.Holder()
		runs = held && holder.Command == "run" && holder.Hosted && holder.Config == version
		if runs {
			job = holder
		} else {
			job = datadir.HeldError{}
		}
		if enough(job) || waited >= startTimeout {
			return job, runs
		}
		select {
		case <-c.ctx.Done():
			return job, runs
		case <-c.timer(startPoll):
		}
	}
}

// timer is time.After, which tests replace.
func (c *call) timer(d time.Duration) <-chan time.Time {
	if c.after != nil {
		return c.after(d)
	}
	return time.After(d)
}

// fullAccess helps a person to turn on Full Disk Access if the job says that it does not
// have it, and starts the job again, as macOS gives nothing to a program that runs. What
// this copy may read does not matter, as it has the access of the terminal.
func (c *call) fullAccess(version string, now datadir.HeldError) error {
	if !now.NoFullAccess {
		return nil
	}
	c.say(`
macOS keeps some files from Rootcellar, such as those of Mail, Messages and Safari, so
they are not backed up. Other folders, such as Documents and Desktop, may be kept from
it too. Everything that Rootcellar can read is still backed up.

To back them up too, open this page, if it does not open by itself:

  System Settings, Privacy & Security, Full Disk Access

Turn on Rootcellar there.`)
	if job, _, err := c.job(); err == nil && job.App != "" {
		c.say("If it is not in the list, click + and choose\n\n  %s", job.App)
	}
	c.say("")
	open := c.openAccessSettings
	if open == nil {
		open = access.OpenSettings
	}
	_ = open(c.ctx) // if it fails, the text still tells the way
	later := func(does string) {
		c.say(`
Rootcellar %s Full Disk Access, so some files are not backed up,
such as those of Mail, Messages and Safari, and maybe those in Documents and Desktop.
Everything that Rootcellar can read is still backed up. After a backup, this lists what
could not be read:

  %s

When you have turned on the access, run "rootcellar stop" and "rootcellar start". See if
it worked with

  %s`, does, c.command("status --files"), c.command("status"))
	}
	_, err := c.person.ask(c.ctx, "Press Enter when it is on, or to go on without it: ")
	if errors.Is(err, errNoAnswer) { // nobody is there
		c.say("")
		later("does not have")
		return nil
	} else if err != nil {
		return err
	}
	c.say("\nStarting Rootcellar again...")
	if err := c.Service.Stop(c.ctx); err != nil {
		return c.startAgain(true, err)
	}
	if err := c.Service.Start(context.WithoutCancel(c.ctx)); err != nil {
		return cannotStart(err)
	}
	now, runs := c.started(version, func(j datadir.HeldError) bool { return j.Repository != "" })
	switch {
	case c.ctx.Err() != nil:
		return c.ctx.Err()
	case !runs:
		return c.notStarted()
	case now.Repository == "":
		c.say("\nRootcellar runs again, but has not told yet if it has the access. See it with\n\n  %s", c.command("status"))
	case now.NoFullAccess:
		later("still does not have")
	default:
		c.say("\nRootcellar now has Full Disk Access, and backs up those files too.")
	}
	return nil
}

// sayLog shows the end of the log of the job.
func (c *call) sayLog() {
	b, err := os.ReadFile(c.dir.Log())
	if err != nil {
		c.say("\nThere is no log to show: %v", err)
		return
	}
	lines := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	lines = lines[max(0, len(lines)-logShown):]
	c.say("\nThe end of the log:\n\n%s\n", strings.Join(lines, "\n"))
}

func (c *call) uninstall() error {
	job, other, err := c.job()
	if err := c.Service.Uninstall(c.ctx); err != nil {
		return err
	}
	c.say("Rootcellar no longer runs in the background, so nothing is backed up by itself.")
	if err == nil {
		dir := c.dir
		if other != "" {
			dir = datadir.Dir(other)
		}
		forgetJob(dir)
	}
	switch {
	case err != nil: // it is not known which setup it was for
		c.say("\nIts data folder is kept.")
	case other != "":
		c.say("\nThe job was for another setup than this one. Its data folder is kept:\n\n  %s", other)
	default:
		c.say("\nIts data folder is kept:\n\n  %s", c.dir)
	}
	c.say("\nThe backups are still at the target.")
	if job.App != "" {
		c.say("\nThe app is kept too, as it can still restore your files:\n\n  %s\n\nWhen you no longer need it, put it in the Trash.", job.App)
	}
	return nil
}

// jobProblems are what only the background job reports.
var jobProblems = []string{engine.AccessProblem, engine.StartProblem}

// forgetJob removes the problems of the job that was uninstalled from its state. If that
// fails, status still does not show them.
func forgetJob(dir datadir.Dir) {
	lock, err := dir.Lock("uninstall")
	if err != nil {
		return
	}
	defer lock.Unlock()
	st, err := state.Load(dir.State())
	if err != nil {
		return
	}
	before, refused := len(st.Problems), st.NoFullAccess
	st.NoFullAccess = false
	for _, problem := range jobProblems {
		delete(st.Problems, problem)
	}
	st.Reported = slices.DeleteFunc(st.Reported, func(p string) bool { return slices.Contains(jobProblems, p) })
	if len(st.Problems) < before || refused {
		st.Save(dir.State())
	}
}

// installedJob is job for what can only be done with one.
func (c *call) installedJob() (other string, err error) {
	job, other, err := c.job()
	if err == nil && !job.Installed {
		err = errors.New(`Rootcellar is not installed to run in the background. Run "rootcellar install" first`)
	}
	return other, err
}

func (c *call) startJob() error {
	other, err := c.installedJob()
	if err != nil {
		return err
	}
	dir := c.dir
	if other != "" {
		dir = datadir.Dir(other)
	}
	if holder, held := dir.Holder(); held && holder.Command == "run" && !holder.Hosted {
		return inTheWay(&holder, "start")
	}
	if err := c.Service.Start(c.ctx); err != nil {
		return err
	}
	if other != "" {
		c.say("Rootcellar is started in the background. It backs up another setup than this one, with the data folder\n\n  %s\n\nSee how it goes with\n\n  rootcellar status --data-dir %s", other, quoted(other))
		return nil
	}
	c.say(`Rootcellar is started in the background. "rootcellar status" shows how it goes.`)
	return nil
}

func (c *call) stopJob() error {
	other, err := c.installedJob()
	if err != nil {
		return err
	}
	if err := c.Service.Stop(c.ctx); err != nil {
		return err
	}
	c.say(`Rootcellar is stopped, so nothing is backed up by itself. It starts again after the next restart or login, or with "rootcellar start".`)
	if other != "" {
		c.say("\nIt backs up another setup than this one, with the data folder\n\n  %s", other)
	}
	return nil
}

// restart says how to make the copy that runs read the configuration again.
func restart(running datadir.HeldError) string {
	if running.Hosted {
		return `Run "rootcellar stop" and then "rootcellar start"`
	}
	return "Stop it and restart it"
}

// startCommand returns the command that starts the backups after a setup. Where the program
// can run in the background, that is with its path, as the shell does not know it yet.
func (c *call) startCommand() string {
	program, err := os.Executable()
	if err != nil || c.Service.Check() != nil {
		return c.command("run")
	}
	return quoted(program) + strings.TrimPrefix(c.command("install"), "rootcellar")
}

// aliasLine returns a line that makes program the command rootcellar in new windows of
// Terminal on a Mac. An alias is read twice by the shell, so its value has quotes too.
func aliasLine(program string) string {
	return "echo " + quoted("alias rootcellar="+quoted(quoted(program))) + " >> ~/.zshrc"
}

// hosted calls run with the log in place of the screen, which a copy that the system
// has started does not have. That it ends with a problem is written there too.
func (c *call) hosted(run func() error) error {
	w, err := logfile.Open(c.dir.Log(), logSize)
	if err != nil {
		fmt.Fprintf(c.Err, "rootcellar: the log cannot be written: %v\n", err)
		return run()
	}
	defer w.Close()
	c.Out, c.Err = w, w
	log.SetOutput(w)
	if err := run(); err != nil {
		log.Print("ended with a problem")
		c.explain(c.ctx, err)
		return errDone
	}
	return nil
}
