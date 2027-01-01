// SPDX-License-Identifier: MPL-2.0

// Package first is the first start with a prepared file: what the pages for it can ask for.
package first

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"

	"github.com/tn8or/rootcellar/desktop/internal/bridge"
	"github.com/tn8or/rootcellar/internal/cli"
)

// Engine does the work. It is a cli.App.
type Engine interface {
	OpenSetupFile(ctx context.Context, f cli.SetupFile, password string) (cli.Preview, error)
	ForgetSetup()
	UseSetup(ctx context.Context) (cli.Imported, error)
	ResumeSetup(ctx context.Context) (cli.Imported, error)
	Install(ctx context.Context) (cli.Installed, error)
	Access(ctx context.Context, again bool) (cli.Access, error)
	OpenAccessSettings() error
}

// Flow is the way through the pages. The fields must be set before it is used.
type Flow struct {
	Engine Engine
	Work   *sync.Mutex            // held while something is done, one thing at a time
	Choose func() (string, error) // shows the system's dialog and returns a path, or "" if the person changed their mind
	// Restart makes app the one that runs in place of this program, if it is another one. It
	// tells whether it does. The program ends soon after that.
	Restart func(app string) bool
	Quiet   *atomic.Bool // set while the background job is started again, which is no news
	// Marker is a file that is there from the install until the person has seen the last page.
	Marker string

	choosing sync.Mutex
	mu       sync.Mutex
	file     cli.SetupFile      // that the person has chosen
	stop     context.CancelFunc // ends what can be cancelled and is being done, or nil
	active   atomic.Bool
}

// Funcs returns what the page can call.
func (f *Flow) Funcs() map[string]bridge.Func {
	return map[string]bridge.Func{
		"chooseFile":  bridge.Call(f.chooseFile),
		"dropFile":    bridge.Call(f.dropFile),
		"openSetup":   bridge.Call(f.openSetup),
		"useSetup":    bridge.Call(f.useSetup),
		"resumeSetup": bridge.Call(f.resumeSetup),
		"install":     bridge.Call(f.install),
		"cancel":      bridge.Call(f.cancel),
		"access":      bridge.Call(f.access),
		"openAccess":  bridge.Call(f.openAccess),
		"leaveSetup":  bridge.Call(f.leave),
		"finish":      bridge.Call(f.finish),
	}
}

// Active tells whether the person is on the way through the pages. What changes meanwhile
// is no news.
func (f *Flow) Active() bool { return f.active.Load() }

// Unfinished tells whether the app ended between the install and the last page.
func (f *Flow) Unfinished() bool {
	_, err := os.Stat(f.Marker)
	return err == nil
}

// chosen is a file for the page. Without a name, none was chosen.
type chosen struct {
	Name string `json:"name"`
}

// chooseFile lets the person choose a file. The page gets its name, and not its path. It
// cannot say which file it wants, as it would have to be trusted for that.
func (f *Flow) chooseFile(context.Context, struct{}) (chosen, error) {
	if !f.choosing.TryLock() {
		return chosen{}, nil // the dialog is open
	}
	defer f.choosing.Unlock()
	path, err := f.Choose()
	if err != nil {
		return chosen{}, &bridge.Error{Code: "other", Text: "The window to choose a file did not open.", Do: "Drag the file to this window instead."}
	}
	if path == "" {
		return chosen{}, nil
	}
	file, err := cli.ReadSetupFile(path)
	return f.take(file, err)
}

// dropFile is for a file that was dropped on the window. The page can read that, and no
// other one, and sends what is in it. It is encrypted.
func (f *Flow) dropFile(_ context.Context, args struct{ Name, Text string }) (chosen, error) {
	file, err := cli.NewSetupFile(args.Name, args.Text)
	return f.take(file, err)
}

func (f *Flow) take(file cli.SetupFile, err error) (chosen, error) {
	if err != nil {
		return chosen{}, Shown(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.file = file
	return chosen{file.Name}, nil
}

func (f *Flow) openSetup(_ context.Context, args struct{ Password string }) (p cli.Preview, err error) {
	f.mu.Lock()
	file := f.file
	f.mu.Unlock()
	err = f.cancellable(func(ctx context.Context) error {
		p, err = f.Engine.OpenSetupFile(ctx, file, args.Password)
		return err
	})
	return p, err
}

func (f *Flow) useSetup(context.Context, struct{}) (i cli.Imported, err error) {
	f.active.Store(true)
	err = f.cancellable(func(ctx context.Context) error {
		i, err = f.Engine.UseSetup(ctx)
		return err
	})
	if err == nil {
		f.mu.Lock()
		f.file = cli.SetupFile{}
		f.mu.Unlock()
	}
	return i, err
}

func (f *Flow) resumeSetup(context.Context, struct{}) (i cli.Imported, err error) {
	f.active.Store(true)
	err = f.cancellable(func(ctx context.Context) error {
		i, err = f.Engine.ResumeSetup(ctx)
		return err
	})
	return i, err
}

// installed is a cli.Installed for the page.
type installed struct {
	cli.Installed
	Restarts bool `json:"restarts"` // the app opens again in its new place, and goes on there
}

// install is finished also if the page goes away or the app is about to end.
func (f *Flow) install(context.Context, struct{}) (installed, error) {
	f.active.Store(true)
	f.Work.Lock()
	defer f.Work.Unlock()
	done, err := f.Engine.Install(context.Background())
	if err != nil {
		return installed{}, Shown(err)
	}
	// Without it, only the last page is not shown again after a restart.
	err = os.MkdirAll(filepath.Dir(f.Marker), 0o700)
	if err == nil {
		err = os.WriteFile(f.Marker, nil, 0o600)
	}
	if err != nil {
		slog.Warn("the last page of the setup will not be shown after a restart", "error", err)
	}
	return installed{done, done.App != "" && f.Restart(done.App)}, nil
}

// cancellable does something that can be stopped at any time without harm.
func (f *Flow) cancellable(do func(context.Context) error) error {
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	f.Work.Lock()
	defer f.Work.Unlock()
	f.mu.Lock()
	f.stop = stop
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		f.stop = nil
		f.mu.Unlock()
	}()
	if err := do(ctx); err != nil {
		return Shown(err)
	}
	return nil
}

// Cancel stops what can be stopped. What was asked for then ends with an error.
func (f *Flow) Cancel() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.stop != nil {
		f.stop()
	}
}

func (f *Flow) cancel(context.Context, struct{}) (any, error) {
	f.Cancel()
	return nil, nil
}

// access is asked again and again while the person is in System Settings.
func (f *Flow) access(_ context.Context, args struct{ Again bool }) (cli.Access, error) {
	return f.Access(args.Again)
}

// Access is Engine.Access. It may start the background job again.
func (f *Flow) Access(again bool) (cli.Access, error) {
	f.Work.Lock()
	defer f.Work.Unlock()
	f.Quiet.Store(true)
	defer f.Quiet.Store(false)
	a, err := f.Engine.Access(context.Background(), again)
	if err != nil {
		return a, Shown(err)
	}
	return a, nil
}

func (f *Flow) openAccess(context.Context, struct{}) (any, error) {
	if err := f.Engine.OpenAccessSettings(); err != nil {
		return nil, Shown(err)
	}
	return nil, nil
}

// leave is for when the person goes back to the first page or to the status.
func (f *Flow) leave(context.Context, struct{}) (any, error) {
	f.active.Store(false)
	f.Cancel()
	f.Work.Lock()
	defer f.Work.Unlock()
	f.Engine.ForgetSetup()
	f.mu.Lock()
	defer f.mu.Unlock()
	f.file = cli.SetupFile{}
	return nil, nil
}

// finish is for when the person has seen the last page.
func (f *Flow) finish(context.Context, struct{}) (any, error) {
	f.active.Store(false)
	if err := os.Remove(f.Marker); err != nil && !errors.Is(err, fs.ErrNotExist) {
		slog.Warn("the last page of the setup will be shown again", "error", err)
	}
	return nil, nil
}

// Shown is err for the page.
func Shown(err error) error {
	e := cli.Explain(err)
	return &bridge.Error{Code: e.Code, Text: e.Text, Do: e.Do}
}
