// SPDX-License-Identifier: MPL-2.0

package alert

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/tn8or/rootcellar/internal/engine"
	"github.com/tn8or/rootcellar/internal/state"
)

// runningFor is how long the computer must have run, in total, since something
// became overdue, or since the user was last told of the reason, before there is a
// mail. So there is time to catch up when it was off for weeks.
const runningFor = time.Hour

// job is something that must succeed now and then.
type job struct {
	key                         string        // in State.Problems when it is overdue
	limit                       time.Duration // without a success
	lastSuccess, noSuccessSince time.Time
	failures                    state.Failures
	paused                      bool
	failing                     bool // for upkeep: the newest attempt ended with a failure
}

// jobs returns the backup of each folder, then the upkeep.
func (a *Alerter) jobs() []job {
	var jobs []job
	for _, f := range a.Folders {
		limit := a.Cfg.NoSuccessFor
		if f.Every > limit {
			limit += f.Every
		}
		s := a.State.Folders[f.Path]
		jobs = append(jobs, job{staleProblem + f.Path, limit, s.LastSuccess, s.NoSuccessSince, s.Failures, false, false})
	}
	for _, u := range engine.UpkeepOf(a.State) {
		paused := a.State.CleanupPaused && (u.Name == engine.ForgetJob || u.Name == engine.PruneJob)
		jobs = append(jobs, job{
			overdueProblem + u.Name, u.Every + a.Cfg.NoSuccessFor, u.State.LastSuccess, u.State.NoSuccessSince, u.State.Failures, paused,
			u.State.Failures.Kind != "" && !u.State.LastAttempt.After(u.State.Failures.At),
		})
	}
	return jobs
}

func isOverdue(problem string) bool {
	return strings.HasPrefix(problem, staleProblem) || strings.HasPrefix(problem, overdueProblem)
}

// since returns when the time without a success began. Times from before the clock
// was set back count as now.
func (j job) since(now time.Time) time.Time {
	var since time.Time
	for _, t := range []time.Time{j.lastSuccess, j.noSuccessSince} {
		if t.After(since) && !t.After(now) {
			since = t
		}
	}
	if since.IsZero() {
		return now
	}
	return since
}

// dueOverdue finds what is overdue or no longer is. It returns the notices about
// what has been so for long enough, one for each reason.
func (a *Alerter) dueOverdue(now time.Time) []notice {
	byReason := map[string][]job{}
	for _, j := range a.jobs() {
		p, known := a.State.Problems[j.key]
		if known && !p.LastSuccess.Equal(j.lastSuccess) {
			a.solve(j.key, now)
			p, known = state.Problem{}, false
		}
		since := j.since(now)
		if known && !p.MailedAt.IsZero() {
			continue
		}
		if j.paused || now.Sub(since) < j.limit {
			delete(a.State.Problems, j.key)
			continue
		}
		if !known {
			p = state.Problem{Since: since, LastSuccess: j.lastSuccess, Running: a.State.Running}
			a.store(j.key, p)
		}
		reason := a.reason(j)
		if a.told(j, reason, now) {
			// When the reason goes away, the job needs time to catch up too.
			p.Running = a.State.Running
			a.store(j.key, p)
			continue
		}
		if a.State.Running-p.Running < runningFor {
			continue
		}
		if reason == "" {
			reason = j.key // a notice of its own
		}
		byReason[reason] = append(byReason[reason], j)
	}
	var due []notice
	for reason, jobs := range byReason {
		due = append(due, a.overdueNotice(reason, jobs, now))
	}
	return due
}

// shared are the problems that keep everything from succeeding.
var shared = []string{engine.TargetProblem, engine.LocalDiskProblem, engine.RepositoryProblem}

// reason returns the open problem that keeps a job from succeeding, or "". It is
// never one of another kind than the job's own last failure.
func (a *Alerter) reason(j job) string {
	for _, problem := range append([]string{j.failures.Newest}, shared...) {
		p, ok := a.State.Problems[problem]
		if ok && (j.failures.Kind == "" || j.failures.Kind == p.Kind) {
			return problem
		}
	}
	return ""
}

// told tells whether the user knows the reason why a job has no success: from a mail at
// once, which may be this one, or from one about another folder that was sent while a
// shared problem was open. Both only count for a while. The reason may have gone away
// since, without a success that shows it. Only upkeep that still fails for the same
// reason stays silent, as the mail about the folder says what matters.
func (a *Alerter) told(late job, reason string, now time.Time) bool {
	p, ok := a.State.Problems[reason]
	if !ok {
		return false
	}
	recent := func(mailed time.Time) bool { return now.Sub(mailed) < a.Cfg.NoSuccessFor }
	if explain(reason, p.Kind).atOnce && (p.MailedAt.IsZero() || recent(p.MailedAt)) {
		return true
	}
	return slices.Contains(shared, reason) && slices.ContainsFunc(a.jobs(), func(j job) bool {
		mailed := a.State.Problems[j.key].MailedAt
		return folderOf(j.key) != "" && !mailed.IsZero() && !mailed.Before(p.Since) &&
			(recent(mailed) || late.failing) && a.reason(j) == reason
	})
}

// overdueTitle returns the title for the keys of some jobs. Folders matter most.
func (a *Alerter) overdueTitle(keys []string) string {
	folders := slices.DeleteFunc(slices.Clone(keys), func(key string) bool { return folderOf(key) == "" })
	switch {
	case len(folders) == 1:
		return a.folder(folderOf(folders[0])) + " has not been backed up for too long"
	case len(folders) > 1:
		return fmt.Sprintf("%d folders have not been backed up for too long", len(folders))
	case len(keys) == 1:
		return upkeep[strings.TrimPrefix(keys[0], overdueProblem)].title
	}
	return fmt.Sprintf("%d parts of the upkeep have not succeeded for too long", len(keys))
}

// plugIn is what comes before the advice about something overdue, as it may only have waited for
// power.
func (a *Alerter) plugIn() string {
	if !a.OnlyOnMains {
		return ""
	}
	return "Plug in this computer, as it is set to back up only then. "
}

// outdated tells whether the last failure of a job was solved by another one, which
// for what the user must act on means that it says nothing any more.
func (a *Alerter) outdated(j job) bool {
	_, open := a.State.Problems[j.failures.Newest]
	return !open && explain(j.key, j.failures.Kind).atOnce
}

func (a *Alerter) overdueNotice(reason string, jobs []job, now time.Time) notice {
	var keys []string
	var list strings.Builder
	message := ""
	for _, j := range jobs {
		keys = append(keys, j.key)
		if message == "" && !a.outdated(j) {
			message = j.failures.Text
		}
		name := upkeep[strings.TrimPrefix(j.key, overdueProblem)].work
		path := folderOf(j.key)
		if path != "" {
			name = "the backup of " + a.folder(path)
		}
		fmt.Fprintf(&list, "%s:\n  Last success: %s\n", sentence(name), dateOrNone(j.lastSuccess, now))
		if j.lastSuccess.IsZero() {
			fmt.Fprintf(&list, "  Waiting since: %s\n", date(j.since(now), now))
		}
		if path != "" && path == a.State.BackingUp {
			list.WriteString("  A backup of it is running now.\n")
		}
	}

	why := noCause
	why.todo = a.plugIn() + why.todo
	if p, ok := a.State.Problems[reason]; ok && !isOverdue(reason) {
		why = a.explain(reason, p.Kind)
	} else if first := jobs[0]; folderOf(first.key) == "" && first.failures.Kind != "" && !a.outdated(first) {
		why = explain(reason, jobs[0].failures.Kind)
	}
	happened := why.happened
	if why.title != "" {
		happened = sentence(why.title) + ". " + happened
	}
	if message == "" {
		message = "none"
	}
	title := a.overdueTitle(keys)
	return notice{
		problem: reason, order: orderOther, title: title,
		text: fmt.Sprintf("%s.\n\n%s\nWhat happened: %s\n\nWhat to do: %s\n\nTechnical message:\n%s\n",
			sentence(title), &list, happened, why.todo, Indent(shorten(message))),
		sent: func() {
			for _, key := range keys {
				p := a.State.Problems[key]
				p.MailedAt = now
				a.store(key, p)
			}
		},
	}
}
