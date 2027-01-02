// SPDX-License-Identifier: MPL-2.0

// Package getback is what the pages about old backups can ask for: to restore them, and to
// delete them.
package getback

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"golang.org/x/text/unicode/norm"

	"github.com/tn8or/rootcellar/desktop/internal/bridge"
	"github.com/tn8or/rootcellar/desktop/internal/first"
	"github.com/tn8or/rootcellar/internal/cli"
)

// Engine does the work. It is a cli.App.
type Engine interface {
	Snapshots(ctx context.Context, folder string) (cli.History, error)
	List(ctx context.Context, snapshot, folder string) ([]cli.Entry, error)
	NewPlace(snapshot, parent string) (string, error)
	Restore(ctx context.Context, snapshot, item, into string) (cli.Restored, error)
	Restoring() cli.RestoreProgress
	ForgetHistory()
	OldBackups(ctx context.Context) (cli.OldBackups, error)
	DeleteBackups(ctx context.Context, id, code string) (cli.Deleted, error)
}

// Pages is the way from the pages to the engine. The fields must be set before it is used.
// It holds nothing that others wait for, as a restore can take hours.
type Pages struct {
	Engine Engine
	Work   *sync.Mutex             // held while backups are deleted, one thing at a time
	Choose func() (string, error)  // shows the dialog for a folder and returns a path, or "" if the person changed their mind
	Open   func(path string) error // shows a folder in the file manager of the system
	Ended  func(text string)       // is told how a restore went, unless the person has ended it; may be nil

	choosing sync.Mutex

	mu       sync.Mutex
	reading  context.CancelFunc // ends what is being read, or nil
	place    string             // where the next restore goes, which only Go decides
	placeFor string             // the snapshot that it is for
	running  *running           // or nil
	outcome  *Outcome           // of the last restore, until the person has left
}

// running is a restore that goes on.
type running struct {
	cancel context.CancelFunc
	ended  chan struct{}
}

// Outcome is how a restore went. Without a Problem, all is there.
type Outcome struct {
	cli.Restored
	Problem *bridge.Error `json:"problem"`
}

// Funcs returns what the page can call.
func (p *Pages) Funcs() map[string]bridge.Func {
	return map[string]bridge.Func{
		"backups":       bridge.Call(p.backups),
		"listBackup":    bridge.Call(p.list),
		"cancelReading": bridge.Call(p.cancelReading),
		"restorePlace":  bridge.Call(p.choosePlace),
		"restore":       bridge.Call(p.restore),
		"restoring":     bridge.Call(p.restoring),
		"cancelRestore": bridge.Call(p.cancelRestore),
		"openRestored":  bridge.Call(p.openRestored),
		"forgetOutcome": bridge.Call(p.forgetOutcome),
		"leaveRestore":  bridge.Call(p.leave),
		"oldBackups":    bridge.Call(p.oldBackups),
		"deleteBackups": bridge.Call(p.deleteBackups),
	}
}

// read does something that only reads, and ends what was being read before, as nobody waits
// for that any more.
func read[R any](p *Pages, do func(context.Context) (R, error)) (R, error) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p.mu.Lock()
	if p.reading != nil {
		p.reading()
	}
	p.reading = cancel // to call it again when this is done does no harm
	p.mu.Unlock()
	r, err := do(ctx)
	if err != nil {
		return r, first.Shown(err)
	}
	return r, nil
}

func (p *Pages) cancelReading(context.Context, struct{}) (any, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.reading != nil {
		p.reading()
	}
	return nil, nil
}

func (p *Pages) backups(_ context.Context, args struct{ Folder string }) (cli.History, error) {
	return read(p, func(ctx context.Context) (cli.History, error) { return p.Engine.Snapshots(ctx, args.Folder) })
}

func (p *Pages) oldBackups(context.Context, struct{}) (cli.OldBackups, error) {
	return read(p, p.Engine.OldBackups)
}

// deleteBackups is finished also if the page goes away, as it cannot be undone halfway. A restore
// can go on without a lock, so nothing is deleted under it.
func (p *Pages) deleteBackups(ctx context.Context, args struct{ ID, Code string }) (cli.Deleted, error) {
	p.Work.Lock()
	defer p.Work.Unlock()
	if p.Busy() {
		return cli.Deleted{}, busy()
	}
	deleted, err := p.Engine.DeleteBackups(context.WithoutCancel(ctx), args.ID, args.Code)
	if err != nil {
		return cli.Deleted{}, first.Shown(err)
	}
	return deleted, nil
}

// pageSize is how many files the page gets at a time, as a folder can have a million.
const pageSize = 200

// Listing is a part of a folder.
type Listing struct {
	Entries []cli.Entry `json:"entries"`
	Total   int         `json:"total"` // in the folder
	Found   int         `json:"found"` // of these, with what was looked for in their name
}

// list returns the files from number From, of those that have Find in their name.
func (p *Pages) list(_ context.Context, args struct {
	Snapshot, Path, Find string
	From                 int
}) (Listing, error) {
	all, err := read(p, func(ctx context.Context) ([]cli.Entry, error) { return p.Engine.List(ctx, args.Snapshot, args.Path) })
	if err != nil {
		return Listing{}, err
	}
	out := Listing{Entries: []cli.Entry{}, Total: len(all)}
	wanted := plain(strings.TrimSpace(args.Find))
	for _, e := range all {
		if wanted != "" && !strings.Contains(plain(e.Name), wanted) {
			continue
		}
		if out.Found++; out.Found > args.From && args.From >= 0 && len(out.Entries) < pageSize {
			out.Entries = append(out.Entries, e)
		}
	}
	return out, nil
}

// plain makes names that look the same equal. A Mac can write å as an a and a ring.
func plain(name string) string { return strings.ToLower(norm.NFC.String(name)) }

// Place is where a restore goes, for the page to show.
type Place struct {
	Place string `json:"place"`
}

// choosePlace finds the new folder for what is restored: in one that the person chooses, or on
// the Desktop. It returns nil if the person has changed their mind.
func (p *Pages) choosePlace(_ context.Context, args struct {
	Snapshot string
	Choose   bool
}) (*Place, error) {
	if p.Busy() {
		return nil, busy()
	}
	parent := ""
	if args.Choose {
		if !p.choosing.TryLock() {
			return nil, nil // the dialog is open
		}
		defer p.choosing.Unlock()
		var err error
		if parent, err = p.Choose(); err != nil {
			return nil, &bridge.Error{Code: "other", Text: "The window to choose in did not open.", Do: "Try again. If that does not help, quit Rootcellar from its icon and open it again."}
		} else if parent == "" {
			return nil, nil
		}
	}
	path, err := p.Engine.NewPlace(args.Snapshot, parent)
	if err != nil {
		return nil, first.Shown(err)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.place, p.placeFor = path, args.Snapshot
	return &Place{path}, nil
}

func busy() error {
	return &bridge.Error{Code: "busy", Text: "Rootcellar is already restoring files.", Do: "Wait until it is done, and try again."}
}

// restore begins to restore to the place that was chosen, and does not wait for it: the page
// asks restoring how it goes. So it goes on if the page is loaded again.
func (p *Pages) restore(_ context.Context, args struct{ Snapshot, Path string }) (any, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.running != nil {
		return nil, busy()
	}
	if p.place == "" || p.placeFor != args.Snapshot {
		return nil, &bridge.Error{Code: "no-place", Text: "No place was chosen for the files.", Do: "Choose the place once more."}
	}
	into := p.place
	p.place, p.placeFor, p.outcome = "", "", nil
	ctx, cancel := context.WithCancel(context.Background())
	r := &running{cancel, make(chan struct{})}
	p.running = r
	go func() {
		defer cancel()
		restored, err := p.Engine.Restore(ctx, args.Snapshot, args.Path, into)
		o := &Outcome{Restored: restored}
		if err != nil {
			errors.As(first.Shown(err), &o.Problem)
		}
		if o.Failed == nil {
			o.Failed = []cli.FailedItem{}
		}
		p.mu.Lock()
		p.running, p.outcome = nil, o
		p.mu.Unlock()
		close(r.ended)
		if p.Ended != nil && ctx.Err() == nil {
			p.Ended(news(err))
		}
	}()
	return nil, nil
}

// news is for a person who does not look at the window.
func news(err error) string {
	if err == nil {
		return "Your files are restored. Open Rootcellar to see where."
	}
	return cli.Explain(err).Text + " Open Rootcellar to see more."
}

// State tells how the restore goes, or went.
type State struct {
	State    string              `json:"state"` // "none", "running" or "ended"
	Progress cli.RestoreProgress `json:"progress"`
	Outcome  *Outcome            `json:"outcome"`
}

func (p *Pages) restoring(context.Context, struct{}) (State, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	switch {
	case p.running != nil:
		return State{State: "running", Progress: p.Engine.Restoring()}, nil
	case p.outcome != nil:
		return State{State: "ended", Outcome: p.outcome}, nil
	}
	return State{State: "none"}, nil
}

// Busy tells whether something is being restored.
func (p *Pages) Busy() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.running != nil
}

func (p *Pages) cancelRestore(context.Context, struct{}) (any, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.running != nil {
		p.running.cancel()
	}
	return nil, nil
}

// Stop ends all that goes on, as the app is about to end. It waits for the restore no longer
// than limit, as restic must remove its lock.
func (p *Pages) Stop(limit time.Duration) {
	p.mu.Lock()
	if p.reading != nil {
		p.reading()
	}
	r := p.running
	p.mu.Unlock()
	if r == nil {
		return
	}
	r.cancel()
	select {
	case <-r.ended:
	case <-time.After(limit):
	}
}

// openRestored shows the folder with what was restored. The page cannot name another one.
func (p *Pages) openRestored(context.Context, struct{}) (any, error) {
	p.mu.Lock()
	folder := ""
	if p.outcome != nil {
		folder = p.outcome.Folder
	}
	p.mu.Unlock()
	if folder == "" {
		return nil, &bridge.Error{Code: "bad-arguments", Text: "The window asked for something that there is not."}
	}
	if err := p.Open(folder); err != nil {
		return nil, &bridge.Error{Code: "other", Text: "The folder did not open.", Do: "Your files are here: " + folder}
	}
	return nil, nil
}

// forgetOutcome is for when the person has seen how the last restore went, and goes on to
// more files.
func (p *Pages) forgetOutcome(context.Context, struct{}) (any, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.outcome = nil
	return nil, nil
}

// leave is for when the person goes to another page. What is being restored goes on.
func (p *Pages) leave(context.Context, struct{}) (any, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.reading != nil {
		p.reading()
	}
	p.place, p.placeFor, p.outcome = "", "", nil
	if p.running == nil {
		p.Engine.ForgetHistory()
	}
	return nil, nil
}
