// SPDX-License-Identifier: MPL-2.0

package cli

import (
	"context"
	"maps"
	"slices"

	"github.com/tn8or/rootcellar/internal/alert"
	"github.com/tn8or/rootcellar/internal/engine"
	"github.com/tn8or/rootcellar/internal/restic"
	"github.com/tn8or/rootcellar/internal/runlog"
	"github.com/tn8or/rootcellar/internal/state"
)

// Runs is how the backups went.
type Runs struct {
	Keep int   `json:"keep"` // how many of each folder are remembered, as the configuration says
	Runs []Run `json:"runs"` // the newest first
}

// Run is one backup of a folder, or the same failure several times in a row. The times are in
// milliseconds, as a page has them. A number that is not known is -1.
type Run struct {
	ID      int    `json:"id"`     // 0 for the newest one from before there was a history
	Folder  string `json:"folder"` // as Folder.Path
	Began   int64  `json:"began"`  // the first try
	Ended   int64  `json:"ended"`  // the last one
	Tries   int    `json:"tries"`
	New     int    `json:"new"` // files
	Changed int    `json:"changed"`
	Added   string `json:"added"` // to the backup storage; "" if not known
	More    bool   `json:"more"`  // it ended early to let other folders in
	Unread  int    `json:"unread"`
	Code    string `json:"code"`    // of the failure, as Problem.Code; "" if it went well
	Title   string `json:"title"`   // of the failure
	Details bool   `json:"details"` // whether HistoryOf tells more
}

// RunDetails is what Run has no room for.
type RunDetails struct {
	Error      string      `json:"error"`      // the technical message
	NoSnapshot string      `json:"noSnapshot"` // why there was no shadow copy, if there should have been one
	Unread     []RunUnread `json:"unread"`
	NotListed  int         `json:"notListed"` // how many more files could not be read
}

// RunUnread are files that could not be read for the same reason.
type RunUnread struct {
	Why   string   `json:"why"` // "" if not known
	Files []string `json:"files"`
}

// History returns the backups that are remembered.
func (a *App) History(ctx context.Context) (Runs, error) {
	s, all, err := a.runs(ctx)
	if err != nil {
		return Runs{}, err
	}
	out := Runs{Keep: s.cfg.History, Runs: []Run{}}
	alerter := s.alerter()
	for _, r := range all {
		run := Run{ID: r.ID, Folder: s.forApp(r.Folder), Began: r.Began.UnixMilli(), Ended: r.Ended.UnixMilli(), Tries: r.Tries,
			New: r.New, Changed: r.Changed, Added: size(r.Added), More: r.More, Unread: r.Unreadable, Code: r.Kind,
			Details: r.Error != "" || r.NoSnapshot != "" || r.Unreadable > 0}
		if r.ID == 0 {
			run.New, run.Changed, run.Added = -1, -1, ""
		}
		if r.Kind != "" {
			i := alerter.Issue(engine.FolderProblem+r.Folder, state.Problem{Since: r.Ended, Kind: r.Kind})
			run.Title = shortTitle(Problem{Title: sentence(i.Title), Folder: r.Folder})
		}
		out.Runs = append(out.Runs, run)
	}
	return out, nil
}

// HistoryOf returns the details of one of them.
func (a *App) HistoryOf(ctx context.Context, id int, folder string) (RunDetails, error) {
	s, all, err := a.runs(ctx)
	if err != nil {
		return RunDetails{}, err
	}
	i := slices.IndexFunc(all, func(r runlog.Run) bool { return r.ID == id && s.forApp(r.Folder) == folder })
	if i < 0 {
		return RunDetails{}, &AppError{"not-there", "This backup is no longer in the history.", "Only the newest ones of each folder are kept, as many as history in the configuration says."}
	}
	r := all[i]
	out := RunDetails{Error: s.withoutPhotosFolder(r.Error), NoSnapshot: r.NoSnapshot, Unread: []RunUnread{}, NotListed: r.Unreadable}
	for _, g := range r.Files {
		files := make([]string, len(g.Paths))
		for i, path := range g.Paths {
			files[i] = alert.Clean(s.withoutPhotosFolder(path))
		}
		out.Unread = append(out.Unread, RunUnread{restic.PlainReason(s.withoutPhotosFolder(g.Why)), files})
		out.NotListed -= len(files)
	}
	return out, nil
}

// runs returns what is remembered, the newest first. If that has no good backup of a folder,
// the newest one that the state knows is there too, as after an update from a version without
// a history, or when it is turned off.
func (a *App) runs(ctx context.Context) (*session, []runlog.Run, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	c, err := a.call(ctx)
	if err != nil {
		return nil, nil, err
	}
	setup, err := a.load(c, a.now())
	if err != nil {
		return nil, nil, err
	}
	s := *setup.session
	s.call = c
	if s.state, err = state.Load(c.dir.State()); err != nil {
		return nil, nil, err
	}
	all, err := runlog.Load(c.dir.History())
	if err != nil {
		return nil, nil, err
	}
	for _, f := range s.cfg.Folders {
		st := s.state.Folders[f.Path]
		if st.LastSuccess.IsZero() || slices.ContainsFunc(all, func(r runlog.Run) bool { return r.Folder == f.Path && r.Kind == "" }) {
			continue
		}
		ended := st.NoSuccessSince
		if ended.Before(st.LastSuccess) { // the clock was set back
			ended = st.LastSuccess
		}
		r := runlog.Run{Folder: f.Path, Began: st.LastSuccess, Ended: ended, Tries: 1, NoSnapshot: st.NoSnapshot, Unreadable: unread(st)}
		if len(st.FailingFiles) > 0 {
			r.Files = []runlog.Files{{Paths: slices.Sorted(maps.Keys(st.FailingFiles))}}
		}
		all = append(all, r)
	}
	slices.SortStableFunc(all, func(a, b runlog.Run) int { return b.Ended.Compare(a.Ended) })
	return &s, all, nil
}
