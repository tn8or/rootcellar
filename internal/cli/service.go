// SPDX-License-Identifier: MPL-2.0

package cli

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/tn8or/rootcellar/internal/datadir"
	"github.com/tn8or/rootcellar/internal/logfile"
	"github.com/tn8or/rootcellar/internal/paths"
	"github.com/tn8or/rootcellar/internal/restic"
	"github.com/tn8or/rootcellar/internal/service"
)

const (
	logSize      = 5_000_000 // of each of the two files
	logShown     = 20        // lines, when the job does not start
	startTimeout = time.Minute
	startPoll    = 500 * time.Millisecond
)

// afterRestart is when the background job starts by itself.
var afterRestart = afterRestartOn(runtime.GOOS)

func afterRestartOn(system string) string {
	if system == "darwin" { // where it belongs to the user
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
	if err != nil {
		return c.startAgain(job.Running, err)
	}
	start := c.ctx
	if job.Running { // it must not be left stopped, also after Ctrl-C
		start = context.WithoutCancel(start)
	}
	if err := c.Service.Start(start); err != nil {
		return fmt.Errorf("Rootcellar was installed, but did not start: %w. No backups are made until this is solved", err)
	}
	repository, runs := c.started(s.version)
	about := fmt.Sprintf("The installed program is\n\n  %s\n\n", installed.Program)
	if installed.Other != "" {
		about += fmt.Sprintf("There is another copy of the app, which this background job does not use:\n\n  %s\n\n", installed.Other)
	}
	about += "See how it goes with\n\n  " + c.command("status")
	switch {
	case repository == datadir.RepositoryOpened:
		c.say("\nRootcellar now runs in the background, %s. %s", afterRestart, about)
		return nil
	case c.ctx.Err() != nil:
		return c.ctx.Err()
	case !runs:
		c.sayLog()
		return fmt.Errorf("Rootcellar was installed, but did not start within %s. No backups are made until this is solved. The log %s may tell why", duration(startTimeout), c.dir.Log())
	}
	c.say("\nRootcellar is installed and runs in the background, %s,\nbut has not opened the backups yet. It keeps trying. %s", afterRestart, about)
	c.sayLog()
	if repository == restic.Offline.String() {
		return nil // the connection may be back later
	}
	return fmt.Errorf("Rootcellar cannot open the backups. No backups are made until this is solved. The log %s may tell why", c.dir.Log())
}

// replace installs the job while no copy runs, which the lock makes sure of.
func (c *call) replace() (installed service.Installed, err error) {
	lock, err := c.dir.Lock("install")
	var held *datadir.HeldError
	if errors.As(err, &held) {
		todo := "Wait until it is done"
		if held.Command == "run" {
			todo = "It may be in another window. Stop it there"
		}
		return installed, fmt.Errorf(`%w. %s, and run "rootcellar install" again. Nothing was changed`, err, todo)
	} else if err != nil {
		return installed, err
	}
	defer lock.Unlock()
	return c.Service.Install(c.ctx, service.Job{DataDir: c.dataDir})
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

// started waits until the job, which runs with this configuration, has opened the
// backups. It returns what the job last said about that, and whether it runs.
func (c *call) started(version string) (repository string, runs bool) {
	after := c.after
	if after == nil {
		after = time.After
	}
	for waited := time.Duration(0); ; waited += startPoll {
		holder, held := c.dir.Holder()
		runs = held && holder.Command == "run" && holder.Config == version
		if runs {
			repository = holder.Repository
		} else {
			repository = ""
		}
		if repository == datadir.RepositoryOpened || waited >= startTimeout {
			return repository, runs
		}
		select {
		case <-c.ctx.Done():
			return repository, runs
		case <-after(startPoll):
		}
	}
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

// jobRuns tells whether the background job runs for this setup. If it does not, a copy
// that runs is in a window. One that cannot be asked about counts as not running.
func (c *call) jobRuns() bool {
	job, other, err := c.job()
	return err == nil && other == "" && job.Running
}

// restart says how to make the copy that runs read the configuration again.
func (c *call) restart() string {
	if c.jobRuns() {
		return `Run "rootcellar stop" and then "rootcellar start"`
	}
	return "Stop it and restart it"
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
