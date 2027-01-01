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
)

// Issue is something that is wrong now, for someone who looks.
type Issue struct {
	Folder  string // the path, if it is about one folder
	Title   string
	Since   time.Time
	Todo    string
	Message string // the technical one, or the files, on indented lines; may be empty
	Retried bool   // whether the next backup, of that folder if there is one, may solve it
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
		p := a.State.Problems[key]
		e := a.explain(key, p.Kind)
		issues = append(issues, Issue{path, e.title, earliest(p.Since, now), e.todo, Indent(p.Text),
			path != "" || key == engine.TargetProblem || key == engine.LocalDiskProblem || key == engine.RepositoryProblem})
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
		issues = append(issues, Issue{f.Path, filesTitle(f.Path), since, todo, Indent(strings.Join(files, "\n")), true})
	}
	for _, u := range engine.UpkeepOf(a.State) {
		// The engine has reported the others.
		if f := u.State.Failures; f.Kind != "" && f.Newest == "" {
			e := explain(overdueProblem+u.Name, f.Kind)
			issues = append(issues, Issue{"", e.title, earliest(f.At, now), e.todo, Indent(shorten(f.Text)), false})
		}
	}
	for _, j := range a.jobs() {
		if since := j.since(now); !j.paused && now.Sub(since) >= j.limit {
			issues = append(issues, Issue{folderOf(j.key), overdueTitle([]string{j.key}), since,
				"Leave this computer on, awake and online, with Rootcellar running, until it is done.", "", folderOf(j.key) != ""})
		}
	}
	return issues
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
