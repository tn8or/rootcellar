// SPDX-License-Identifier: MPL-2.0

// Package folders is what the page about folders and exclude rules can ask for.
package folders

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tn8or/rootcellar/desktop/internal/bridge"
	"github.com/tn8or/rootcellar/desktop/internal/first"
	"github.com/tn8or/rootcellar/internal/cli"
	"github.com/tn8or/rootcellar/internal/config"
)

// Engine does the work. It is a cli.App.
type Engine interface {
	Folders(ctx context.Context) (cli.FolderSettings, error)
	SaveFolders(ctx context.Context, change config.Change, version string) error
	TestMail(ctx context.Context, mail config.MailChange) error
	UseSettings(ctx context.Context) (string, error)
	RunningBackup(ctx context.Context) (string, error)
	NewFolder(ctx context.Context, path string, draft cli.Draft) (cli.PickedFolder, error)
	Within(ctx context.Context, draft cli.Draft) ([]cli.Within, error)
	NewRule(ctx context.Context, rule string, folders []string) ([]cli.Rule, error)
	RuleForPath(ctx context.Context, path string, folders []string) ([]cli.Rule, error)
	Suggestions(ctx context.Context) ([]config.SuggestionGroup, error)
	SaveSuggestions(ctx context.Context, add, shown []string) error
}

// Kind is what the person chooses in the system's dialog.
type Kind int

const (
	Folder Kind = iota // to back up
	File               // to leave out
	Item               // a folder to leave out
)

// Pages is the way from the page to the engine. The fields must be set before it is used.
type Pages struct {
	Engine Engine
	Work   *sync.Mutex                // held while something is done, one thing at a time
	Choose func(Kind) (string, error) // shows the dialog and returns a path, or "" if the person changed their mind
	Quiet  *atomic.Bool               // set while the background job is started again, which is no news
	Tell   func(string)               // tells the person what went wrong when nobody waits for it

	unsaved  atomic.Bool
	waiting  atomic.Int64 // the number of the save that is used after a backup, or 0
	saves    atomic.Int64
	choosing sync.Mutex
	mu       sync.Mutex
	chosen   map[string]bool // the folders that the person has chosen in the dialog
}

// Funcs returns what the page can call.
func (p *Pages) Funcs() map[string]bridge.Func {
	return map[string]bridge.Func{
		"folders":         bridge.Call(p.folders),
		"pickFolder":      bridge.Call(p.pickFolder),
		"within":          bridge.Call(p.within),
		"pickRule":        bridge.Call(p.pickRule),
		"checkRule":       bridge.Call(p.checkRule),
		"saveFolders":     bridge.Call(p.save),
		"testMail":        bridge.Call(p.testMail),
		"unsaved":         bridge.Call(p.setUnsaved),
		"suggestions":     bridge.Call(p.suggestions),
		"saveSuggestions": bridge.Call(p.saveSuggestions),
	}
}

// Unsaved tells whether the page has changes that are not saved, which end with the app.
func (p *Pages) Unsaved() bool { return p.unsaved.Load() }

func (p *Pages) setUnsaved(_ context.Context, args struct{ Changed bool }) (any, error) {
	p.unsaved.Store(args.Changed)
	return nil, nil
}

// Fresh is for when the page was loaded, and has nothing of what the one before it had.
func (p *Pages) Fresh() { p.unsaved.Store(false) }

// Waiting tells whether a change is saved that is used when a backup has ended, which only this
// program does.
func (p *Pages) Waiting() bool { return p.waiting.Load() != 0 }

// work does something that is finished also if the page goes away.
func work[R any](p *Pages, ctx context.Context, do func(context.Context) (R, error)) (R, error) {
	p.Work.Lock()
	defer p.Work.Unlock()
	r, err := do(context.WithoutCancel(ctx))
	if err != nil {
		return r, first.Shown(err)
	}
	return r, nil
}

func (p *Pages) folders(ctx context.Context, _ struct{}) (cli.FolderSettings, error) {
	return work(p, ctx, p.Engine.Folders)
}

// choose returns "" also if a dialog is open already.
func (p *Pages) choose(kind Kind) (string, error) {
	if !p.choosing.TryLock() {
		return "", nil
	}
	defer p.choosing.Unlock()
	path, err := p.Choose(kind)
	if err != nil {
		return "", &bridge.Error{Code: "other", Text: "The window to choose in did not open.", Do: "Try again. If that does not help, quit Rootcellar from its icon and open it again."}
	}
	return path, nil
}

// pickFolder lets the person choose a folder to back up. It returns nil if none was
// chosen.
func (p *Pages) pickFolder(ctx context.Context, args struct{ Draft cli.Draft }) (*cli.PickedFolder, error) {
	path, err := p.choose(Folder)
	if path == "" || err != nil {
		return nil, err
	}
	picked, err := work(p, ctx, func(ctx context.Context) (cli.PickedFolder, error) { return p.Engine.NewFolder(ctx, path, args.Draft) })
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.chosen == nil {
		p.chosen = map[string]bool{}
	}
	p.chosen[picked.Path] = true
	return &picked, nil
}

// within tells which folders are in another one.
func (p *Pages) within(ctx context.Context, args struct{ Draft cli.Draft }) ([]cli.Within, error) {
	return work(p, ctx, func(ctx context.Context) ([]cli.Within, error) { return p.Engine.Within(ctx, args.Draft) })
}

// pickRule lets the person choose a file or a folder to leave out. folders has those that the
// rule is for. It returns nil if nothing was chosen.
func (p *Pages) pickRule(ctx context.Context, args struct {
	Kind    string
	Folders []string
}) ([]cli.Rule, error) {
	kind, ok := map[string]Kind{"file": File, "folder": Item}[args.Kind]
	if !ok {
		return nil, badArguments()
	}
	path, err := p.choose(kind)
	if path == "" || err != nil {
		return nil, err
	}
	return work(p, ctx, func(ctx context.Context) ([]cli.Rule, error) { return p.Engine.RuleForPath(ctx, path, args.Folders) })
}

// checkRule looks at a rule that the person has typed.
func (p *Pages) checkRule(ctx context.Context, args struct {
	Rule    string
	Folders []string
}) ([]cli.Rule, error) {
	return work(p, ctx, func(ctx context.Context) ([]cli.Rule, error) { return p.Engine.NewRule(ctx, args.Rule, args.Folders) })
}

// testMail sends a mail with what is on the page, which need not be saved.
func (p *Pages) testMail(ctx context.Context, args struct{ Mail config.MailChange }) (any, error) {
	return work(p, ctx, func(ctx context.Context) (any, error) { return nil, p.Engine.TestMail(ctx, args.Mail) })
}

// saved is how a change is used: as UseSettings returns it, or "later".
type saved struct {
	State string `json:"state"`
}

// save saves a change. With Use, the background job is started again at once, and otherwise when
// the backup that runs now has ended. The page cannot add a folder that the person has not
// chosen in the dialog: on Windows, the background job can read more than the person.
func (p *Pages) save(ctx context.Context, args struct {
	Change  config.Change
	Version string
	Use     bool
}) (saved, error) {
	p.mu.Lock()
	for _, f := range args.Change.Add {
		if !p.chosen[f.Path] {
			p.mu.Unlock()
			return saved{}, badArguments()
		}
	}
	p.mu.Unlock()
	return p.saveWith(ctx, args.Use, func(ctx context.Context) error { return p.Engine.SaveFolders(ctx, args.Change, args.Version) })
}

// suggestions returns the exclude rules that the person should be asked about.
func (p *Pages) suggestions(ctx context.Context, _ struct{}) ([]config.SuggestionGroup, error) {
	return work(p, ctx, p.Engine.Suggestions)
}

// saveSuggestions saves what the person has answered about the rules in Shown. Nobody is asked
// about a backup that runs, so what is added is used after that. State is "" if nothing is.
func (p *Pages) saveSuggestions(ctx context.Context, args struct{ Add, Shown []string }) (saved, error) {
	write := func(ctx context.Context) error { return p.Engine.SaveSuggestions(ctx, args.Add, args.Shown) }
	if len(args.Add) == 0 {
		return work(p, ctx, func(ctx context.Context) (saved, error) { return saved{}, write(ctx) })
	}
	return p.saveWith(ctx, false, write)
}

// saveWith does what save says, with write for the saving.
func (p *Pages) saveWith(ctx context.Context, use bool, write func(context.Context) error) (saved, error) {
	return work(p, ctx, func(ctx context.Context) (saved, error) {
		running := ""
		if !use {
			var err error
			if running, err = p.Engine.RunningBackup(ctx); err != nil {
				return saved{}, err
			}
		}
		if running == "" { // from now on, as older settings are used until the end
			p.Quiet.Store(true)
			defer p.Quiet.Store(false)
		}
		if err := write(ctx); err != nil {
			return saved{}, err
		}
		number := p.saves.Add(1)
		if running != "" {
			p.waiting.Store(number)
			go p.useAfter(running, number)
			return saved{"later"}, nil
		}
		p.waiting.Store(0)
		state, err := p.Engine.UseSettings(ctx)
		return saved{state}, err
	})
}

const (
	lookEvery = 5 * time.Second
	giveUp    = 100 // how many times nobody can say if the backup still runs
)

// useAfter uses what was saved when the backup has ended, unless something was saved after that.
func (p *Pages) useAfter(backup string, number int64) {
	for failed := 0; ; {
		time.Sleep(lookEvery)
		if p.waiting.Load() != number {
			return
		}
		now, err := p.Engine.RunningBackup(context.Background())
		if err == nil && now != backup {
			break
		}
		if err == nil {
			failed = 0
		} else if failed++; failed == giveUp {
			slog.Warn("the changes are not used by themselves", "error", err)
			p.waiting.CompareAndSwap(number, 0)
			return
		}
	}
	p.Work.Lock()
	defer p.Work.Unlock()
	if p.waiting.Load() != number {
		return
	}
	defer p.waiting.Store(0)
	p.Quiet.Store(true)
	defer p.Quiet.Store(false)
	if _, err := p.Engine.UseSettings(context.Background()); err != nil {
		e := cli.Explain(err)
		p.Tell(strings.TrimSpace(e.Text + " " + e.Do))
	}
}

func badArguments() error {
	return &bridge.Error{Code: "bad-arguments", Text: "The window asked for something that there is not."}
}
