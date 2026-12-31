// SPDX-License-Identifier: MPL-2.0

package cli

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/tn8or/rootcellar/internal/datadir"
	"github.com/tn8or/rootcellar/internal/logfile"
	"github.com/tn8or/rootcellar/internal/restic"
	"github.com/tn8or/rootcellar/internal/service"
)

const (
	logSize      = 5_000_000 // of each of the two files
	logShown     = 20        // lines, when the job does not start
	startTimeout = time.Minute
	startPoll    = 500 * time.Millisecond
)

func (c *call) install() error {
	if err := c.Service.Check(); err != nil {
		return err
	}
	s, err := c.loadSetUp()
	if err != nil {
		return err
	}
	c.say("These folders will be backed up:\n")
	for _, f := range s.cfg.Folders {
		c.say("  %s", f.Path)
	}
	job, err := c.Service.Query()
	if err != nil {
		return err
	}
	if job.Running {
		if err := c.Service.Stop(c.ctx); err != nil {
			if c.ctx.Err() != nil { // it may have stopped all the same
				return c.startAgain(true, err)
			}
			return err
		}
	}
	program, err := c.replace()
	if err != nil {
		return c.startAgain(job.Running, err)
	}
	start := c.ctx
	if job.Running { // it must not be left stopped, also after Ctrl-C
		start = context.WithoutCancel(start)
	}
	if err := c.Service.Start(start); err != nil {
		return err
	}
	repository, runs := c.started(s.version)
	const installed = "The installed program is\n\n  %s\n\nSee how it goes with\n\n  %s"
	switch {
	case repository == datadir.RepositoryOpened:
		c.say("\nRootcellar now runs in the background, also after a restart. "+installed, program, c.command("status"))
		return nil
	case c.ctx.Err() != nil:
		return c.ctx.Err()
	case !runs:
		c.sayLog()
		return fmt.Errorf("Rootcellar was installed, but did not start within %s. The log %s may tell why", duration(startTimeout), c.dir.Log())
	}
	c.say("\nRootcellar is installed and runs in the background, also after a restart, but has not\nopened the backups yet. It keeps trying. "+installed, program, c.command("status"))
	c.sayLog()
	if repository == restic.Offline.String() {
		return nil // the connection may be back later
	}
	return fmt.Errorf("Rootcellar cannot open the backups. The log %s may tell why", c.dir.Log())
}

// replace installs the job while no copy runs, which the lock makes sure of.
func (c *call) replace() (program string, err error) {
	lock, err := c.dir.Lock("install")
	var held *datadir.HeldError
	if errors.As(err, &held) {
		todo := "Wait until it is done"
		if held.Command == "run" {
			todo = "It may be in another window. Stop it there"
		}
		return "", fmt.Errorf(`%w. %s, and run "rootcellar install" again. Nothing was changed`, err, todo)
	} else if err != nil {
		return "", err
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
	if err := c.Service.Uninstall(c.ctx); err != nil {
		return err
	}
	c.say("Rootcellar no longer runs in the background, so nothing is backed up by itself.\n\nIts data folder is kept:\n\n  %s\n\nThe backups are still at the target.", c.dir)
	return nil
}

// mustBeInstalled is for what can only be done with a job.
func (c *call) mustBeInstalled() error {
	job, err := c.Service.Query()
	if err == nil && !job.Installed {
		err = errors.New(`Rootcellar is not installed to run in the background. Run "rootcellar install" first`)
	}
	return err
}

func (c *call) startJob() error {
	if err := c.mustBeInstalled(); err != nil {
		return err
	}
	if err := c.Service.Start(c.ctx); err != nil {
		return err
	}
	c.say(`Rootcellar is started in the background. "rootcellar status" shows how it goes.`)
	return nil
}

func (c *call) stopJob() error {
	if err := c.mustBeInstalled(); err != nil {
		return err
	}
	if err := c.Service.Stop(c.ctx); err != nil {
		return err
	}
	c.say(`Rootcellar is stopped, so nothing is backed up by itself. It starts again after the next restart or login, or with "rootcellar start".`)
	return nil
}

// jobRuns tells whether the background job runs. If it does not, a copy that runs is
// in a window. One that cannot be asked about counts as not running.
func (c *call) jobRuns() bool {
	job, err := c.Service.Query()
	return err == nil && job.Running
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
