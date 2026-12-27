// SPDX-License-Identifier: MPL-2.0

// Package engine decides when to back up, clean up, check and try a restore, and
// does one thing at a time.
package engine

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math/rand/v2"
	"slices"
	"strings"
	"time"

	"github.com/tn8or/rootcellar/internal/config"
	"github.com/tn8or/rootcellar/internal/restic"
	"github.com/tn8or/rootcellar/internal/state"
)

const (
	day = 24 * time.Hour

	forgetEvery = day
	pruneEvery  = 7 * day
	checkEvery  = 7 * day
	trialEvery  = 30 * day

	checkPercent = 5 // of the data, in each check

	tickEvery = time.Minute
	// pollEvery is how often Run looks at the clock. Timers can stand still while
	// the machine sleeps, so a short one finds out soon after it wakes.
	pollEvery = 10 * time.Second

	maxFailingFiles = 1000 // for each folder
)

// retryAfter has the waits after the first, second and later failures in a row.
var retryAfter = []time.Duration{5 * time.Minute, 15 * time.Minute, time.Hour}

// offlineRetryAfter is the longest wait after Offline, as a laptop that is back
// online should not wait for long.
const offlineRetryAfter = 15 * time.Minute

// The values of Event.Problem that are not about one folder.
const (
	RepositoryProblem = "repository"
	TrialProblem      = "trial"

	folderProblem = "folder:" // followed by the path
)

// ErrNotConfirmed means that nothing runs yet.
var ErrNotConfirmed = errors.New("the recovery code is not confirmed yet, so no backup may run")

// Repo is what the engine needs from restic.Repo.
type Repo interface {
	Backup(ctx context.Context, folder string, excludes []string) (restic.BackupResult, error)
	Forget(ctx context.Context, keepAllDays, keepMonthly int) error
	Prune(ctx context.Context) error
	Check(ctx context.Context, readPercent int) error
	Snapshots(ctx context.Context, folder string) ([]restic.Snapshot, error)
	List(ctx context.Context, snapshotID string) ([]restic.Node, error)
	Restore(ctx context.Context, snapshotID, item, targetDir string) error
}

// Event says that something failed, each time it does, or that it works again.
type Event struct {
	Problem string      // the same for every event about one problem
	Kind    restic.Kind // a trial that shows damage has Damaged; other kinds mean that it could not run
	Folder  string      // set if the problem is about one folder
	Text    string
	Solved  bool // Kind and Text are not set
}

// Engine runs everything for one machine. All fields must be set. Only one of
// its methods may run at a time.
type Engine struct {
	Cfg       *config.Config
	State     *state.State
	StatePath string
	Repo      Repo
	Now       func() time.Time
	Report    func(Event) // may change State.Problems, which is saved afterwards

	unsaved bool // the last save failed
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
	if f.Count == 0 {
		return false
	}
	wait := retryAfter[min(f.Count, len(retryAfter))-1]
	if f.Offline {
		wait = min(wait, offlineRetryAfter)
	}
	return !passed(wait, lastAttempt, now)
}

// Due returns the folders to back up now, longest overdue first. One that failed
// recently is left out until it is time to try again.
func (e *Engine) Due(now time.Time) []config.Folder {
	now = now.Round(0)
	since := map[string]time.Time{} // when each folder became due; zero if never backed up
	var due []config.Folder
	for _, f := range e.Cfg.Folders {
		s := e.State.Folders[f.Path]
		if !passed(f.Every, s.LastSuccess, now) || waiting(s.Failures, s.LastAttempt, now) {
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
	for ctx.Err() == nil {
		started := e.now()
		if err := e.Tick(ctx); errors.Is(err, ErrNotConfirmed) {
			return err
		} else if err != nil {
			log.Print(err)
		}
		for {
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(pollEvery):
			}
			if passed(tickEvery, started, e.now()) {
				break
			}
		}
	}
	return nil
}

// Tick does one pass: the backups that are due, then cleanup and check, then a
// trial restore. What fails goes to Report; the error is about the state, which
// could not be saved, or ErrNotConfirmed. It is nil if ctx ends.
func (e *Engine) Tick(ctx context.Context) error {
	if !e.State.RecoveryConfirmed {
		return ErrNotConfirmed
	}
	p := &pass{Engine: e, reported: map[string]bool{}}
	if e.unsaved {
		p.save()
	}
	p.run(ctx)
	p.reportSolved()
	return p.saveErr
}

// pass is one Tick.
type pass struct {
	*Engine
	reported map[string]bool // problems with an event in this pass
	saveErr  error           // the first one
}

func (p *pass) run(ctx context.Context) {
	for _, f := range p.Due(p.now()) {
		if !p.backup(ctx, f) {
			return
		}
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

// backup backs up one folder. It returns false to end the pass.
func (p *pass) backup(ctx context.Context, f config.Folder) bool {
	if ctx.Err() != nil {
		return false
	}
	started := p.now()
	result, err := p.Repo.Backup(ctx, f.Path, p.Cfg.ExcludesFor(f))
	if stopped(ctx, err) {
		return false
	}
	s := p.State.Folders[f.Path]
	s.LastAttempt = p.now()
	if err != nil {
		p.failed(&s.Failures, folderProblem+f.Path, err)
	} else {
		// What changed after the start may be missing. If the machine slept for
		// days in the middle, the next backup is due at once.
		s.LastSuccess = started
		s.FailingFiles = failingFiles(s.FailingFiles, result.Unreadable, s.LastAttempt)
		s.Failures.Count, s.Failures.Offline = 0, false
	}
	if p.State.Folders == nil {
		p.State.Folders = map[string]state.FolderState{}
	}
	p.State.Folders[f.Path] = s
	p.save()
	return !concernsTarget(restic.KindOf(err))
}

// concernsTarget tells whether every other folder would fail in the same way.
func concernsTarget(kind restic.Kind) bool {
	switch kind {
	case restic.Offline, restic.AuthRejected, restic.HostKeyChanged, restic.TargetFull, restic.WrongPassword, restic.NoRepository:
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

// maintenance is something to do for the repository now and then.
type maintenance struct {
	due     func(now time.Time) bool
	run     func(ctx context.Context) error
	state   *state.Operation
	last    *time.Time // success
	problem string
	looks   bool // for damage, so finding it completes the job
}

// maintenance returns everything but the backups, in order.
func (p *pass) maintenance() []maintenance {
	s := p.State
	return []maintenance{{
		due: func(now time.Time) bool { return !s.CleanupPaused && passed(forgetEvery, s.LastForget, now) },
		run: func(ctx context.Context) error {
			return p.Repo.Forget(ctx, p.Cfg.Retention.KeepAllDays, p.Cfg.Retention.KeepMonthly)
		},
		state: &s.Forget, last: &s.LastForget, problem: RepositoryProblem,
	}, {
		due:   func(now time.Time) bool { return !s.CleanupPaused && passed(pruneEvery, s.LastPrune, now) },
		run:   p.Repo.Prune,
		state: &s.Prune, last: &s.LastPrune, problem: RepositoryProblem,
	}, {
		due: func(now time.Time) bool {
			pruned := s.LastPrune.After(s.LastCheck) && !s.LastPrune.After(now)
			return pruned || passed(checkEvery, s.LastCheck, now)
		},
		run:   func(ctx context.Context) error { return p.Repo.Check(ctx, checkPercent) },
		state: &s.Check, last: &s.LastCheck, problem: RepositoryProblem, looks: true,
	}, {
		due:   func(now time.Time) bool { return passed(trialEvery, s.LastTrial, now) },
		run:   func(ctx context.Context) error { return Trial(ctx, p.Repo, rand.IntN, "") },
		state: &s.Trial, last: &s.LastTrial, problem: TrialProblem, looks: true,
	}}
}

// maintain runs m if it is due and there is a backup. It returns false to end the
// pass. That goes for every failure: the next pass goes on with the others.
func (p *pass) maintain(ctx context.Context, m maintenance) bool {
	now := p.now()
	if !m.due(now) || waiting(m.state.Failures, m.state.LastAttempt, now) || !p.hasBackup() {
		return true
	}
	if ctx.Err() != nil {
		return false
	}
	err := m.run(ctx)
	if stopped(ctx, err) {
		return false
	}
	now = p.now()
	m.state.LastAttempt = now
	if err == nil || m.looks && restic.KindOf(err) == restic.Damaged {
		*m.last = now
	}
	if err != nil {
		p.failed(&m.state.Failures, m.problem, err)
	} else {
		m.state.Failures.Count, m.state.Failures.Offline = 0, false
	}
	p.save()
	return err == nil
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

// failed records and reports a failure. problem is what it counts as, unless the
// error shows that the repository is to blame.
func (p *pass) failed(f *state.Failures, problem string, err error) {
	kind := restic.KindOf(err)
	f.Count++
	f.Offline = kind == restic.Offline
	if kind == restic.Damaged {
		p.State.CleanupPaused = true
	}
	if kind == restic.WrongPassword || kind == restic.NoRepository || kind == restic.Damaged && problem != TrialProblem {
		problem = RepositoryProblem
	}
	if !slices.Contains(f.Problems, problem) {
		f.Problems = append(f.Problems, problem)
	}
	if !p.reported[problem] {
		p.reported[problem] = true
		p.Report(Event{Problem: problem, Kind: kind, Folder: folderOf(problem), Text: err.Error()})
	}
}

// folderOf returns the folder that a problem is about, or "".
func folderOf(problem string) string {
	path, _ := strings.CutPrefix(problem, folderProblem)
	if path == problem {
		return ""
	}
	return path
}

// reportSolved reports the problems that nothing has any more. They are in the
// state until then, so that none is forgotten if the machine stops in between.
func (p *pass) reportSolved() {
	var solved []string
	open := map[string]bool{}
	settle := func(f *state.Failures, inUse bool) {
		if f.Count == 0 || !inUse {
			solved = append(solved, f.Problems...)
			*f = state.Failures{}
			return
		}
		for _, problem := range f.Problems {
			open[problem] = true
		}
	}
	for path, f := range p.State.Folders {
		// A folder that is no longer backed up will never succeed again.
		settle(&f.Failures, slices.ContainsFunc(p.Cfg.Folders, func(c config.Folder) bool { return c.Path == path }))
		p.State.Folders[path] = f
	}
	for _, m := range p.maintenance() {
		settle(&m.state.Failures, true)
	}
	if len(solved) == 0 {
		return
	}
	slices.Sort(solved)
	for _, problem := range slices.Compact(solved) {
		if !open[problem] {
			p.Report(Event{Problem: problem, Folder: folderOf(problem), Solved: true})
		}
	}
	p.save()
}

// save saves the state. A failure does not stop the pass, and the next one tries
// again.
func (p *pass) save() {
	err := p.State.Save(p.StatePath)
	p.unsaved = err != nil
	if err != nil && p.saveErr == nil {
		p.saveErr = fmt.Errorf("the state was not saved: %w", err)
	}
}
