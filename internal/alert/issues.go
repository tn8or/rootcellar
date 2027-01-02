// SPDX-License-Identifier: MPL-2.0

package alert

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/tn8or/rootcellar/internal/engine"
	"github.com/tn8or/rootcellar/internal/restic"
	"github.com/tn8or/rootcellar/internal/state"
)

// Issue is something that is wrong now, for someone who looks.
type Issue struct {
	// Code says in a word or two what this is, for a program that has other texts.
	Code    string
	Folder  string // the path, if it is about one folder
	Title   string
	Since   time.Time
	Todo    string
	Message string // the technical one, or the files, on indented lines; may be empty
	Retried bool   // whether the next backup, of that folder if there is one, may solve it
	// Cause is the same for as long as the same thing is wrong.
	Cause string
	// Waits is whether it may go away by itself, or has just begun, so that there is no mail
	// about it yet.
	Waits bool
}

// Issues returns everything that is wrong now, also what no mail is due about yet.
// It changes nothing, and works without the settings for mail.
func (a *Alerter) Issues() []Issue {
	now := a.now()
	var issues []Issue
	for _, key := range slices.Sorted(maps.Keys(a.State.Problems)) {
		path := folderOf(key)
		// What a Flush has found may be solved since, so that is looked at below.
		if isOverdue(key) || strings.HasPrefix(key, filesProblem) || path != "" && !a.backsUp(path) {
			continue
		}
		issues = append(issues, a.Issue(key, a.State.Problems[key]))
	}
	for _, f := range a.Folders {
		failing, all := a.State.Folders[f.Path].FailingFiles, a.State.Folders[f.Path].Unreadable
		if len(failing) == 0 {
			continue
		}
		since := now
		for _, t := range failing {
			since = earliest(since, t)
		}
		names := slices.Sorted(maps.Keys(failing))
		files := make([]string, len(names))
		for i, name := range names {
			files[i] = clean(name)
		}
		if len(files) > filesListed && !a.AllFiles {
			which := "them all"
			if all > len(names) {
				which = fmt.Sprintf("%d of them", len(names))
			}
			files = append(files[:filesListed], fmt.Sprintf(`and %d more. "rootcellar status --files" lists %s`, max(len(names), all)-filesListed, which))
		} else if all > len(names) {
			files = append(files, fmt.Sprintf("and %d more, which Rootcellar keeps no list of", all-len(names)))
		}
		todo := a.filesTodo(f.Path)
		if slices.ContainsFunc(names, func(name string) bool { return a.lockedByProgram(f.Path, name) }) {
			todo += " Files in AppData belong to programs, which can keep them locked all the time. There is no mail about those."
		}
		issues = append(issues, Issue{"files", f.Path, a.filesTitle(f.Path), since, todo, Indent(strings.Join(files, "\n")), true,
			filesProblem + f.Path, now.Sub(since) < filesFailFor})
	}
	for _, u := range engine.UpkeepOf(a.State) {
		// The engine has reported the others.
		if f := u.State.Failures; f.Kind != "" && f.Newest == "" {
			e := explain(overdueProblem+u.Name, f.Kind)
			issues = append(issues, Issue{u.Name + "-" + f.Kind, "", e.title, earliest(f.At, now), e.todo, Indent(shorten(f.Text)), false,
				u.Name + " " + f.Kind, true})
		}
	}
	for _, j := range a.jobs() {
		if since := j.since(now); !j.paused && now.Sub(since) >= j.limit {
			code := "overdue"
			if name, ok := strings.CutPrefix(j.key, overdueProblem); ok {
				code = name + "-overdue"
			}
			issues = append(issues, Issue{code, folderOf(j.key), a.overdueTitle([]string{j.key}), since,
				a.plugIn() + "Leave this computer on, awake and online, with Rootcellar running, until it is done.", "", folderOf(j.key) != "", j.key, false})
		}
	}
	return issues
}

// Issue returns the one for a problem of the engine, which key names. p need not be in the
// state.
func (a *Alerter) Issue(key string, p state.Problem) Issue {
	now, path := a.now(), folderOf(key)
	e := a.explain(key, p.Kind)
	return Issue{p.Kind, path, e.title, earliest(p.Since, now), e.todo, Indent(p.Text),
		path != "" || slices.Contains(shared, key),
		key + " " + p.Kind, !e.atOnce || now.Sub(p.Since) < e.after}
}

// Advice returns what to do about a failure of restic, or "" if there is nothing
// better to say than what the error does. It is for a command that a person has run,
// which does not try again.
func Advice(err error) string {
	switch kind := restic.KindOf(err); kind {
	case restic.Unknown, restic.Interrupted, restic.NotInSnapshot:
		return ""
	default:
		return strings.TrimSuffix(explanations[kind].todo, " Rootcellar keeps trying.")
	}
}
