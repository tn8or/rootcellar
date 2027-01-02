// SPDX-License-Identifier: MPL-2.0

package first

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/tn8or/rootcellar/desktop/internal/bridge"
	"github.com/tn8or/rootcellar/internal/cli"
)

// NewEngine is the part of Engine for a setup without a file.
type NewEngine interface {
	BegunSetup(ctx context.Context) (cli.NewSetup, error)
	SetPlace(ctx context.Context, p cli.Place) (cli.NewSetup, error)
	AskServer(ctx context.Context) (cli.OfferedServer, error)
	ApproveServer(ctx context.Context, fingerprint string) error
	OwnKey(ctx context.Context) (cli.OwnKey, error)
	InstallKey(ctx context.Context, password string) error
	CheckPlace(ctx context.Context) (cli.Checked, error)
	NewCode(ctx context.Context) (cli.NewCode, error)
	ConfirmCode(ctx context.Context, typed string) (cli.Imported, error)
	JoinBackups(ctx context.Context, typed string) (cli.Imported, error)
}

// helpPages are the pages in the person's browser that the setup can open. The page here can
// only name one of them, and not an address.
var helpPages = map[string]string{
	"fingerprints": "https://docs.hetzner.com/storage/storage-box/general",
	"keys":         "https://docs.hetzner.com/storage/storage-box/ssh-keys/add-ssh-keys/",
	"accessKeys":   "https://developers.cloudflare.com/r2/api/tokens/",
}

func (f *Flow) newFuncs() map[string]bridge.Func {
	return map[string]bridge.Func{
		"begunSetup":    bridge.Call(f.begunSetup),
		"pickPlace":     bridge.Call(f.pickPlace),
		"setPlace":      bridge.Call(f.setPlace),
		"askServer":     bridge.Call(f.askServer),
		"approveServer": bridge.Call(f.approveServer),
		"ownKey":        bridge.Call(f.ownKey),
		"installKey":    bridge.Call(f.installKey),
		"checkPlace":    bridge.Call(f.checkPlace),
		"newCode":       bridge.Call(f.newCode),
		"confirmCode":   bridge.Call(f.confirmCode),
		"joinBackups":   bridge.Call(f.joinBackups),
		"copyText":      bridge.Call(f.copyText),
		"openHelp":      bridge.Call(f.openHelp),
	}
}

// step does something that can be cancelled and done again.
func step[R any](f *Flow, do func(context.Context) (R, error)) (r R, err error) {
	f.active.Store(true)
	err = f.cancellable(func(ctx context.Context) error {
		r, err = do(ctx)
		return err
	})
	return r, err
}

func (f *Flow) begunSetup(context.Context, struct{}) (cli.NewSetup, error) {
	return step(f, f.Engine.BegunSetup)
}

// place is a folder for the page.
type place struct {
	Path string `json:"path"` // "" if none was chosen
}

// pickPlace lets the person choose a folder for the backups. Go remembers it, and the page can
// not name another one.
func (f *Flow) pickPlace(context.Context, struct{}) (place, error) {
	if !f.choosing.TryLock() {
		return place{}, nil // the dialog is open
	}
	defer f.choosing.Unlock()
	path, err := f.ChoosePlace()
	if err != nil {
		return place{}, &bridge.Error{Code: "other", Text: "The window to choose in did not open.", Do: "Try again. If that does not help, quit Rootcellar from its icon and open it again."}
	}
	if path != "" {
		f.mu.Lock()
		f.folder = path
		f.mu.Unlock()
	}
	return place{path}, nil
}

func (f *Flow) setPlace(_ context.Context, args struct{ Place cli.Place }) (cli.NewSetup, error) {
	p := args.Place
	if p.Kind == "folder" {
		f.mu.Lock()
		p = cli.Place{Kind: p.Kind, Path: f.folder}
		f.mu.Unlock()
	}
	return step(f, func(ctx context.Context) (cli.NewSetup, error) { return f.Engine.SetPlace(ctx, p) })
}

func (f *Flow) askServer(context.Context, struct{}) (cli.OfferedServer, error) {
	return step(f, f.Engine.AskServer)
}

func (f *Flow) approveServer(_ context.Context, args struct{ Fingerprint string }) (any, error) {
	return step(f, func(ctx context.Context) (any, error) { return nil, f.Engine.ApproveServer(ctx, args.Fingerprint) })
}

func (f *Flow) ownKey(context.Context, struct{}) (cli.OwnKey, error) {
	key, err := step(f, f.Engine.OwnKey)
	f.remember("key", key.Line)
	return key, err
}

func (f *Flow) installKey(_ context.Context, args struct{ Password string }) (any, error) {
	return step(f, func(ctx context.Context) (any, error) { return nil, f.Engine.InstallKey(ctx, args.Password) })
}

func (f *Flow) checkPlace(context.Context, struct{}) (cli.Checked, error) {
	return step(f, f.Engine.CheckPlace)
}

func (f *Flow) newCode(context.Context, struct{}) (cli.NewCode, error) {
	code, err := step(f, f.Engine.NewCode)
	f.remember("code", code.Code)
	return code, err
}

func (f *Flow) confirmCode(_ context.Context, args struct{ Code string }) (cli.Imported, error) {
	return f.finished(step(f, func(ctx context.Context) (cli.Imported, error) { return f.Engine.ConfirmCode(ctx, args.Code) }))
}

func (f *Flow) joinBackups(_ context.Context, args struct{ Code string }) (cli.Imported, error) {
	return f.finished(step(f, func(ctx context.Context) (cli.Imported, error) { return f.Engine.JoinBackups(ctx, args.Code) }))
}

func (f *Flow) finished(i cli.Imported, err error) (cli.Imported, error) {
	if err == nil {
		f.remember("code", "")
		f.markOwn(true)
	}
	return i, err
}

// ownMarker is a file that is there while the setup that is not started yet has no setup file
// behind it, so that the last page does not talk of one.
func (f *Flow) ownMarker() string { return f.Marker + ".own" }

func (f *Flow) markOwn(own bool) {
	var err error
	if own {
		if err = os.MkdirAll(filepath.Dir(f.ownMarker()), 0o700); err == nil {
			err = os.WriteFile(f.ownMarker(), nil, 0o600)
		}
	} else if err = os.Remove(f.ownMarker()); errors.Is(err, fs.ErrNotExist) {
		err = nil
	}
	if err != nil {
		slog.Warn("the last page of the setup may talk of a setup file", "error", err)
	}
}

func (f *Flow) isOwn() bool {
	_, err := os.Stat(f.ownMarker())
	return err == nil
}

// remember keeps what the page can ask to copy.
func (f *Flow) remember(what, text string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.texts == nil {
		f.texts = map[string]string{}
	}
	f.texts[what] = text
}

// copyText puts the key or the code on the clipboard. The page cannot give a text of its own.
func (f *Flow) copyText(_ context.Context, args struct{ What string }) (any, error) {
	f.mu.Lock()
	text := f.texts[args.What]
	f.mu.Unlock()
	if text == "" || !f.Copy(text) {
		return nil, &bridge.Error{Code: "other", Text: "It could not be copied.", Do: "Mark the text and copy it yourself."}
	}
	return nil, nil
}

func (f *Flow) openHelp(_ context.Context, args struct{ What string }) (any, error) {
	address, ok := helpPages[args.What]
	if !ok {
		return nil, &bridge.Error{Code: "bad-arguments", Text: "The window asked for something that there is not."}
	}
	if err := f.Browse(address); err != nil {
		return nil, &bridge.Error{Code: "other", Text: "Your browser did not open.", Do: "Open this page yourself: " + address}
	}
	return nil, nil
}
