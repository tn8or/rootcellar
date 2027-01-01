// SPDX-License-Identifier: MPL-2.0

// Package folders is what the page about folders and exclude rules can ask for.
package folders

import (
	"context"
	"sync"
	"sync/atomic"

	"github.com/tn8or/rootcellar/desktop/internal/bridge"
	"github.com/tn8or/rootcellar/desktop/internal/first"
	"github.com/tn8or/rootcellar/internal/cli"
	"github.com/tn8or/rootcellar/internal/config"
)

// Engine does the work. It is a cli.App.
type Engine interface {
	Folders(ctx context.Context) (cli.FolderSettings, error)
	SaveFolders(ctx context.Context, change config.Change, version string) error
	UseSettings(ctx context.Context) (string, error)
	NewFolder(ctx context.Context, path string, there []string) (cli.PickedFolder, error)
	NewRule(ctx context.Context, rule string, folders []string) (cli.Rule, error)
	RuleForPath(ctx context.Context, path string, folders []string) (cli.Rule, error)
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

	choosing sync.Mutex
	mu       sync.Mutex
	chosen   map[string]bool // the folders that the person has chosen in the dialog
}

// Funcs returns what the page can call.
func (p *Pages) Funcs() map[string]bridge.Func {
	return map[string]bridge.Func{
		"folders":     bridge.Call(p.folders),
		"pickFolder":  bridge.Call(p.pickFolder),
		"pickRule":    bridge.Call(p.pickRule),
		"checkRule":   bridge.Call(p.checkRule),
		"saveFolders": bridge.Call(p.save),
	}
}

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

// pickFolder lets the person choose a folder to back up. there has those on the page. It
// returns nil if none was chosen.
func (p *Pages) pickFolder(ctx context.Context, args struct{ There []string }) (*cli.PickedFolder, error) {
	path, err := p.choose(Folder)
	if path == "" || err != nil {
		return nil, err
	}
	picked, err := work(p, ctx, func(ctx context.Context) (cli.PickedFolder, error) { return p.Engine.NewFolder(ctx, path, args.There) })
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

// pickRule lets the person choose a file or a folder to leave out. folders has those that the
// rule is for. It returns nil if nothing was chosen.
func (p *Pages) pickRule(ctx context.Context, args struct {
	Kind    string
	Folders []string
}) (*cli.Rule, error) {
	kind, ok := map[string]Kind{"file": File, "folder": Item}[args.Kind]
	if !ok {
		return nil, badArguments()
	}
	path, err := p.choose(kind)
	if path == "" || err != nil {
		return nil, err
	}
	rule, err := work(p, ctx, func(ctx context.Context) (cli.Rule, error) { return p.Engine.RuleForPath(ctx, path, args.Folders) })
	if err != nil {
		return nil, err
	}
	return &rule, nil
}

// checkRule looks at a rule that the person has typed.
func (p *Pages) checkRule(ctx context.Context, args struct {
	Rule    string
	Folders []string
}) (cli.Rule, error) {
	return work(p, ctx, func(ctx context.Context) (cli.Rule, error) { return p.Engine.NewRule(ctx, args.Rule, args.Folders) })
}

// saved is how a change is used: as UseSettings returns it, or "later".
type saved struct {
	State string `json:"state"`
}

// save saves a change, and with Use, starts the background job again. The page cannot add a
// folder that the person has not chosen in the dialog: on Windows, the background job can read
// more than the person.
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
	return work(p, ctx, func(ctx context.Context) (saved, error) {
		if args.Use { // from now on, as older settings are used until the end
			p.Quiet.Store(true)
			defer p.Quiet.Store(false)
		}
		if err := p.Engine.SaveFolders(ctx, args.Change, args.Version); err != nil {
			return saved{}, err
		}
		if !args.Use {
			return saved{"later"}, nil
		}
		state, err := p.Engine.UseSettings(ctx)
		return saved{state}, err
	})
}

func badArguments() error {
	return &bridge.Error{Code: "bad-arguments", Text: "The window asked for something that there is not."}
}
