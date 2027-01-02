// SPDX-License-Identifier: MPL-2.0

// Package first is the first start, with a prepared file or without: what the pages for it can
// ask for.
package first

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tn8or/rootcellar/desktop/internal/bridge"
	"github.com/tn8or/rootcellar/internal/cli"
)

// Engine does the work. It is a cli.App.
type Engine interface {
	NewEngine
	OpenSetupFile(ctx context.Context, f cli.SetupFile, password string) (cli.Preview, error)
	ForgetSetup()
	UseSetup(ctx context.Context) (cli.Imported, error)
	ResumeSetup(ctx context.Context) (cli.Imported, error)
	Install(ctx context.Context) (cli.Installed, error)
	Replace(ctx context.Context) (cli.Installed, error)
	Keep(ctx context.Context) (cli.Installed, error)
	HasJob(ctx context.Context) (bool, error)
	Places(ctx context.Context) (cli.Places, error)
	Access(ctx context.Context, again bool) (cli.Access, error)
	OpenAccessSettings() error
	GoOnWithoutAccess() error
}

// Flow is the way through the pages. The fields must be set before it is used.
type Flow struct {
	Engine Engine
	Work   *sync.Mutex            // held while something is done, one thing at a time
	Choose func() (string, error) // shows the system's dialog and returns a path, or "" if the person changed their mind
	// ChoosePlace is Choose for the folder where the backups go.
	ChoosePlace func() (string, error)
	Copy        func(text string) bool     // puts text on the clipboard
	Browse      func(address string) error // opens a page in the person's browser
	// Restart makes app the one that runs in place of this program, if it is another one. It
	// tells whether it does. The program ends soon after that.
	Restart func(app string) bool
	Quiet   *atomic.Bool // set while the background job is started again, which is no news
	// Marker is a file that is there from the install until the person has seen the last page.
	// It has what was replaced.
	Marker string

	choosing sync.Mutex
	mu       sync.Mutex
	file     cli.SetupFile      // that the person has chosen
	folder   string             // for the backups, that the person has chosen
	texts    map[string]string  // what copyText can copy
	away     *time.Timer        // while the window is hidden, or nil
	stop     context.CancelFunc // ends what can be cancelled and is being done, or nil
	active   atomic.Bool
}

// Funcs returns what the page can call.
func (f *Flow) Funcs() map[string]bridge.Func {
	funcs := f.newFuncs()
	maps.Copy(funcs, map[string]bridge.Func{
		"chooseFile":    bridge.Call(f.chooseFile),
		"dropFile":      bridge.Call(f.dropFile),
		"openSetup":     bridge.Call(f.openSetup),
		"useSetup":      bridge.Call(f.useSetup),
		"resumeSetup":   bridge.Call(f.resumeSetup),
		"install":       bridge.Call(f.install),
		"placed":        bridge.Call(f.placed),
		"forgetOpened":  bridge.Call(f.forgetOpened),
		"cancel":        bridge.Call(f.cancel),
		"access":        bridge.Call(f.access),
		"openAccess":    bridge.Call(f.openAccess),
		"withoutAccess": bridge.Call(f.withoutAccess),
		"leaveSetup":    bridge.Call(f.leave),
		"finish":        bridge.Call(f.finish),
	})
	return funcs
}

// Active tells whether the person is on the way through the pages. What changes meanwhile
// is no news.
func (f *Flow) Active() bool { return f.active.Load() }

// Unfinished tells whether the app ended between the install and the last page.
func (f *Flow) Unfinished() bool {
	if _, err := os.Stat(f.Marker); err != nil {
		return false
	}
	if f.Active() {
		return true
	}
	has, err := f.Engine.HasJob(context.Background())
	if err != nil {
		slog.Warn("it is not known if the setup was finished", "error", err)
		return false
	}
	if !has { // it ended before the install did, and the state offers to install
		f.removeMarker()
	}
	return has
}

func (f *Flow) removeMarker() {
	if err := os.Remove(f.Marker); err != nil && !errors.Is(err, fs.ErrNotExist) {
		slog.Warn("the last page of the setup will be shown again", "error", err)
	}
}

// Away is for when the window is hidden, or shown again.
func (f *Flow) Away(away bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.away != nil {
		f.away.Stop()
		f.away = nil
	}
	if away {
		f.away = time.AfterFunc(forgetAfter, f.forget)
	}
}

// forgetAfter is how long what a password has opened is kept while nobody can see the window.
// setup.js has the same.
const forgetAfter = 5 * time.Minute

// forget removes what a password has opened, with the keys to the backups. What is being
// done ends first.
func (f *Flow) forget() {
	f.Work.Lock()
	defer f.Work.Unlock()
	f.Engine.ForgetSetup()
}

func (f *Flow) forgetOpened(context.Context, struct{}) (any, error) {
	f.forget()
	return nil, nil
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
		f.markOwn(false)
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

// replaced is what an install has put in place of what, in words.
type replaced struct {
	Version string `json:"version"`
	Before  string `json:"before"`
}

// placed tells the page where the app is, and what the install has replaced.
func (f *Flow) placed(ctx context.Context, _ struct{}) (any, error) {
	p, err := f.Engine.Places(ctx)
	if err != nil {
		return nil, Shown(err)
	}
	var r replaced
	if b, err := os.ReadFile(f.Marker); err == nil {
		_ = json.Unmarshal(b, &r) // it is empty if the app ended too early
	}
	return struct {
		cli.Places
		replaced
		Own bool `json:"own"` // the setup was made here, and there is no file to delete
	}{p, r, f.isOwn()}, nil
}

// mark writes the marker. Without it, only the last page is not shown again after a restart.
func (f *Flow) mark(r replaced) {
	b, err := json.Marshal(r)
	if err == nil {
		err = os.MkdirAll(filepath.Dir(f.Marker), 0o700)
	}
	if err == nil {
		err = os.WriteFile(f.Marker, b, 0o600)
	}
	if err != nil {
		slog.Warn("the last page of the setup will not be shown after a restart", "error", err)
	}
}

// install is finished also if the page goes away or the app is about to end.
// Newer is "keep" or "replace" if a newer version is installed and the person has chosen.
// Update is set when the backups run already, from an older version. Then the pages for the
// first start do not go on after it.
func (f *Flow) install(_ context.Context, args struct {
	Newer  string
	Update bool
}) (installed, error) {
	do := map[string]func(context.Context) (cli.Installed, error){"": f.Engine.Install, "keep": f.Engine.Keep, "replace": f.Engine.Replace}[args.Newer]
	if do == nil {
		return installed{}, &bridge.Error{Code: "bad-arguments", Text: "The window asked for something that there is not."}
	}
	if args.Update {
		f.Work.Lock()
		defer f.Work.Unlock()
		f.Quiet.Store(true)
		defer f.Quiet.Store(false)
		done, err := do(context.Background())
		return f.opened(done, err)
	}
	f.active.Store(true)
	f.Work.Lock()
	defer f.Work.Unlock()
	// The marker is there first, as the computer can be turned off at any time after the job
	// was installed. Unfinished looks if it was.
	_, err := os.Stat(f.Marker)
	before := err == nil
	had, _ := f.Engine.HasJob(context.Background())
	if !before {
		f.mark(replaced{})
	}
	done, err := do(context.Background())
	if err != nil || done.State == "kept" {
		// A job from before says nothing, but one that does not start is the new one.
		e := (*cli.AppError)(nil)
		isNew := !had || errors.As(err, &e) && e.Code == "does-not-start"
		if has, asked := f.Engine.HasJob(context.Background()); !before && asked == nil && !(has && isNew) {
			f.removeMarker() // as nothing was installed
		}
	} else {
		f.mark(replaced{done.Version, done.Before})
	}
	return f.opened(done, err)
}

// opened is the answer about an install. On a Mac, it opens the app that was installed.
func (f *Flow) opened(done cli.Installed, err error) (installed, error) {
	if err != nil {
		return installed{}, Shown(err)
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

// Access is Engine.Access. It may start the background job again. That is always done to its end,
// but Cancel ends the wait for what the job finds. macOS offers to quit the app and open it again
// just when the access is given, and does not open one that says that it must wait.
func (f *Flow) Access(again bool) (a cli.Access, err error) {
	err = f.cancellable(func(ctx context.Context) error {
		f.Quiet.Store(true)
		defer f.Quiet.Store(false)
		a, err = f.Engine.Access(ctx, again)
		return err
	})
	return a, err
}

// withoutAccess is for when the person does not want to give the access.
func (f *Flow) withoutAccess(context.Context, struct{}) (any, error) {
	if err := f.Engine.GoOnWithoutAccess(); err != nil {
		return nil, Shown(err)
	}
	return nil, nil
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
	f.file, f.folder, f.texts = cli.SetupFile{}, "", nil
	return nil, nil
}

// finish is for when the person has seen the last page.
func (f *Flow) finish(context.Context, struct{}) (any, error) {
	f.active.Store(false)
	f.removeMarker()
	f.markOwn(false)
	return nil, nil
}

// Shown is err for the page.
func Shown(err error) error {
	e := cli.Explain(err)
	return &bridge.Error{Code: e.Code, Text: e.Text, Do: e.Do}
}
