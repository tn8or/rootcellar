// SPDX-License-Identifier: MPL-2.0

package first

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/tn8or/rootcellar/internal/cli"
)

const code = "aaaa-bbbb-cccc-dddd-eeee-ffff-gggg"

// newFake is the part of fake for a setup without a file.
type newFake struct {
	place  cli.Place
	newErr error
}

func (e *newFake) BegunSetup(context.Context) (cli.NewSetup, error) {
	return cli.NewSetup{Next: "place"}, e.newErr
}
func (e *newFake) SetPlace(_ context.Context, p cli.Place) (cli.NewSetup, error) {
	e.place = p
	return cli.NewSetup{Next: "check", Place: p}, e.newErr
}
func (e *newFake) AskServer(context.Context) (cli.OfferedServer, error) {
	return cli.OfferedServer{Fingerprint: "SHA256:x"}, e.newErr
}
func (e *newFake) ApproveServer(context.Context, string) error { return e.newErr }
func (e *newFake) OwnKey(context.Context) (cli.OwnKey, error) {
	return cli.OwnKey{Line: "ssh-ed25519 AAAA"}, e.newErr
}
func (e *newFake) InstallKey(context.Context, string) error { return e.newErr }
func (e *newFake) CheckPlace(context.Context) (cli.Checked, error) {
	return cli.Checked{HasBackups: true}, e.newErr
}
func (e *newFake) NewCode(context.Context) (cli.NewCode, error) {
	return cli.NewCode{Code: code}, e.newErr
}
func (e *newFake) ConfirmCode(context.Context, string) (cli.Imported, error) {
	return cli.Imported{}, e.newErr
}
func (e *newFake) JoinBackups(context.Context, string) (cli.Imported, error) {
	return cli.Imported{}, e.newErr
}

func TestPlace(t *testing.T) {
	f := newFlow(t)
	f.want("begunSetup", "{}", `"next":"place"`)
	f.want("pickPlace", "{}", `"path":""`)
	f.ChoosePlace = func() (string, error) { return "/Volumes/usb", nil }
	f.want("pickPlace", "{}", `"path":"/Volumes/usb"`)
	// The page cannot name a folder.
	f.want("setPlace", `{"place":{"kind":"folder","path":"/etc"}}`, `"next":"check"`)
	if want := (cli.Place{Kind: "folder", Path: "/Volumes/usb"}); f.engine.place != want {
		t.Errorf("the place is %+v", f.engine.place)
	}
	f.want("setPlace", `{"place":{"kind":"server","host":"example.com","user":"u","port":23,"path":"backup"}}`, `"next":"check"`)
	if want := (cli.Place{Kind: "server", Host: "example.com", User: "u", Port: 23, Path: "backup"}); f.engine.place != want {
		t.Errorf("the place is %+v", f.engine.place)
	}
	f.call("leaveSetup", "{}")
	f.call("setPlace", `{"place":{"kind":"folder","path":"/etc"}}`)
	if f.engine.place.Path != "" {
		t.Errorf("after the person has left, the place is %+v", f.engine.place)
	}
	f.ChoosePlace = func() (string, error) { return "", errors.New("no") }
	f.want("pickPlace", "{}", `"code":"other"`)
}

func TestCopyAndHelp(t *testing.T) {
	f := newFlow(t)
	copied := ""
	f.Copy = func(text string) bool { copied = text; return true }
	f.want("copyText", `{"what":"code"}`, `"code":"other"`)
	f.want("newCode", "{}", code)
	f.want("ownKey", "{}", "ssh-ed25519")
	if got := f.call("copyText", `{"what":"code"}`); strings.Contains(got, "error") || copied != code {
		t.Errorf("copied %q: %s", copied, got)
	}
	f.call("copyText", `{"what":"key"}`)
	if copied != "ssh-ed25519 AAAA" {
		t.Errorf("copied %q", copied)
	}
	f.call("confirmCode", `{"code":"`+code+`"}`)
	f.want("copyText", `{"what":"code"}`, `"code":"other"`) // as it is kept nowhere

	opened := ""
	f.Browse = func(address string) error { opened = address; return nil }
	f.want("openHelp", `{"what":"https://example.com"}`, `"code":"bad-arguments"`)
	if opened != "" {
		t.Errorf("the page opened %s", opened)
	}
	f.call("openHelp", `{"what":"keys"}`)
	if !strings.HasPrefix(opened, "https://docs.hetzner.com/") {
		t.Errorf("opened %q", opened)
	}
	f.Browse = func(string) error { return errors.New("no") }
	f.want("openHelp", `{"what":"keys"}`, "https://docs.hetzner.com/")
}

// The last page must know if there is a setup file to delete, also after the app was closed.
func TestOwnSetup(t *testing.T) {
	for _, finish := range []string{"confirmCode", "joinBackups"} {
		f := newFlow(t)
		f.want("placed", "{}", `"own":false`)
		f.engine.newErr = &cli.AppError{Code: "wrong-code", Text: "no", Do: "again"}
		f.want(finish, `{"code":"x"}`, `"code":"wrong-code"`)
		f.want("placed", "{}", `"own":false`)
		f.engine.newErr = nil
		f.call(finish, `{"code":"x"}`)
		if !f.Active() {
			t.Error("the person is not on the way")
		}
		f.call("leaveSetup", "{}")
		if next := (&Flow{Marker: f.Marker}); !next.isOwn() {
			t.Error("the next start does not know that the setup was made here")
		}
		f.call("finish", "{}")
		if _, err := os.Stat(f.ownMarker()); err == nil {
			t.Error("the marker is left")
		}
		f.call(finish, `{"code":"x"}`)
		f.call("useSetup", "{}")
		f.want("placed", "{}", `"own":false`)
	}
}
