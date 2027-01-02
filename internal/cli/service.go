// SPDX-License-Identifier: MPL-2.0

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/tn8or/rootcellar/internal/access"
	"github.com/tn8or/rootcellar/internal/account"
	"github.com/tn8or/rootcellar/internal/datadir"
	"github.com/tn8or/rootcellar/internal/engine"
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

var (
	onMac     = runtime.GOOS == macOS
	onWindows = runtime.GOOS == "windows"
)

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
	if c.report != "" {
		return c.installForApp()
	}
	if err := c.Service.Check(); err != nil {
		return c.asAdministrator(err, "install")
	}
	p, err := c.planInstall()
	if err != nil {
		return err
	}
	if err := p.allow(); err != nil {
		return err
	}
	s := p.s
	c.say("These folders will be backed up:\n")
	for _, path := range folderPaths(s.cfg.Folders) {
		c.say("  %s", c.folderName(path))
	}
	if err := s.approve(p.person.Name); err != nil {
		return err
	}
	installed, err := p.carryOut()
	if err != nil {
		return err
	}
	now, runs := c.started(s.version, hasOpened)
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
	status := c.command("status")
	switch {
	case onWindows && installed.NoPath != nil:
		about += fmt.Sprintf("Windows does not know the command rootcellar, so write the whole path in PowerShell: %v.\n", installed.NoPath)
		status = quotedProgram(installed.Program) + strings.TrimPrefix(status, "rootcellar")
	case onWindows:
		about += "The command rootcellar is known in windows that you open from now on, so open a new one.\n"
	default:
		about, status = onLinux(installed, about, status)
	}
	about += "See how it goes with\n\n  " + status
	switch {
	case hasOpened(now) && now.NoShare:
		c.say("\nRootcellar is installed and runs in the background, %s. %s", afterRestart, about)
		c.sayLog()
		return notedError{fmt.Errorf("Rootcellar cannot open a network share with folders to back up. The log %s tells which. Those folders are not backed up until this is solved", c.dir.Log()), shareAdvice}
	case hasOpened(now):
		c.say("\nRootcellar now runs in the background, %s. %s", afterRestart, about)
		return c.fullAccess(s.version, now)
	case c.ctx.Err() != nil:
		return c.ctx.Err()
	case !runs:
		return c.notStarted()
	case now.Repository == "": // the first start on Windows downloads restic
		c.say("\nRootcellar is installed and runs in the background, %s.\nIt is still starting, which can take some minutes the first time. %s", afterRestart, about)
		return nil
	}
	c.say("\nRootcellar is installed and runs in the background, %s,\nbut has not opened the backups yet. It keeps trying. %s", afterRestart, about)
	c.sayLog()
	unreachable := now.Repository == restic.Offline.String() || now.Repository == restic.TargetRefused.String()
	if t := s.cfg.Target; t.IsLocal() && isShare(t.Path) && unreachable {
		return notedError{fmt.Errorf("Rootcellar cannot open the network share for the backups, %s. No backups are made until this is solved. The log %s may tell why", t.Path, c.dir.Log()), shareAdvice}
	}
	if now.Repository == restic.Offline.String() { // the connection may be back later
		return c.fullAccess(s.version, now)
	}
	return fmt.Errorf("Rootcellar cannot open the backups. No backups are made until this is solved. The log %s may tell why", c.dir.Log())
}

// installPlan is an install that has changed nothing yet, for the command and the window.
type installPlan struct {
	s      *session
	before service.Status // the job that is there
	person account.Person // who made the setup; empty if that is not known
	job    service.Job
}

// planInstall finds out if this setup can run in the background. It needs no rights, and
// changes nothing.
func (c *call) planInstall() (*installPlan, error) {
	s, err := c.loadSetUp()
	if err != nil {
		return nil, err
	}
	job, other, err := c.job()
	if err != nil {
		return nil, err
	} else if other != "" {
		return nil, fmt.Errorf(`the background job on this computer backs up another setup, with the data folder %s. To use this one instead, run "rootcellar uninstall" first, which ends the backups of the other one`, other)
	}
	person, _ := c.dir.Person() // if it is not known, approve tells
	if err := s.checkDrives(person.ID); err != nil {
		return nil, err
	}
	return &installPlan{s: s, before: job, person: person, job: service.Job{DataDir: c.dataDir}}, nil
}

// allow checks what could harm others, as the background job has more rights on Windows
// than the person. It needs the rights of an administrator there.
func (p *installPlan) allow() (err error) {
	if t := p.s.cfg.Target; t.IsLocal() {
		// If it is not there now, the background job checks it when it is.
		if err := p.s.checkSafety(t.Path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("%w. Nothing was changed", err)
		}
	}
	if onWindows {
		if p.job.Approved, err = p.s.dir.Approve(p.person.ID); err != nil {
			return fmt.Errorf("%w. Nothing was changed", err)
		}
	}
	return nil
}

// carryOut installs and starts the job. If it fails, a job that ran is started again.
func (p *installPlan) carryOut() (service.Installed, error) {
	c, none := p.s.call, service.Installed{}
	if p.before.Running {
		if err := c.Service.Stop(c.ctx); err != nil {
			return none, c.startAgain(true, err) // it may have stopped all the same
		}
	}
	installed, err := c.replace(p.job)
	if errors.Is(err, service.ErrNoApp) { // so there is nothing to start
		what := "app"
		if onWindows {
			what = "program"
		}
		return none, notedError{err, fmt.Sprintf("No backups are made until this is solved. Run the install command of the downloaded %s\nagain, or move the old %[1]s back.", what)}
	} else if err != nil {
		return none, c.startAgain(p.before.Running, err)
	}
	start := c.ctx
	if p.before.Running { // it must not be left stopped, also after Ctrl-C
		start = context.WithoutCancel(start)
	}
	if err := c.Service.Start(start); err != nil {
		return none, cannotStart(err)
	}
	return installed, nil
}

// hasOpened tells whether the job has told that it can open the backups.
func hasOpened(j datadir.HeldError) bool { return j.Repository == datadir.RepositoryOpened }

// replace installs the job while no copy runs, which the lock makes sure of.
func (c *call) replace(job service.Job) (installed service.Installed, err error) {
	lock, err := c.dir.Lock("install")
	var held *datadir.HeldError
	if errors.As(err, &held) {
		return installed, c.inTheWay(held, "install")
	} else if err != nil {
		return installed, err
	}
	defer lock.Unlock()
	if err := c.saveHome(); err != nil {
		return installed, err
	}
	return c.Service.Install(c.ctx, job)
}

// approve tells what the background job can do, and asks about the home folder if none is
// saved, which replace then does. person made the setup, or is "" if that is not known.
func (s *session) approve(person string) error {
	if shares := s.shares(); len(shares) > 0 {
		s.say("\nThese are on the network:\n")
		for _, path := range shares {
			s.say("  %s", path)
		}
		s.say("\nThe background job opens them as this computer, and not as you. Many servers and home\nstorage boxes refuse that.")
	}
	if onWindows {
		who := "The person who made this setup"
		if person != "" {
			who += ", " + person + ","
		}
		s.say("\nOn Windows, the background job can read every file. %s\ncan have any file on this computer backed up, and can restore it, also files of other people.", who)
		if person == "" {
			s.say("\nIt is not known who that is, so only an administrator can start and stop the background job.")
		}
	}
	if _, err := os.Stat(s.dir.HomeFile()); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	s.say("\nThis setup does not say whose folders they are. In the configuration, ~ is read as\n\n  %s\n", s.home)
	ok, err := s.person.yes(s.ctx, "Are these the right folders?")
	if err == nil && ok {
		return nil
	}
	if err == nil {
		err = errors.New(`Rootcellar was NOT installed, as the answer was not the whole word "yes". Nothing was changed`)
	} else if errors.Is(err, errNoAnswer) {
		err = fmt.Errorf("%w. Rootcellar was NOT installed. Nothing was changed", err)
	} else {
		return err
	}
	return notedError{err, fmt.Sprintf("If these are the right folders, run this again, and type yes:\n\n  %s\n\nIf ~ should be another folder, write the full paths of the folders instead of ~ in\n\n  %s\n\nand run this again.", s.commandHere("install"), s.dir.Config())}
}

// inTheWay is the error when another copy keeps command from its work.
func (c *call) inTheWay(held *datadir.HeldError, command string) error {
	todo := "Wait until it is done"
	if held.Command == "run" {
		todo = "It may be in another window. Stop it there"
	}
	return notedError{fmt.Errorf("%w. %s. Nothing was changed", held, todo), "After that, run this again:\n\n  " + c.commandHere(command)}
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
	return fmt.Errorf("Rootcellar was installed, but did not start within %s. No backups are made until this is solved. The log %s may tell why", duration(startTimeout), c.jobLog())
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
	waits := c.awaitsAccess()
	if waits {
		c.say(`
macOS keeps some files from Rootcellar, such as those of Mail, Messages and Safari, and
maybe other folders, such as Documents and Desktop. The first backup waits until you have
given Rootcellar access, or say that it is to go on without.`)
	} else {
		c.say(`
macOS keeps some files from Rootcellar, such as those of Mail, Messages and Safari, so
they are not backed up. Other folders, such as Documents and Desktop, may be kept from
it too. Everything that Rootcellar can read is still backed up.`)
	}
	c.say(`
To give the access, open this page, if it does not open by itself:

  System Settings, Privacy & Security, Full Disk Access

From macOS 27.3, only Privacy & Security opens by itself, and you click Full Disk
Access there. Turn on Rootcellar in the list.`)
	if job, _, err := c.job(); err == nil && job.App != "" {
		c.say("If it is not in the list, click + and choose\n\n  %s", job.App)
	}
	c.say(`
macOS may warn, and offer to give access to some folders only. Rootcellar needs full
access ("Bypass System Protections") to back up everything you chose.`)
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

When you have turned on the access, run "rootcellar restart". See if it worked with

  %s`, does, c.command("status --files"), c.command("status"))
	}
	_, err := c.person.ask(c.ctx, "Press Enter when it is on, or to go on without it: ")
	if errors.Is(err, errNoAnswer) { // nobody is there
		c.say("")
		if waits {
			c.say(`
Rootcellar does not have Full Disk Access, so the first backup waits. Nothing is backed up
yet. When you have turned on the access, run "rootcellar restart". To back up without it, run

  %s`, c.command("backup"))
			return nil
		}
		later("does not have")
		return nil
	} else if err != nil {
		return err
	}
	if waits { // as the question said, whatever the job finds; with the access, it changes nothing
		if err := c.dir.RequestWithoutAccess(); err != nil {
			return err
		}
	}
	c.say("\nStarting Rootcellar again...")
	now, runs, err := c.startAnew(c.ctx, version)
	switch {
	case err != nil:
		return err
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

// startAnew stops and starts the job, and waits until it has told what it can open, or wait ends.
func (c *call) startAnew(wait context.Context, version string) (now datadir.HeldError, runs bool, err error) {
	if err := c.Service.Stop(c.ctx); err != nil {
		return now, false, c.startAgain(true, err)
	}
	if err := c.Service.Start(context.WithoutCancel(c.ctx)); err != nil {
		return now, false, cannotStart(err)
	}
	waiting := *c
	waiting.ctx = wait
	now, runs = waiting.started(version, func(j datadir.HeldError) bool { return j.Repository != "" })
	return now, runs, nil
}

// jobLog returns the log of the job. On Windows, it has another one for when it does not use
// the data folder, as that is not the one that was approved.
func (c *call) jobLog() string {
	job, _, _ := c.job() // empty if it is not known
	return c.logOf(job)
}

func (c *call) logOf(job service.Status) string {
	usual := c.dir.Log()
	if job.Folder == "" {
		return usual
	}
	refused := datadir.Dir(job.Folder).Log()
	then, err := os.Stat(refused)
	if err != nil {
		return usual
	}
	if last, err := os.Stat(usual); err == nil && last.ModTime().After(then.ModTime()) {
		return usual
	}
	return refused
}

// sayLog shows the end of the log of the job.
func (c *call) sayLog() {
	b, err := os.ReadFile(c.jobLog())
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
		return c.asAdministrator(err, "uninstall")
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
	if job.Folder != "" {
		if _, err := os.Stat(job.Folder); err == nil {
			c.say("\nThe program could not remove itself while it runs. Windows removes what is left of it\nwhen the computer is restarted:\n\n  %s", job.Folder)
		}
		c.say("\nTo restore files, use the program that you installed from, or download it again.")
	}
	if job.App != "" {
		c.say("\n%s", keptText(job.App))
	}
	if job.Lingers {
		c.say("%s", lingersText)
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
		return c.inTheWay(&holder, "start")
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
		return `Run "rootcellar restart"`
	}
	return "Stop it and restart it"
}

// asAdministrator adds to err how to run command as an administrator, if that is what it
// needs. It is with the path of this program, as the other window opens in another folder.
func (c *call) asAdministrator(err error, command string) error {
	if !errors.Is(err, service.ErrNotAdministrator) {
		return err
	}
	return notedError{err, "Search for PowerShell in the Start menu, choose \"Run as administrator\", and run this there:\n\n  " + c.commandHere(command)}
}

// ownProgram returns the path of the program rootcellar, which the window is not.
func (c *call) ownProgram() (string, error) {
	if c.tool != "" {
		return c.tool, nil
	}
	return os.Executable()
}

// commandHere is command with the path of this program.
func (c *call) commandHere(rest string) string {
	program, err := c.ownProgram()
	if err != nil {
		return c.command(rest)
	}
	return quotedProgram(program) + strings.TrimPrefix(c.command(rest), "rootcellar")
}

// startCommand returns the command that starts the backups after a setup. Where the program
// can run in the background, that is with its path, as the shell does not know it yet.
func (c *call) startCommand() string {
	install := c.commandHere("install")
	switch err := c.Service.Check(); {
	case errors.Is(err, service.ErrNotAdministrator):
		return install + "\n\nin a PowerShell window that you open with \"Run as administrator\"."
	case err != nil:
		return c.command("run")
	}
	return install
}

// aliasLine returns a line that makes program the command rootcellar in new windows of
// Terminal on a Mac. An alias is read twice by the shell, so its value has quotes too.
func aliasLine(program string) string {
	return "echo " + quoted("alias rootcellar="+quoted(quoted(program))) + " >> ~/.zshrc"
}

// hosted calls run with the log that open returns in place of the screen, which a copy that the system
// has started does not have. That it ends with a problem is written there too.
func (c *call) hosted(open func() (io.WriteCloser, error), run func() error) error {
	w, err := open()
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
