// SPDX-License-Identifier: MPL-2.0

package folders

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/tn8or/rootcellar/desktop/internal/bridge"
	"github.com/tn8or/rootcellar/internal/cli"
	"github.com/tn8or/rootcellar/internal/config"
)

type fake struct {
	pages             *Pages
	t                 *testing.T
	did               []string
	quiet, savedQuiet bool
	saveErr           error
	useErr            error
	change            config.Change
}

func (e *fake) note(what string) {
	if e.pages.Work.TryLock() {
		e.t.Errorf("%s: the app could end now", what)
		e.pages.Work.Unlock()
	}
	e.did = append(e.did, what)
}

func (e *fake) Folders(context.Context) (cli.FolderSettings, error) {
	e.note("folders")
	return cli.FolderSettings{Version: "v1"}, nil
}
func (e *fake) SaveFolders(_ context.Context, c config.Change, version string) error {
	e.note("save " + version)
	e.change, e.savedQuiet = c, e.pages.Quiet.Load()
	return e.saveErr
}
func (e *fake) UseSettings(ctx context.Context) (string, error) {
	e.note("use")
	e.quiet = e.pages.Quiet.Load()
	return "used", errors.Join(ctx.Err(), e.useErr)
}
func (e *fake) NewFolder(_ context.Context, path string, there []string) (cli.PickedFolder, error) {
	e.note("new " + path + " beside " + strings.Join(there, ","))
	return cli.PickedFolder{Path: "~" + path, Full: path}, nil
}
func (e *fake) NewRule(_ context.Context, rule string, folders []string) (cli.Rule, error) {
	e.note("rule " + rule + " for " + strings.Join(folders, ","))
	return cli.Rule{Rule: rule}, nil
}
func (e *fake) RuleForPath(_ context.Context, path string, _ []string) (cli.Rule, error) {
	e.note("leave out " + path)
	return cli.Rule{Rule: path}, nil
}

func newPages(t *testing.T) (*fake, func(name, args string, parts ...string)) {
	e := &fake{t: t}
	e.pages = &Pages{Engine: e, Work: &sync.Mutex{}, Quiet: &atomic.Bool{}, Choose: func(kind Kind) (string, error) {
		if !e.pages.Work.TryLock() {
			t.Error("a dialog that is open keeps the app from ending")
		} else {
			e.pages.Work.Unlock()
		}
		return map[Kind]string{File: "/f", Folder: "/d", Item: ""}[kind], nil
	}}
	b := bridge.New(e.pages.Funcs())
	return e, func(name, args string, parts ...string) {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "/bridge", strings.NewReader(`{"name":"`+name+`","args":`+args+`}`))
		r.Header.Set("Content-Type", "application/json")
		ctx, stop := context.WithCancel(t.Context())
		stop() // the page has gone away, and what is begun is finished
		w := httptest.NewRecorder()
		b.ServeHTTP(w, r.WithContext(ctx))
		if !json.Valid(w.Body.Bytes()) {
			t.Fatalf("%s: %d %s", name, w.Code, w.Body)
		}
		for _, part := range parts {
			if !strings.Contains(w.Body.String(), part) {
				t.Errorf("%s: no %s in %s", name, part, w.Body)
			}
		}
	}
}

func TestPages(t *testing.T) {
	e, want := newPages(t)
	want("folders", "{}", `"version":"v1"`)
	want("pickFolder", `{"there":["/a"]}`, `"path":"~/d"`)
	want("pickRule", `{"kind":"file","folders":["/a"]}`, `"rule":"/f"`)
	want("pickRule", `{"kind":"folder","folders":["/a"]}`, `"result":null`) // the person has changed their mind
	want("pickRule", `{"kind":"other","folders":[]}`, `"code":"bad-arguments"`)
	want("checkRule", `{"rule":"*.iso","folders":["/a","/b"]}`, `"rule":"*.iso"`)
	if did := []string{"folders", "new /d beside /a", "leave out /f", "rule *.iso for /a,/b"}; !slices.Equal(e.did, did) {
		t.Errorf("did %q", e.did)
	}
}

func TestSave(t *testing.T) {
	e, want := newPages(t)
	const change = `{"version":"v1","use":true,"change":{"add":[],"remove":["/a"],"every":{"/b":"1h"},"exclude":{"add":["x"],"remove":[]},"excludeIn":{"/b":{"add":[],"remove":["y"]}},"cloudFiles":null}}`
	want("saveFolders", change, `"state":"used"`)
	if !slices.Equal(e.did, []string{"save v1", "use"}) || !e.quiet || !e.savedQuiet || e.pages.Quiet.Load() {
		t.Errorf("did %q, quiet %v", e.did, e.quiet)
	}
	if e.change.Every["/b"] != "1h" || e.change.ExcludeIn["/b"].Remove[0] != "y" || e.change.CloudFiles != nil {
		t.Errorf("%+v", e.change)
	}
	e.did = nil
	want("saveFolders", strings.Replace(change, `"use":true`, `"use":false`, 1), `"state":"later"`)
	if !slices.Equal(e.did, []string{"save v1"}) {
		t.Errorf("did %q", e.did)
	}
	e.did, e.saveErr = nil, &cli.AppError{Code: "changed", Text: "no", Do: "again"}
	want("saveFolders", change, `"code":"changed"`, `"do":"again"`)
	if len(e.did) != 1 {
		t.Errorf("after an error: %q", e.did)
	}
	e.saveErr, e.useErr = nil, &cli.AppError{Code: "not-started", Text: "no"}
	want("saveFolders", change, `"code":"not-started"`)
}

// The page cannot name a folder that the person has not chosen in the dialog.
func TestSaveOnlyWhatWasChosen(t *testing.T) {
	e, want := newPages(t)
	const change = `{"version":"v1","use":true,"change":{"add":[{"path":"~/d","every":"24h","exclude":[]}]}}`
	want("saveFolders", change, `"code":"bad-arguments"`)
	if len(e.did) > 0 {
		t.Errorf("did %q", e.did)
	}
	want("pickFolder", `{"there":[]}`, `"path":"~/d"`)
	want("saveFolders", change, `"state":"used"`)
}

func TestNoDialog(t *testing.T) {
	e, want := newPages(t)
	e.pages.Choose = func(Kind) (string, error) { return "", errors.New("no window") }
	want("pickFolder", `{"there":[]}`, "did not open")
	want("pickRule", `{"kind":"file","folders":[]}`, "did not open")
}
