// SPDX-License-Identifier: MPL-2.0

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"path/filepath"
	"slices"
	"time"

	"github.com/tn8or/rootcellar/internal/access"
	"github.com/tn8or/rootcellar/internal/alert"
	"github.com/tn8or/rootcellar/internal/config"
	"github.com/tn8or/rootcellar/internal/datadir"
	"github.com/tn8or/rootcellar/internal/engine"
	"github.com/tn8or/rootcellar/internal/logfile"
	"github.com/tn8or/rootcellar/internal/paths"
	"github.com/tn8or/rootcellar/internal/restic"
	"github.com/tn8or/rootcellar/internal/secrets"
	"github.com/tn8or/rootcellar/internal/state"
)

const mailTimeout = 30 * time.Second

func (c *call) runEngine() error {
	if !c.Hosted {
		return c.runAllTheTime()
	}
	if c.Approved == nil {
		return c.hosted(func() (io.WriteCloser, error) { return logfile.Open(c.dir.Log(), logSize) }, c.runAllTheTime)
	}
	// The person can change the data folder, and this copy has more rights. So nothing is
	// made there before it is known to be the one that an administrator has approved.
	if err := c.openApproved(); err != nil {
		return c.hosted(func() (io.WriteCloser, error) { return logfile.Open(c.tools().Log(), logSize) }, func() error { return err })
	}
	defer c.folder.Close()
	return c.hosted(func() (io.WriteCloser, error) {
		return logfile.OpenIn(c.folder, filepath.Base(c.dir.Log()), logSize)
	}, c.runAllTheTime)
}

// openApproved opens the approved data folder, and makes it the one of this call.
func (c *call) openApproved() (err error) {
	if c.approval, err = c.Approved(); err != nil {
		return err
	}
	if c.folder, err = c.approval.Open(); err != nil {
		return err
	}
	c.dir = datadir.Dir(c.approval.Folder)
	return nil
}

func (c *call) runAllTheTime() error {
	command := "run"
	if c.Hosted {
		command += datadir.Hosted
	}
	lock, err := c.lock(command)
	if err != nil {
		return err
	}
	defer lock.Unlock()
	if c.Hosted { // from now on, nobody can send this copy to another folder
		if c.dir, err = lock.Dir(); err != nil {
			return err
		}
	}
	s, err := c.loadSetUp()
	if err != nil {
		return err
	}
	lock.ReportVersion(s.Version)
	if err := lock.UseConfig(s.version); err != nil {
		return err
	}
	open := s.open
	if c.Hosted {
		open = func() (*restic.Repo, error) { return s.openInTime(lock) }
	}
	repo, err := open()
	if err != nil {
		if c.ctx.Err() != nil {
			return nil // a normal stop
		}
		return err
	}

	log.SetOutput(c.Err)                                        // the engine logs too
	if _, open := s.state.Problems[engine.StartProblem]; open { // also when a run by hand is what works again
		log.Print("what kept the backups from starting is solved")
		s.alerter().Report(engine.Event{Problem: engine.StartProblem, Solved: true})
		s.saveState() // the engine sends the mail
	}
	s.photosTurn = photosTurn
	e := s.engine(repo)
	report, afterTick := e.Report, e.AfterTick
	e.Report = func(ev engine.Event) {
		if ev.Solved && ev.Problem == engine.DamageProblem {
			log.Print("the cleanup was started again after damage")
		} else if ev.Solved {
			log.Printf("solved: %s", ev.Problem)
		} else if ev.Folder == "" { // Done tells about the others
			log.Printf("%s: %s", ev.Problem, ev.Text)
		}
		report(ev)
	}
	e.Done = func(f config.Folder, result restic.BackupResult, err error) {
		if err != nil {
			log.Printf("%s was not backed up: %v", f.Path, err)
			return
		}
		log.Printf("%s was backed up: %s", f.Path, summary(result))
	}
	noPassword := s.tellAboutMail(lock)
	e.AfterTick = func(ctx context.Context) {
		if ctx.Err() == nil {
			mailWorks := s.doRequests(e)
			// It can be stored while this runs. One that the system refuses is not asked for
			// again, as the system may ask the person each time.
			if noPassword != nil && (mailWorks || errors.Is(noPassword, secrets.ErrNotFound)) {
				noPassword = s.tellAboutMail(lock)
			}
		}
		afterTick(ctx)
	}
	log.Printf("started, with %s to back up", count(len(s.cfg.Folders), "folder"))
	if warning := s.noMail(); warning != "" {
		log.Print(warning)
	}
	if c.Hosted {
		if err := s.openBackups(lock, repo); err != nil {
			return err
		}
	}
	if err := e.Run(c.ctx); err != nil {
		return err
	}
	log.Print("stopped")
	return nil
}

// tellAboutMail tells others through the lock if there is no password for the mail server, as
// the window does not read it.
func (s *session) tellAboutMail(lock *datadir.Lock) (missing error) {
	missing = s.checkMailPassword()
	if err := lock.ReportMail(missing != nil); err != nil {
		log.Printf("the lock cannot tell about the mail: %v", err)
	}
	return missing
}

const openAgain = time.Minute

// openInTime is open for the background job. Nobody sees why it ends, so it tries until it
// works, and tells about it in the lock, the log and a mail. The error is that of ctx.
func (s *session) openInTime(lock *datadir.Lock) (*restic.Repo, error) {
	alerter, told := s.alerter(), ""
	for {
		repo, err := s.open()
		if err == nil {
			return repo, nil
		}
		if s.ctx.Err() != nil {
			return nil, s.ctx.Err()
		}
		alerter.Report(engine.Event{Problem: engine.StartProblem, Kind: restic.CannotStart, Text: err.Error()})
		if first := told == ""; told != err.Error() {
			told = err.Error()
			log.Printf("the backups cannot start yet: %v", err)
			if first {
				if err := lock.ReportRepository(restic.CannotStart.String(), s.refused()); err != nil {
					return nil, err
				}
				if warning := s.noMail(); warning != "" {
					log.Print(warning)
				}
				s.tellAboutMail(lock)
			}
		}
		s.sendMail(s.ctx, alerter)
		select {
		case <-s.ctx.Done():
			return nil, s.ctx.Err()
		case <-s.timer(openAgain):
		}
	}
}

// waitsToStart tells whether the background job waits in openInTime.
func waitsToStart(holder datadir.HeldError) bool {
	return holder.Repository == restic.CannotStart.String()
}

// refused tells whether macOS keeps this copy out of some folders.
func (s *session) refused() bool {
	_, refused := access.Refused(s.cfg, s.home)
	return refused
}

// openLimit is how long the first look at the backups may take. A server that does
// not answer is given up on before that.
var openLimit = 40 * time.Second

// openBackups looks whether the backups can be opened, and whether macOS lets the
// background job read all files. It tells others through the lock, as install waits for that. The engine
// runs also if the backups cannot be opened, and keeps trying.
func (s *session) openBackups(lock *datadir.Lock, repo *restic.Repo) error {
	ctx, cancel := context.WithTimeout(s.ctx, openLimit)
	defer cancel()
	shares := make(chan map[string]error, 1)
	go func() { shares <- closedShares(ctx, s.sharedFolders(), shareLimit, openFolder) }()
	err := repo.Open(ctx)
	closed := <-shares
	if s.ctx.Err() != nil {
		return nil
	}
	result := datadir.RepositoryOpened
	// A locked repository has been reached.
	if err != nil && (ctx.Err() != nil || restic.KindOf(err) != restic.Locked) {
		err = engine.BlameTarget(s.cfg.Target, err)
		kind := restic.KindOf(err)
		if ctx.Err() != nil {
			kind = restic.Offline // no answer
		}
		log.Printf("the backups cannot be opened yet: %v", err)
		result = kind.String()
	}
	for path, err := range closed {
		log.Printf("the share %s cannot be opened: %v", path, err)
		lock.ReportNoShare()
	}
	return lock.ReportRepository(result, s.refused())
}

// doRequests does what other copies of the program have asked this one for. mailWorks is
// whether one of them has sent a mail.
func (s *session) doRequests(e *engine.Engine) (mailWorks bool) {
	asked := s.dir.TakeRequests(folderPaths(s.cfg.Folders), slices.Sorted(maps.Keys(s.state.Folders)))
	for _, path := range asked.Backups {
		log.Printf("asked to back up %s", path)
		e.BackUpSoon(path)
	}
	for _, path := range asked.Forget {
		log.Printf("the backups of %s were deleted", path)
		e.ForgetFolder(path)
	}
	if len(asked.Unknown) > 0 {
		log.Printf("dropped requests that this copy does not know: %q", asked.Unknown)
	}
	if asked.MailWorks {
		s.state.MailError = state.MailError{} // AfterTick saves it
	}
	if asked.WithoutAccess {
		log.Print("asked to back up without Full Disk Access")
		e.GoOnWithoutAccess()
	}
	if asked.Resume || asked.ResumeAnyway {
		log.Print("asked to start the cleanup again")
		if err := e.ResumeCleanup(asked.ResumeAnyway); err != nil {
			log.Print(err)
		}
	}
	return asked.MailWorks
}

func folderPaths(folders []config.Folder) []string {
	var all []string
	for _, f := range folders {
		all = append(all, f.Path)
	}
	return all
}

// lockOrAsk is lock for a command that the copy that runs all the time can do
// instead. If there is such a copy, that is returned, and no lock.
func (c *call) lockOrAsk(command string) (lock *datadir.Lock, running *datadir.HeldError, err error) {
	lock, err = c.lock(command)
	if errors.As(err, &running) && running.Command == "run" {
		return nil, running, nil
	}
	return lock, nil, err
}

func (c *call) backup() error {
	lock, running, err := c.lockOrAsk("backup")
	if err != nil {
		return err
	}
	if lock != nil {
		defer lock.Unlock()
	}
	s, err := c.loadSetUp()
	if err != nil {
		return err
	}
	folders := s.cfg.Folders
	if len(c.args) > 0 {
		given, err := c.expandItem(c.args[0])
		if err != nil {
			return err
		}
		f, ok := findFolder(folders, given)
		if !ok {
			return fmt.Errorf("%s is not among the folders in %s", c.args[0], c.dir.Config())
		}
		folders = []config.Folder{f}
	}
	if running != nil {
		if running.Config == "" {
			return errors.New("Rootcellar is just starting. Try again in a moment")
		} else if running.Config != s.version {
			return fmt.Errorf("the copy of Rootcellar that is running uses an older configuration. %s, and try again", restart(*running))
		}
		if err := c.requestBackups(folders); err != nil {
			return err
		}
		if waitsToStart(*running) {
			c.say(`Rootcellar is running, but cannot start the backups yet. It makes this one when that is solved. "rootcellar status" tells what is wrong.`)
			return nil
		}
		c.say(`Rootcellar is already running, and has been asked to do it. It sees that within a minute. "rootcellar status" shows how it goes.`)
		if path, _ := s.turns(background{running: true, held: true, holder: *running}, time.Now()); slices.ContainsFunc(folders, func(f config.Folder) bool { return f.Path == path }) {
			c.say("\nA backup of %s is running now. It began %s, and may miss what was changed\nsince then, so this folder is backed up once more when it has ended.",
				c.folderName(path), s.state.Folders[path].LastAttempt.Local().Format(timeFormat))
		}
		return nil
	}

	repo, err := s.open()
	if err != nil {
		return err
	}
	e := s.engine(repo)
	done, failed := 0, 0
	e.Done = func(f config.Folder, result restic.BackupResult, err error) {
		done++
		if err != nil {
			failed++
			c.say("%s was NOT backed up: %v", f.Path, err)
			if advice := alert.Advice(err); advice != "" {
				c.say("  What to do: %s", advice)
			}
			return
		}
		c.say("%s was backed up: %s", f.Path, summary(result))
		if result.NoSnapshot != "" {
			c.say("  %s\n  Details:\n%s", noShadowCopy, alert.Indent(result.NoSnapshot))
		}
		for i, file := range result.Unreadable {
			if i == 10 {
				c.say("  and %d more", len(result.Unreadable)-i)
				break
			}
			c.say("  cannot read %s: %s", file.Path, file.Message)
		}
	}
	c.say("Backing up %s. The first time can take many hours.", count(len(folders), "folder"))
	err = e.BackUp(c.ctx, folders)
	e.AfterTick(c.ctx)
	if err != nil || c.ctx.Err() != nil {
		return errors.Join(err, c.ctx.Err())
	}
	left := len(folders) - done
	if left > 0 {
		c.say("%s not tried, as the same would happen.", count(left, "folder"))
	}
	if left > 0 || failed > 0 {
		c.say("\nIt is only tried again by itself while this runs:\n\n  %s", c.command("run"))
		return errDone
	}
	return nil
}

// requestBackups asks the copy that runs.
func (c *call) requestBackups(folders []config.Folder) error {
	for _, f := range folders {
		if err := c.dir.RequestBackup(f.Path); err != nil {
			return err
		}
	}
	return nil
}

// findFolder returns the folder that the user means.
func findFolder(folders []config.Folder, given string) (config.Folder, bool) {
	local := fullPath(given)
	for _, same := range []func(path string) bool{
		func(path string) bool { return paths.Same(path, local) },
		func(path string) bool { return paths.Same(paths.Resolve(path), paths.Resolve(local)) },
	} {
		for _, f := range folders {
			if same(f.Path) {
				return f, true
			}
		}
	}
	return config.Folder{}, false
}

func summary(r restic.BackupResult) string {
	text := fmt.Sprintf("%d new and %d changed files, %s added", r.FilesNew, r.FilesChanged, size(r.BytesAdded))
	if n := len(r.Unreadable); n > 0 {
		text += fmt.Sprintf(", but %s could not be read", count(n, "file"))
	}
	return text
}

func size(bytes int64) string {
	switch {
	case bytes >= 1e9:
		return fmt.Sprintf("%.1f GB", float64(bytes)/1e9)
	case bytes >= 1e6:
		return fmt.Sprintf("%.1f MB", float64(bytes)/1e6)
	}
	return fmt.Sprintf("%.1f kB", float64(bytes)/1e3)
}

func count(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return fmt.Sprintf("%d %ss", n, what)
}

func (c *call) check() error {
	lock, err := c.lock("check")
	if err != nil {
		return err
	}
	defer lock.Unlock()
	s, err := c.loadSetUp()
	if err != nil {
		return err
	}
	repo, err := s.open()
	if err != nil {
		return err
	}
	all := s.state.CleanupPaused // damage was found, which a look at some of the data may miss
	if all {
		c.say("Damage was found before, so this reads all data in the backups. It can take long, as\neverything must be fetched from the backup storage.")
	} else {
		c.say("Checking the backups. This can take a while.")
	}
	e := s.engine(repo)
	err = e.CheckNow(c.ctx, all)
	e.AfterTick(c.ctx)
	if err != nil {
		return err
	}
	if all {
		c.say("No damage was found. All data was read.")
	} else {
		c.say("No damage was found in the %d percent that was read.", engine.CheckPercent)
	}
	if s.state.CleanupPaused {
		c.say(`Cleanup is still paused. Run "rootcellar resume-cleanup" to start it again.`)
	}
	return nil
}

func (c *call) resumeCleanup() error {
	lock, running, err := c.lockOrAsk("resume-cleanup")
	if err != nil {
		return err
	}
	if lock != nil {
		defer lock.Unlock()
	}
	s, err := c.loadSetUp()
	if err != nil {
		return err
	}
	switch {
	case !s.state.CleanupPaused:
		c.say("The cleanup is not paused.")
		return nil
	case !s.state.CheckedAll.IsZero():
		c.anyway = false // there is nothing to ask about
	case !c.anyway:
		return notedError{engine.ErrNotChecked, `Run "rootcellar check", which now reads all data and can take long. When it finds no damage, run this again. "rootcellar resume-cleanup --anyway" starts the cleanup without that.`}
	default:
		c.say("No check has read all data and found it whole since damage was found. The cleanup\nremoves old backups, also if they have the last good copy of a file.\n")
		if ok, err := c.person.yes(c.ctx, "Do you want to start it anyway?"); err != nil {
			return err
		} else if !ok {
			return errors.New("nothing was changed, so the cleanup is still paused")
		}
	}
	if running != nil {
		if err := c.dir.RequestResume(c.anyway); err != nil {
			return err
		}
		c.say("Rootcellar is running, and has been asked to start the cleanup again. It sees that within a minute.")
		return nil
	}
	e := s.engine(nil) // it only changes the state
	if err := e.ResumeCleanup(c.anyway); err != nil {
		return err
	}
	e.AfterTick(c.ctx)
	c.say("The cleanup is no longer paused.")
	return nil
}

func (c *call) testMail() error {
	s, err := c.loadConfig()
	if err != nil {
		return err
	}
	cfg := s.cfg.Alert
	if cfg.MailTo == "" {
		return fmt.Errorf("no mail can be sent without alert.mail_to and alert.smtp_host in %s", c.dir.Config())
	}
	ctx, cancel := context.WithTimeout(c.ctx, mailTimeout)
	defer cancel()
	if err := sendTest(ctx, s.mailer()); err != nil {
		return fmt.Errorf("the mail was not sent: %w", err)
	}
	c.say("A test mail was sent to %s.", cfg.MailTo)
	s.mailWorks()
	return nil
}

func sendTest(ctx context.Context, mailer alert.Mailer) error {
	host := hostName()
	return mailer.Send(ctx, "Rootcellar on "+host+": test mail",
		"This is a test from Rootcellar, which backs up the computer \""+host+"\".\n\nMail works. You do not need to do anything.\n")
}

// mailWorks makes status forget why the last mail was not sent. While another copy
// runs, only that may change the state, so it is asked, if it uses the same settings.
func (s *session) mailWorks() {
	lock, running, err := s.lockOrAsk("test-mail")
	if running != nil {
		if running.Config == s.version {
			err = s.dir.RequestMailWorks()
		} else {
			s.say("Rootcellar is running with an older configuration. %s to use this one.", restart(*running))
		}
	} else if err == nil {
		defer lock.Unlock()
		var st *state.State
		// Without a state, there is nothing to forget.
		if st, err = state.Load(s.dir.State()); err == nil && st.MailError != (state.MailError{}) {
			st.MailError = state.MailError{}
			err = st.Save(s.dir.State())
		}
	}
	if err != nil {
		s.say("\"rootcellar status\" may still show an earlier problem with the mail: %v", err)
	}
}
