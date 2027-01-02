// SPDX-License-Identifier: MPL-2.0

// Package engine decides when to back up, clean up, check and try a restore, and
// does one thing at a time.
package engine

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/tn8or/rootcellar/internal/config"
	"github.com/tn8or/rootcellar/internal/restic"
	"github.com/tn8or/rootcellar/internal/state"
)

// CheckPercent is how much of the data each ordinary check reads.
const CheckPercent = 5

const (
	day = 24 * time.Hour

	forgetEvery = day
	pruneEvery  = 7 * day
	checkEvery  = 7 * day
	trialEvery  = 30 * day

	// longestPruneWait is how long unfinished backups may hold the prune back. A folder
	// that is gone for good must not fill the target.
	longestPruneWait = 30 * day

	tickEvery = time.Minute
	// longestStep is how much running time a Tick or beat may add. If more has
	// passed since the one before, the machine was asleep.
	longestStep = 2 * time.Minute
	// pollEvery is how often Run looks at the clock. Timers can stand still while
	// the machine sleeps, so a short one finds out soon after it wakes.
	pollEvery = 10 * time.Second

	maxFailingFiles = 1000 // for each folder
)

// retryAfter has the waits after the first, second and later failures in a row.
var retryAfter = []time.Duration{5 * time.Minute, 15 * time.Minute, time.Hour}

// offlineRetryAfter is the longest wait after Offline or Interrupted, as a laptop that is
// back online or awake should not wait for long.
const offlineRetryAfter = 15 * time.Minute

// longAttempt is how long a backup must have run, without sleep, before it was cut off to
// start the waits over, as the target then worked.
const longAttempt = 10 * time.Minute

// The values of Event.Problem that are not about one folder.
const (
	TargetProblem     = "target"     // no connection, no access or no room
	LocalDiskProblem  = "local-disk" // no room on this machine
	RepositoryProblem = "repository" // it is not there, or our password is wrong
	DamageProblem     = "damage"     // only ResumeCleanup solves it
	AccessProblem     = "access"     // macOS keeps us out of some folders; the rest is backed up
	StartProblem      = "start"      // not even restic can start; the engine does not report it

	FolderProblem = "folder:" // followed by the path
)

// ErrNotConfirmed means that nothing runs yet.
var ErrNotConfirmed = errors.New("the recovery code is not confirmed yet, so no backup may run")

// ErrNotChecked is why ResumeCleanup does not start the cleanup.
var ErrNotChecked = errors.New("no check has read all data and found nothing since damage was found, so the cleanup stays paused")

// Repo is what the engine needs from restic.Repo.
type Repo interface {
	Backup(ctx context.Context, folder string, excludes []string) (restic.BackupResult, error)
	Reindex(ctx context.Context) error
	Forget(ctx context.Context, keepAllDays, keepMonthly int) error
	Prune(ctx context.Context) error
	Check(ctx context.Context, readPercent int) error
	Snapshots(ctx context.Context, folder string) ([]restic.Snapshot, error)
	List(ctx context.Context, snapshotID string) ([]restic.Node, error)
	Restore(ctx context.Context, snapshotID, item, targetDir string) error
}

// Event says that something failed, each time it does, or that it works again. There
// is none when the upkeep fails for a reason of its own. That is in the state.
type Event struct {
	Problem string // the same for every event about one problem
	Kind    restic.Kind
	Folder  string // set if the problem is about one folder
	Text    string
	Solved  bool // Kind and Text are not set
}

// Engine runs everything for one machine. All fields but AfterTick, KeepAwake, OnBattery,
// Access, Done and Remember must be set. Only one of its methods may run at a time, but AfterTick
// and Done may call BackUpSoon, ForgetFolder, ResumeCleanup and GoOnWithoutAccess.
type Engine struct {
	Cfg       *config.Config
	State     *state.State
	StatePath string
	Repo      Repo
	Now       func() time.Time
	Report    func(Event) // may change State.Problems, which is saved afterwards

	// AfterTick is called after each Tick in Run, and every minute while restic
	// works. It must save the state itself if it changes it.
	AfterTick func(ctx context.Context)

	// KeepAwake, if set, is told whether the computer should stay awake: every minute
	// while restic works, and for a while after a backup was cut off.
	KeepAwake func(want bool)

	// OnBattery, if set, tells whether the computer runs on its battery. Then Run starts
	// nothing by itself, and stops what it has started. What a person has asked for is done.
	OnBattery func() bool

	// Access, if set, tells whether macOS keeps this program out of a folder that is to be
	// backed up, and which. It is asked when Run starts and before each backup. Until the first
	// backup, Run starts nothing by itself while the answer is yes; see AwaitsAccess.
	Access func() (path string, refused bool)

	// Done is called after each backup, unless ctx ended it.
	Done func(f config.Folder, result restic.BackupResult, err error)

	// Remember, if set, is called just before Done, also with when the backup began and ended.
	Remember func(f config.Folder, began, ended time.Time, result restic.BackupResult, err error)

	counted  time.Time       // when running time was last added
	reported map[string]bool // open problems with an event in this pass
	again    map[string]bool // folders that a person asked to back up while their backup ran
	hurry    bool            // whether Run should not wait for its next Tick
	starting bool            // whether the next pass is to look at the access, as the first one of Run
	held     bool            // whether the prune is due but held back, as holdPrune found
}

// now returns the wall-clock time. The monotonic clock can stop while the machine
// sleeps, and Round removes it.
func (e *Engine) now() time.Time { return e.Now().Round(0) }

// passed tells whether d has passed since t. A time in the future is from before
// the clock was set back, and must not block anything.
func passed(d time.Duration, t, now time.Time) bool {
	return t.IsZero() || t.After(now) || now.Sub(t) >= d
}

// waiting tells whether it is too early to try again after a failure.
func waiting(f state.Failures, lastAttempt, now time.Time) bool {
	return !passed(waitAfter(f), lastAttempt, now)
}

// waitAfter returns how long to wait after the last attempt.
func waitAfter(f state.Failures) time.Duration {
	if f.Offline > 0 {
		return min(nextWait(f.Offline), offlineRetryAfter)
	} else if f.Count > 0 {
		return nextWait(f.Count)
	}
	return 0
}

// NextBackup returns when the folder is due if nobody asks for it before. It is not after
// now if it is due already.
func NextBackup(f config.Folder, s state.FolderState, now time.Time) time.Time {
	// A person may have asked for one before the interval had passed. If that
	// failed, it is due as soon as the wait after a failure is over.
	last, wait := s.LastSuccess, f.Every
	if s.Failures.Count+s.Failures.Offline > 0 {
		last, wait = s.LastAttempt, waitAfter(s.Failures)
	}
	if passed(wait, last, now) {
		return now
	}
	return last.Add(wait)
}

func nextWait(failures int) time.Duration {
	return retryAfter[min(failures, len(retryAfter))-1]
}

// Due returns the folders to back up now, longest overdue first. One that failed
// recently is left out until it is time to try again.
func (e *Engine) Due(now time.Time) []config.Folder {
	now = now.Round(0)
	since := map[string]time.Time{} // when each folder became due; zero if never backed up
	var due []config.Folder
	for _, f := range e.Cfg.Folders {
		s := e.State.Folders[f.Path]
		if !s.Asked && NextBackup(f, s, now).After(now) {
			continue
		}
		if !s.LastSuccess.IsZero() && !s.LastSuccess.After(now) {
			since[f.Path] = s.LastSuccess.Add(f.Every)
		}
		due = append(due, f)
	}
	slices.SortStableFunc(due, func(a, b config.Folder) int { return since[a.Path].Compare(since[b.Path]) })
	return due
}

// Run does a Tick at once and then every minute, until ctx ends.
func (e *Engine) Run(ctx context.Context) error {
	defer e.keepAwake(false)
	e.starting = true
	for ctx.Err() == nil {
		started := e.now()
		e.hurry = false
		if err := e.Tick(ctx); errors.Is(err, ErrNotConfirmed) {
			return err
		} else if err != nil {
			log.Print(err)
		}
		if e.AfterTick != nil {
			e.AfterTick(ctx)
		}
		e.keepAwake(e.soonAgain())
		for {
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(pollEvery):
			}
			if e.hurry || passed(tickEvery, started, e.now()) {
				break
			}
		}
	}
	return nil
}

func (e *Engine) keepAwake(want bool) {
	if e.KeepAwake != nil {
		e.KeepAwake(want)
	}
}

// soonAgain tells whether a backup that was cut off is about to be tried again. A computer
// that nobody uses could go to sleep before that. It gives up after a few attempts, which
// is about half an hour, as the target may be gone for long.
func (e *Engine) soonAgain() bool {
	return slices.ContainsFunc(e.Cfg.Folders, func(f config.Folder) bool {
		n := e.State.Folders[f.Path].Failures.Offline
		return n > 0 && n <= len(retryAfter)
	})
}

// Tick does one pass: the backups that are due, then cleanup and check, then a
// trial restore. What fails goes to Report; the error is about the state, which
// could not be saved, or ErrNotConfirmed. It is nil if ctx ends.
func (e *Engine) Tick(ctx context.Context) error {
	p, err := e.newPass()
	if err != nil {
		return err
	}
	p.byItself = true
	p.run(ctx)
	return p.saveErr
}

// BackUp backs up the folders at once, due or not. Done gets the results. A failure
// that all folders share ends it, so Done may not be called for the last ones. The
// error is as from Tick.
func (e *Engine) BackUp(ctx context.Context, folders []config.Folder) error {
	p, err := e.newPass()
	if err != nil {
		return err
	}
	defer e.keepAwake(false)
	for _, f := range folders {
		if !p.backup(ctx, f) {
			break
		}
	}
	return p.saveErr
}

// BackUpSoon makes the folder with this path due at the next Tick, which Run then
// does without waiting for a minute to pass. It is saved, so a stop before the backup has
// ended does not undo it.
func (e *Engine) BackUpSoon(path string) {
	if e.again == nil {
		e.again = map[string]bool{}
	}
	e.again[path], e.hurry = true, true
	if e.State.Folders == nil {
		e.State.Folders = map[string]state.FolderState{}
	}
	s := e.State.Folders[path]
	s.Asked, s.ByPerson = true, true
	e.State.Folders[path] = s
	if e.State.NoFullAccess && AwaitsAccess(e.State) { // what a person asks for does not wait
		e.GoOnWithoutAccess()
	}
	if err := e.State.Save(e.StatePath); err != nil {
		log.Printf("the state was not saved: %v", err) // the next save may work
	}
}

// ForgetFolder is for when all backups of the folder with this path were deleted. If it is backed
// up again, that is as for a new one, and not first when the time since the last backup is up.
func (e *Engine) ForgetFolder(path string) {
	old := e.State.Folders[path]
	delete(e.State.Folders, path)
	if slices.ContainsFunc(e.Cfg.Folders, func(f config.Folder) bool { return f.Path == path }) {
		now := state.FolderState{LastAttempt: old.LastAttempt, NoSuccessSince: e.now(), Asked: old.Asked, ByPerson: old.ByPerson, NoPower: old.NoPower, Failures: old.Failures}
		if e.State.BackingUp == path { // a later time would say that it has ended
			now.NoSuccessSince = old.NoSuccessSince
		}
		e.State.Folders[path] = now
		e.hurry = true
	}
	if err := e.State.Save(e.StatePath); err != nil {
		log.Printf("the state was not saved: %v", err) // the next save may work
	}
}

// CheckNow checks the repository at once, as Tick does now and then, or reads all data.
// The error is that of the check, or as from Tick.
func (e *Engine) CheckNow(ctx context.Context, all bool) error {
	p, err := e.newPass()
	if err != nil {
		return err
	}
	defer e.keepAwake(false)
	for _, m := range p.maintenance() {
		if m.Name != CheckJob {
			continue
		}
		if all {
			repo := p.Repo
			m.run = func(ctx context.Context) error { return repo.Check(ctx, 100) }
		}
		if err = p.perform(ctx, m); err == nil && all {
			p.State.CheckedAll = p.now()
			p.save()
		}
	}
	return errors.Join(err, p.saveErr)
}

// ResumeCleanup lets the cleanup run again after damage, and reports that problem
// as solved. Without anyway, a check must have read all data and found nothing since the
// damage was found, or the error is ErrNotChecked. Others are about the state, which could
// not be saved.
func (e *Engine) ResumeCleanup(anyway bool) error {
	if e.State.CleanupPaused && e.State.CheckedAll.IsZero() && !anyway {
		return ErrNotChecked
	}
	p := &pass{Engine: e}
	p.State.CleanupPaused = false
	// The upkeep that had to wait, or found the damage, gets its full time again.
	for _, u := range UpkeepOf(p.State) {
		u.State.NoSuccessSince = p.now()
	}
	p.save()
	p.reportSolved()
	return p.saveErr
}

// AwaitsAccess tells whether the first backup waits if macOS keeps files from us. Without Full
// Disk Access, macOS asks the person about one folder after the other as they are read, while
// they try to turn it on. A computer where a backup has begun before goes on, as does one where
// a person has said so.
func AwaitsAccess(s *state.State) bool {
	if s.WithoutAccess {
		return false
	}
	for _, f := range s.Folders {
		if !f.LastAttempt.IsZero() || !f.LastSuccess.IsZero() {
			return false
		}
	}
	return true
}

// GoOnWithoutAccess is for when a person has said that the backups are not to wait for the access.
func (e *Engine) GoOnWithoutAccess() {
	e.State.WithoutAccess, e.hurry = true, true
	e.starting = true // so that the next pass reports the access anew, as nothing waits for it now
	if err := e.State.Save(e.StatePath); err != nil {
		log.Printf("the state was not saved: %v", err) // the next save may work
	}
}

// newPass begins a pass, if the recovery code is confirmed.
func (e *Engine) newPass() (*pass, error) {
	if !e.State.RecoveryConfirmed {
		return nil, ErrNotConfirmed
	}
	e.reported = map[string]bool{}
	p := &pass{Engine: e}
	p.lookAtPower()
	p.countRunning()
	p.countFrom(p.now())
	p.holdPrune(p.now())
	if e.starting {
		e.starting = false
		p.lookAtAccess()
	}
	p.save()
	p.reportSolved() // what was not reported before a restart, or is about a removed folder
	return p, nil
}

// pass is one Tick, or something else that is done at once.
type pass struct {
	*Engine
	byItself bool  // nobody asks for it now, as in a Tick
	saveErr  error // the first one
}

// errNoPower is why work ended that only runs on mains power.
var errNoPower = errors.New("the computer runs on its battery")

// longestOnBattery is how many looks in a row, a minute apart, must find the computer on its
// battery before work is stopped. A cable can be moved in less time.
const longestOnBattery = 2

// mustWait tells whether work has to wait for mains power. folder is the one that is backed up,
// or "" for upkeep.
func (p *pass) mustWait(folder string) bool {
	return p.byItself && p.State.Unplugged && !p.State.Folders[folder].ByPerson
}

func (e *Engine) lookAtPower() { e.State.Unplugged = e.OnBattery != nil && e.OnBattery() }

func (p *pass) run(ctx context.Context) {
	if AwaitsAccess(p.State) {
		p.lookAtAccess()
		p.save()
	}
	for _, f := range p.Due(p.now()) {
		if p.State.NoFullAccess && AwaitsAccess(p.State) {
			break
		}
		if !p.mustWait(f.Path) && !p.backup(ctx, f) {
			return
		}
	}
	p.lookAtPower() // the backups may have taken hours
	if p.mustWait("") {
		p.save()
		return
	}
	for _, m := range p.maintenance() {
		if !p.maintain(ctx, m) {
			return
		}
	}
}

// stopped tells whether to end without a trace because ctx has ended. Damage that
// was found just before is too important for that.
func stopped(ctx context.Context, err error) bool {
	return err != nil && ctx.Err() != nil && restic.KindOf(err) != restic.Damaged
}

// countRunning adds the time since the last call to the running time.
func (e *Engine) countRunning() {
	now := e.now()
	if step := now.Sub(e.counted); !e.counted.IsZero() && step > 0 {
		e.State.Running += min(step, longestStep)
	}
	e.counted = now
}

// countFrom notes when what has never succeeded could first have run. A time from
// before the clock was set back is replaced.
func (p *pass) countFrom(now time.Time) {
	valid := func(t time.Time) bool { return !t.IsZero() && !t.After(now) }
	if p.State.Folders == nil {
		p.State.Folders = map[string]state.FolderState{}
	}
	for _, f := range p.Cfg.Folders {
		if s := p.State.Folders[f.Path]; !valid(s.NoSuccessSince) && !valid(s.LastSuccess) {
			s.NoSuccessSince = now
			p.State.Folders[f.Path] = s
		}
	}
	if !p.hasBackup() {
		return
	}
	for _, u := range UpkeepOf(p.State) {
		if !valid(u.State.NoSuccessSince) && !valid(u.State.LastSuccess) {
			u.State.NoSuccessSince = now
		}
	}
	if !valid(p.State.PruneWaitFrom) {
		p.State.PruneWaitFrom = now
		if valid(p.State.LastPrune) { // in a state from before there was a wait
			p.State.PruneWaitFrom = p.State.LastPrune
		}
	}
}

// pruneMustWait tells whether unfinished backups hold the prune back. What they have
// stored is in no snapshot, so a prune would remove it, and a large first backup on a
// laptop might never get to its end. It must not be called while a backup runs, as
// that looks unfinished too.
func (e *Engine) pruneMustWait(now time.Time) bool {
	from := e.State.PruneWaitFrom // zero before the first success, and in an older state
	if e.targetFull() || !from.IsZero() && passed(longestPruneWait, from, now) {
		return false
	}
	return slices.ContainsFunc(e.Cfg.Folders, func(f config.Folder) bool {
		s := e.State.Folders[f.Path]
		// The end of a success is both the last attempt and NoSuccessSince.
		ended := s.LastAttempt.Equal(s.NoSuccessSince) || s.LastAttempt.Equal(s.LastSuccess)
		return s.LastSuccess.IsZero() || !ended
	})
}

// holdPrune notes whether the prune is due but must wait. The wait is on purpose, so
// the prune gets its full time again before it is overdue.
func (e *Engine) holdPrune(now time.Time) {
	e.held = passed(pruneEvery, e.State.LastPrune, now) && e.pruneMustWait(now)
	e.countHeld(now)
}

func (e *Engine) countHeld(now time.Time) {
	if e.held && !e.State.Prune.NoSuccessSince.IsZero() {
		e.State.Prune.NoSuccessSince = now
	}
}

// wait runs restic in a goroutine and returns its error. Meanwhile it saves the
// running time and calls AfterTick every minute, so that a backup that takes days
// holds nothing up. run must not use the Engine or its State, which stay with the
// goroutine that called Tick.
//
// It stops run when that has to wait for mains power, as mustWait tells for folder, and then
// returns errNoPower.
func (p *pass) wait(ctx context.Context, folder string, run func(context.Context) error) error {
	done := make(chan error, 1)
	target := p.Cfg.Target
	p.keepAwake(true)
	inner, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	go func() { done <- BlameTarget(target, run(inner)) }()
	onBattery := 0
	for {
		select {
		case err := <-done:
			if stopped(inner, err) && ctx.Err() == nil {
				return errNoPower
			}
			return err
		case <-time.After(tickEvery):
		}
		p.lookAtPower()
		if p.mustWait(folder) {
			onBattery++
		} else {
			onBattery = 0
		}
		if onBattery == longestOnBattery {
			stop(errNoPower)
		}
		p.keepAwake(true)
		p.countRunning()
		p.countHeld(p.now())
		p.save()
		if p.AfterTick != nil && ctx.Err() == nil {
			p.AfterTick(ctx)
		}
	}
}

// BlameTarget returns err as Offline if the target is a folder that is not there
// now, such as a disk that was unplugged or a share on another network. restic may
// call that damage. Data that was read before and was wrong still is.
//
// If only the backups are gone, and not the disk, err becomes NoRepository. An empty
// target counts as Offline, as a disk may be connected there when it is on. A folder that
// we are not allowed to open gives TargetRefused.
func BlameTarget(target config.Target, err error) error {
	if err == nil || !target.IsLocal() || target.Path == "" {
		return err
	}
	if e := (*restic.Error)(nil); errors.As(err, &e) && e.WrongData {
		return err
	}
	kind, what := restic.Offline, ""
	entries, gone := os.ReadDir(target.Path)
	switch {
	case gone == nil && len(entries) > 0:
		return err
	case gone == nil:
		what = fmt.Sprintf("the target %s is empty, as when its disk is not connected", target.Path)
	case isMissing(target.Path) && diskIsThere(filepath.Dir(target.Path)):
		kind, what = restic.NoRepository, fmt.Sprintf("the target %s is gone, but the rest of its disk is there", target.Path)
	case errors.Is(gone, fs.ErrPermission):
		kind, what = restic.TargetRefused, fmt.Sprintf("the system refuses access to the target: %v", gone)
	default:
		what = fmt.Sprintf("the target cannot be read: %v", gone)
	}
	return &restic.Error{Kind: kind, ExitCode: -1, Message: fmt.Sprintf("%s; %v", what, err)}
}

// isMissing tells whether there is nothing at path. The error from reading a folder does
// not tell that: it is the same for a link to a disk that is not connected and, on
// Windows, for a file.
func isMissing(path string) bool {
	_, err := os.Lstat(path)
	return errors.Is(err, fs.ErrNotExist)
}

// diskIsThere tells whether parent, the folder that a missing target was in, shows that
// its disk is connected. An empty one may be where a disk is connected.
func diskIsThere(parent string) bool {
	entries, err := os.ReadDir(parent)
	return err == nil && len(entries) > 0 && !holdsDisks(parent)
}

var diskFolders = regexp.MustCompile(`^/(Volumes|mnt|net|(run/)?media(/[^/]+)?)$`)

// holdsDisks tells whether the system shows each connected disk as a folder in this one,
// so that a missing folder in it may be a disk that is not connected.
func holdsDisks(folder string) bool { return diskFolders.MatchString(filepath.ToSlash(folder)) }

// backup backs up one folder. It returns false to end the pass.
func (p *pass) backup(ctx context.Context, f config.Folder) bool {
	if ctx.Err() != nil {
		return false
	}
	delete(p.again, f.Path)
	p.lookAtAccess()
	job := FolderProblem + f.Path
	started := p.now()
	s := p.State.Folders[f.Path]
	s.LastAttempt, s.NoPower = started, false
	p.State.Folders[f.Path] = s
	p.State.BackingUp = f.Path
	notIndexed := p.State.NotIndexed
	p.State.NotIndexed = true // if the computer is turned off before this has ended
	p.save()

	var result restic.BackupResult
	began := false // the backup itself
	p.countRunning()
	running := p.State.Running
	repo, excludes := p.Repo, p.Cfg.ExcludesFor(f)
	err := p.wait(ctx, f.Path, func(ctx context.Context) (err error) {
		if notIndexed {
			err = repo.Reindex(ctx)
			switch kind := restic.KindOf(err); {
			case kind == restic.Damaged:
				notIndexed = false // it did what it could
				return err
			case err == nil:
				notIndexed = false
			case kind == restic.Offline || ctx.Err() != nil:
				return err
			}
			// Any other failure only means that more is sent again.
		}
		began = true
		result, err = repo.Backup(ctx, f.Path, excludes)
		return err
	})
	p.State.BackingUp = ""
	p.countRunning()
	if stopped(ctx, err) {
		return false
	}
	if errors.Is(err, errNoPower) { // which is no failure, so it goes on as soon as there is power
		s = p.State.Folders[f.Path]
		s.NoPower = true
		p.State.Folders[f.Path] = s
		p.save()
		return true
	}
	s = p.State.Folders[f.Path]
	s.LastAttempt = p.now()
	s.Asked = p.again[f.Path] || result.More // after a failure, it is tried again anyway
	if err == nil || !began || sentNothing(restic.KindOf(err)) {
		p.State.NotIndexed = notIndexed
	}
	if err != nil {
		if began && cutOff(restic.KindOf(err)) && p.State.Running-running >= longAttempt {
			s.Failures.Count, s.Failures.Offline = 0, 0
		}
		p.failed(&s.Failures, job, err)
	} else {
		// What changed after the start may be missing. If the machine slept for
		// days in the middle, the next backup is due at once.
		s.LastSuccess, s.NoSuccessSince = started, s.LastAttempt
		s.FailingFiles = failingFiles(s.FailingFiles, result.Unreadable, s.LastAttempt)
		s.Unreadable = len(result.Unreadable)
		s.NoSnapshot, s.Shadowed = result.NoSnapshot, result.Shadowed
		s.Failures = state.Failures{}
		s.ByPerson = s.ByPerson && s.Asked
		p.succeeded(job)
		if p.State.PruneWaitFrom.IsZero() && p.State.LastPrune.IsZero() {
			p.State.PruneWaitFrom = s.LastAttempt // this is the first success
		}
	}
	p.State.Folders[f.Path] = s
	p.holdPrune(p.now())
	p.save()
	p.reportSolved()
	if p.Remember != nil {
		p.Remember(f, started, s.LastAttempt, result, err)
	}
	if p.Done != nil {
		p.Done(f, result, err)
	}
	return !concernsAll(restic.KindOf(err))
}

// cutOff tells whether the connection or the computer's sleep ended the work, and not
// something that is wrong. restic stops itself when the computer has slept for long.
func cutOff(kind restic.Kind) bool { return kind == restic.Offline || kind == restic.Interrupted }

// sentNothing tells whether a backup that failed like this has left no data on the
// target that is not in an index.
func sentNothing(kind restic.Kind) bool {
	switch kind {
	case restic.SourceMissing, restic.SourceUnreadable, restic.SourceExcluded, restic.PhotosRefused, restic.PhotosIncomplete:
		return true
	}
	return false
}

// concernsAll tells whether every other folder would fail in the same way.
func concernsAll(kind restic.Kind) bool {
	switch kind {
	case restic.Offline, restic.AuthRejected, restic.HostKeyChanged, restic.TargetFull,
		restic.WrongPassword, restic.NoRepository, restic.LocalDiskFull, restic.TargetRefused, restic.CannotStart,
		restic.KeyRejected, restic.NoBucket, restic.LocksKept:
		return true
	}
	return false
}

// failingFiles returns when each unreadable file first failed, given the same for
// the backup before. Files that have failed for longest are kept if there are
// too many.
func failingFiles(before map[string]time.Time, unreadable []restic.FileError, now time.Time) map[string]time.Time {
	if len(unreadable) == 0 {
		return nil
	}
	files := map[string]time.Time{}
	for _, f := range unreadable {
		if since, ok := before[f.Path]; ok {
			if since.After(now) { // the clock was set back
				since = now
			}
			files[f.Path] = since
		}
	}
	for _, f := range unreadable {
		if len(files) >= maxFailingFiles {
			break
		}
		if _, ok := files[f.Path]; !ok {
			files[f.Path] = now
		}
	}
	return files
}

// repositoryOpened solves the problem that the repository is gone or cannot be opened,
// whichever job saw it.
func (p *pass) repositoryOpened() {
	for path, f := range p.State.Folders {
		f.Failures.Problems = without(f.Failures.Problems, RepositoryProblem)
		p.State.Folders[path] = f
	}
	for _, u := range UpkeepOf(p.State) {
		u.State.Failures.Problems = without(u.State.Failures.Problems, RepositoryProblem)
	}
}

// succeeded solves what a success of any job does. Only the job itself shows that
// there is room for it on the target.
func (p *pass) succeeded(job string) {
	p.repositoryOpened()
	p.State.TargetDown, p.State.LocalDiskFull = false, false
	p.State.TargetFull = without(p.State.TargetFull, job)
	p.State.TargetKeeps = without(p.State.TargetKeeps, job)
}

// The names of what is done for the repository now and then.
const (
	ForgetJob = "forget"
	PruneJob  = "prune"
	CheckJob  = "check"
	TrialJob  = "trial"
)

// Upkeep is something that is done for the repository now and then.
type Upkeep struct {
	Name  string
	Every time.Duration
	State *state.Operation
}

// UpkeepOf returns all upkeep, in order.
func UpkeepOf(s *state.State) []Upkeep {
	return []Upkeep{
		{ForgetJob, forgetEvery, &s.Forget},
		{PruneJob, pruneEvery, &s.Prune},
		{CheckJob, checkEvery, &s.Check},
		{TrialJob, trialEvery, &s.Trial},
	}
}

// maintenance is how upkeep is done.
type maintenance struct {
	Upkeep
	due   func(now time.Time) bool
	run   func(ctx context.Context) error
	last  *time.Time // when it was last completed
	looks bool       // for damage, so finding it completes the job
}

// maintenance returns everything but the backups, in order. What run needs is read
// here, as it must not use the Engine.
func (p *pass) maintenance() []maintenance {
	s, repo, keep := p.State, p.Repo, p.Cfg.Retention
	all := UpkeepOf(s)
	return []maintenance{{
		Upkeep: all[0], last: &s.LastForget,
		due: func(now time.Time) bool { return !s.CleanupPaused && passed(forgetEvery, s.LastForget, now) },
		run: func(ctx context.Context) error { return repo.Forget(ctx, keep.KeepAllDays, keep.KeepMonthly) },
	}, {
		Upkeep: all[1], last: &s.LastPrune,
		due: func(now time.Time) bool {
			return !s.CleanupPaused && passed(pruneEvery, s.LastPrune, now) && !p.pruneMustWait(now)
		},
		run: repo.Prune,
	}, {
		Upkeep: all[2], last: &s.LastCheck, looks: true,
		due: func(now time.Time) bool {
			pruned := s.LastPrune.After(s.LastCheck) && !s.LastPrune.After(now)
			return pruned || passed(checkEvery, s.LastCheck, now)
		},
		run: func(ctx context.Context) error { return repo.Check(ctx, CheckPercent) },
	}, {
		Upkeep: all[3], last: &s.LastTrial, looks: true,
		due: func(now time.Time) bool { return passed(trialEvery, s.LastTrial, now) },
		run: func(ctx context.Context) error { return Trial(ctx, repo, rand.IntN, "") },
	}}
}

// maintain runs m if it is due and there is a backup. It returns false to end the
// pass. That goes for every failure: the next pass goes on with the others.
func (p *pass) maintain(ctx context.Context, m maintenance) bool {
	now := p.now()
	if !m.due(now) || waiting(m.State.Failures, m.State.LastAttempt, now) || !p.hasBackup() {
		return true
	}
	return ctx.Err() == nil && p.perform(ctx, m) == nil
}

// perform runs m and records the result, unless ctx ends it.
func (p *pass) perform(ctx context.Context, m maintenance) error {
	m.State.LastAttempt = p.now()
	p.save()
	err := p.wait(ctx, "", m.run)
	if stopped(ctx, err) || errors.Is(err, errNoPower) {
		return err
	}
	// The owner of the storage has chosen that nothing is deleted, so this is as it should be.
	kept := (m.Name == ForgetJob || m.Name == PruneJob) && restic.KindOf(err) == restic.KeptByTarget
	if kept {
		err = nil
	}
	now := p.now()
	m.State.LastAttempt = now
	if err == nil || m.looks && restic.KindOf(err) == restic.Damaged {
		*m.last = now
	}
	if err == nil && m.Name == PruneJob {
		p.State.PruneWaitFrom = now
	}
	if err != nil {
		p.failed(&m.State.Failures, m.Name, err)
	} else {
		m.State.NoSuccessSince = now
		m.State.Failures = state.Failures{}
		p.succeeded(m.Name)
		if kept {
			p.State.TargetKeeps = with(p.State.TargetKeeps, m.Name)
		} else {
			m.State.LastSuccess = now
		}
	}
	p.save()
	p.reportSolved()
	return err
}

// hasBackup tells whether a backup has ever succeeded.
func (p *pass) hasBackup() bool {
	for _, f := range p.State.Folders {
		if !f.LastSuccess.IsZero() {
			return true
		}
	}
	return false
}

// ProblemOf returns the problem that a failure of this kind is, whatever failed, or "".
func ProblemOf(kind restic.Kind) string {
	switch kind {
	case restic.Offline, restic.AuthRejected, restic.HostKeyChanged, restic.TargetRefused, restic.CannotStart, restic.TargetFull,
		restic.KeyRejected, restic.NoBucket, restic.LocksKept:
		return TargetProblem
	case restic.LocalDiskFull:
		return LocalDiskProblem
	case restic.Damaged:
		return DamageProblem
	case restic.WrongPassword, restic.NoRepository:
		return RepositoryProblem
	}
	return ""
}

// ProblemNamed is ProblemOf for the name of a kind. What no problem is for is TargetProblem.
func ProblemNamed(kind string) string {
	for _, k := range restic.Kinds() {
		if problem := ProblemOf(k); problem != "" && k.String() == kind {
			return problem
		}
	}
	return TargetProblem
}

// failed records a failure of job, which is the problem of a folder or the name of
// upkeep, and reports it if it has a problem.
func (p *pass) failed(f *state.Failures, job string, err error) {
	kind := restic.KindOf(err)
	if cutOff(kind) {
		f.Offline++
	} else {
		f.Count, f.Offline = f.Count+1, 0
	}
	switch kind {
	case restic.Locked, restic.TargetFull, restic.SourceExcluded: // restic got that far
		p.repositoryOpened()
		f.Problems = without(f.Problems, RepositoryProblem) // f may be a copy
	}
	problem := ProblemOf(kind)
	switch kind {
	case restic.Offline, restic.AuthRejected, restic.HostKeyChanged, restic.TargetRefused, restic.CannotStart,
		restic.KeyRejected, restic.NoBucket, restic.LocksKept:
		p.State.TargetDown = true
	case restic.TargetFull:
		p.State.TargetFull = with(p.State.TargetFull, job)
	case restic.LocalDiskFull:
		p.State.LocalDiskFull = true
	case restic.Damaged:
		p.State.CleanupPaused, p.State.CheckedAll = true, time.Time{}
	case restic.WrongPassword, restic.NoRepository:
		f.Problems = with(f.Problems, problem)
	default:
		if folderOf(job) != "" {
			problem = job
			f.Problems = with(f.Problems, problem)
		}
	}
	f.Newest, f.Kind, f.Text, f.At = problem, kind.String(), err.Error(), p.now()
	if problem == "" {
		return
	}
	p.report(problem, kind, err.Error())
}

// report reports a problem that is open, once in a pass.
func (p *pass) report(problem string, kind restic.Kind, text string) {
	p.State.Reported = with(p.State.Reported, problem)
	if !p.reported[problem] {
		p.reported[problem] = true
		p.Report(Event{Problem: problem, Kind: kind, Folder: folderOf(problem), Text: text})
	}
}

// lookAtAccess reports whether macOS keeps this program out of some folders. What another
// copy found does not count, as it may have been started in a way that gives it more or
// less access.
func (p *pass) lookAtAccess() {
	if p.Access == nil {
		return
	}
	path, refused := p.Access()
	p.State.NoFullAccess = refused
	if refused {
		kind := restic.NoFullAccess
		if AwaitsAccess(p.State) {
			kind = restic.WaitsForAccess
		}
		p.report(AccessProblem, kind, "macOS refused to open "+path)
	}
	p.reportSolved()
}

// with returns list with s, once.
func with(list []string, s string) []string {
	if slices.Contains(list, s) {
		return list
	}
	return append(list, s)
}

// without returns a copy of list without s, or nil if nothing is left.
func without(list []string, s string) []string {
	var left []string
	for _, other := range list {
		if other != s {
			left = append(left, other)
		}
	}
	return left
}

// folderOf returns the folder that a problem is about, or "".
func folderOf(problem string) string {
	path, _ := strings.CutPrefix(problem, FolderProblem)
	if path == problem {
		return ""
	}
	return path
}

// targetFull tells whether the target was full for something that has not succeeded
// since. A folder that is no longer backed up will never succeed again.
func (e *Engine) targetFull() bool {
	return slices.ContainsFunc(e.State.TargetFull, func(job string) bool {
		path := folderOf(job)
		return path == "" || slices.ContainsFunc(e.Cfg.Folders, func(f config.Folder) bool { return f.Path == path })
	})
}

// open returns the problems that are not solved.
func (p *pass) open() []string {
	var open []string
	for _, f := range p.Cfg.Folders {
		open = append(open, p.State.Folders[f.Path].Failures.Problems...)
	}
	for _, u := range UpkeepOf(p.State) {
		open = append(open, u.State.Failures.Problems...)
	}
	if p.State.TargetDown || p.targetFull() {
		open = append(open, TargetProblem)
	}
	if p.State.LocalDiskFull {
		open = append(open, LocalDiskProblem)
	}
	if p.State.NoFullAccess {
		open = append(open, AccessProblem)
	}
	// The next check or trial looks at other data, so only the user can tell.
	if p.State.CleanupPaused {
		open = append(open, DamageProblem)
	}
	return open
}

// reportSolved reports the problems that are no longer open. It is called after each
// operation, as mail is also sent during the next one, which can take days. They are in the
// state until then, so that none is forgotten if the machine stops in between.
func (p *pass) reportSolved() {
	open := p.open()
	var left, solved []string
	for _, problem := range p.State.Reported {
		if slices.Contains(open, problem) {
			left = append(left, problem)
		} else {
			solved = append(solved, problem)
		}
	}
	if len(solved) == 0 {
		return
	}
	p.State.Reported = left
	for _, problem := range solved {
		delete(p.reported, problem) // it is a new one if it comes back
		p.Report(Event{Problem: problem, Folder: folderOf(problem), Solved: true})
	}
	p.save()
}

// save saves the state. A failure does not stop the pass, and the next one saves
// again.
func (p *pass) save() {
	err := p.State.Save(p.StatePath)
	if err != nil && p.saveErr == nil {
		p.saveErr = fmt.Errorf("the state was not saved: %w", err)
	}
}
