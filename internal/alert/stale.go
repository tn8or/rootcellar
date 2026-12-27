// SPDX-License-Identifier: MPL-2.0

package alert

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/tn8or/rootcellar/internal/config"
	"github.com/tn8or/rootcellar/internal/engine"
	"github.com/tn8or/rootcellar/internal/state"
)

// noBackupSince returns when f was last backed up or, if it never was, first tried.
// Times from before the clock was set back count as now.
func (a *Alerter) noBackupSince(f config.Folder, now time.Time) time.Time {
	s := a.State.Folders[f.Path]
	var since time.Time
	for _, t := range []time.Time{s.LastSuccess, s.NoSuccessSince} {
		if t.After(since) && !t.After(now) {
			since = t
		}
	}
	if since.IsZero() {
		return now
	}
	return since
}

// updateStale opens and solves the problems about folders without a backup for too
// long. A mail about them can come later, or not at all. It returns whether one of
// them without a mail was tried since the last call, while it already was too long.
func (a *Alerter) updateStale(now time.Time) (tried bool) {
	for _, f := range a.Folders {
		limit := a.Cfg.NoSuccessFor
		if f.Every > limit {
			limit += f.Every
		}
		key := staleProblem + f.Path
		p, known := a.State.Problems[key]
		since := a.noBackupSince(f, now)
		s := a.State.Folders[f.Path]
		switch {
		case now.Sub(since) >= limit:
			if !known {
				p = state.Problem{Since: since, Kind: staleName}
			}
			p.Solved = time.Time{}
			if last := s.LastAttempt; !last.Equal(p.Tried) {
				tried = tried || !last.Before(since.Add(limit)) && p.MailedAt.IsZero() && !a.toldAbout(a.reason(f.Path))
				p.Tried = last
			}
			a.store(key, p)
		case !known || !p.Solved.IsZero():
		case s.LastSuccess.IsZero() || s.Failures.Count+s.Failures.Offline > 0:
			// Only the clock or the configuration has changed.
		case p.MailedAt.IsZero():
			delete(a.State.Problems, key)
		default:
			p.Solved = now
			a.store(key, p)
		}
	}
	return tried
}

// dueStale returns the notices about folders without a backup for too long, one for
// each reason. A computer that was off for weeks must have the chance to back up
// first, also when the engine waits a little after a failure. So they are due only
// just after an attempt.
func (a *Alerter) dueStale(now time.Time) []notice {
	tried := a.updateStale(now)
	var due []notice
	open := false // a problem with a mail
	for _, f := range a.Folders {
		p := a.State.Problems[staleProblem+f.Path]
		open = open || !p.MailedAt.IsZero() && p.Solved.IsZero()
	}
	reasons := map[string][]string{} // the folders for each problem
	for _, f := range a.Folders {
		key := staleProblem + f.Path
		p, known := a.State.Problems[key]
		switch {
		case !known:
		case !p.Solved.IsZero():
			if !open || now.Sub(p.Solved) >= solvedTogether {
				due = append(due, a.solvedNotice(key, staleTitle([]string{f.Path}), p.Since, p.Solved, now))
			}
		case p.MailedAt.IsZero():
			reason := a.reason(f.Path)
			if a.toldAbout(reason) {
				continue
			}
			if reason == "" {
				reason = key // a notice of its own
			}
			reasons[reason] = append(reasons[reason], f.Path)
		}
	}
	if !tried {
		return due
	}
	for reason, folders := range reasons {
		due = append(due, a.staleNotice(reason, folders, now))
	}
	return due
}

// reason returns the open problem that keeps a folder from being backed up, or "".
func (a *Alerter) reason(path string) string {
	newest := a.State.Folders[path].Failures.Newest
	for _, problem := range []string{newest, engine.TargetProblem, engine.LocalDiskProblem} {
		if p, ok := a.State.Problems[problem]; ok && p.Solved.IsZero() {
			return problem
		}
	}
	return ""
}

// toldAbout tells whether the user knows from another mail that a problem keeps
// folders from being backed up, or will know from this one.
func (a *Alerter) toldAbout(reason string) bool {
	p, ok := a.State.Problems[reason]
	if !ok {
		return false
	}
	for _, kind := range append(slices.Clone(p.Mailed), p.Kind) {
		if explain(reason, kind).atOnce {
			return true
		}
	}
	if reason != engine.TargetProblem && reason != engine.LocalDiskProblem {
		return false
	}
	// The mail about one folder tells that no backup can be made.
	return slices.ContainsFunc(a.Folders, func(f config.Folder) bool {
		stale := a.State.Problems[staleProblem+f.Path]
		return !stale.MailedAt.IsZero() && stale.Solved.IsZero() && !stale.MailedAt.Before(p.Since) && a.reason(f.Path) == reason
	})
}

func staleTitle(folders []string) string {
	if len(folders) == 1 {
		return "the folder " + quote(folders[0]) + " has not been backed up for too long"
	}
	return fmt.Sprintf("%d folders have not been backed up for too long", len(folders))
}

func (a *Alerter) staleNotice(reason string, folders []string, now time.Time) notice {
	title := staleTitle(folders)
	text := sentence(title) + ".\n\n"
	for _, path := range folders {
		s := a.State.Folders[path]
		last := "none"
		if !s.LastSuccess.IsZero() {
			last = date(earliest(s.LastSuccess, now), now)
		} else if !s.NoSuccessSince.IsZero() {
			last += "; first tried on " + date(earliest(s.NoSuccessSince, now), now)
		}
		if len(folders) > 1 {
			text += "Folder: " + clean(path) + "\n"
		}
		text += "Last backup: " + last + "\n"
	}

	happened, todo := noCause.happened, noCause.todo
	if p, ok := a.State.Problems[reason]; ok && !strings.HasPrefix(reason, staleProblem) {
		e := explain(reason, p.Kind)
		happened, todo = sentence(e.title)+". "+e.happened, e.todo
	}
	message := a.State.Folders[folders[0]].Failures.Text
	if message == "" {
		message = a.State.Problems[reason].Text
	}
	if message == "" {
		message = "none"
	}
	text += fmt.Sprintf("\nWhat happened: %s\n\nWhat to do: %s\n\nTechnical message:\n%s\n", happened, todo, indent(shorten(message)))
	return notice{
		problem: reason, order: orderOther, title: title, text: text,
		sent: func() {
			for _, path := range folders {
				p := a.State.Problems[staleProblem+path]
				p.MailedAt, p.Mailed = now, []string{staleName}
				a.store(staleProblem+path, p)
			}
		},
	}
}
