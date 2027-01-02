// SPDX-License-Identifier: MPL-2.0

package folders

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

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

	mu         sync.Mutex // as useAfter looks at these while the test goes on
	running    string     // the backup that runs
	runningErr error
}

func (e *fake) runs(backup string, err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.running, e.runningErr = backup, err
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
func (e *fake) TestMail(_ context.Context, m config.MailChange) error {
	e.note("mail to " + m.To)
	return e.saveErr
}
func (e *fake) RunningBackup(context.Context) (string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.running, e.runningErr
}
func (e *fake) Within(_ context.Context, d cli.Draft) ([]cli.Within, error) {
	e.note("within " + d.Folders[0].Path)
	return []cli.Within{{Path: d.Folders[0].Path, In: "/a", LeftOut: true}}, nil
}
func (e *fake) UseSettings(ctx context.Context) (string, error) {
	e.note("use")
	e.quiet = e.pages.Quiet.Load()
	return "used", errors.Join(ctx.Err(), e.useErr)
}
func (e *fake) NewFolder(_ context.Context, path string, d cli.Draft) (cli.PickedFolder, error) {
	e.note("new " + path)
	for _, f := range d.Folders {
		e.note("beside " + f.Path + " without " + strings.Join(append(d.Rules, f.Rules...), ","))
	}
	return cli.PickedFolder{Path: "~" + path, Full: path}, nil
}
func (e *fake) NewRule(_ context.Context, rule string, folders []string) ([]cli.Rule, error) {
	e.note("rule " + rule + " for " + strings.Join(folders, ","))
	return []cli.Rule{{Rule: rule}}, nil
}
func (e *fake) RuleForPath(_ context.Context, path string, _ []string) ([]cli.Rule, error) {
	e.note("leave out " + path)
	return []cli.Rule{{Rule: path}}, nil
}
func (e *fake) Suggestions(context.Context) ([]config.SuggestionGroup, error) {
	e.note("suggestions")
	return []config.SuggestionGroup{{About: "Caches", Rules: []string{"x"}}}, nil
}
func (e *fake) SaveSuggestions(_ context.Context, add, shown []string) error {
	e.note("add " + strings.Join(add, ",") + " of " + strings.Join(shown, ","))
	return e.saveErr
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
	want("pickFolder", `{"draft":{"folders":[{"path":"/a","rules":["y"],"removed":false}],"rules":["x"]}}`, `"path":"~/d"`)
	want("within", `{"draft":{"folders":[{"path":"/b","rules":[],"removed":true}],"rules":[]}}`, `"path":"/b"`, `"in":"/a"`, `"leftOut":true`)
	want("pickRule", `{"kind":"file","folders":["/a"]}`, `"rule":"/f"`)
	want("pickRule", `{"kind":"folder","folders":["/a"]}`, `"result":null`) // the person has changed their mind
	want("testMail", `{"mail":{"to":"me@example.com","host":"mail.example.com","port":0,"user":"","from":"","password":""}}`, `"result":null`)
	want("pickRule", `{"kind":"other","folders":[]}`, `"code":"bad-arguments"`)
	want("checkRule", `{"rule":"*.iso","folders":["/a","/b"]}`, `"rule":"*.iso"`)
	if did := []string{"folders", "new /d", "beside /a without x,y", "within /b", "leave out /f", "mail to me@example.com", "rule *.iso for /a,/b"}; !slices.Equal(e.did, did) {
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
	e.did, e.saveErr = nil, &cli.AppError{Code: "changed", Text: "no", Do: "again"}
	want("saveFolders", change, `"code":"changed"`, `"do":"again"`)
	if len(e.did) != 1 {
		t.Errorf("after an error: %q", e.did)
	}
	e.saveErr, e.useErr = nil, &cli.AppError{Code: "not-started", Text: "no"}
	want("saveFolders", change, `"code":"not-started"`)
}

// What is saved for later is used when the backup that ran has ended, also if another one has
// begun at once.
func TestUseLater(t *testing.T) {
	const later = `{"version":"v1","use":false,"change":{"remove":["/a"]}}`
	for name, tc := range map[string]struct {
		next  string
		err   error // of using it
		again bool  // it is saved once more, to be used now
		did   []string
		told  string
	}{
		"ended":           {did: []string{"save v1", "use"}},
		"another began":   {next: "2", did: []string{"save v1", "use"}},
		"cannot start":    {err: &cli.AppError{Code: "not-started", Text: "No start.", Do: "Press Start."}, did: []string{"save v1", "use"}, told: "No start. Press Start."},
		"saved once more": {again: true, did: []string{"save v1", "save v1", "use"}},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e, want := newPages(t)
				told := ""
				e.pages.Tell = func(text string) { told = text }
				e.useErr = tc.err
				e.runs("1", nil)
				want("saveFolders", later, `"state":"later"`)
				time.Sleep(time.Hour)
				synctest.Wait()
				if !slices.Equal(e.did, []string{"save v1"}) || !e.pages.Waiting() || e.savedQuiet {
					t.Errorf("while the backup runs: %q, waiting %v", e.did, e.pages.Waiting())
				}
				if tc.again {
					want("saveFolders", strings.Replace(later, "false", "true", 1), `"state":"used"`)
				}
				e.runs(tc.next, nil)
				time.Sleep(time.Minute)
				synctest.Wait()
				if !slices.Equal(e.did, tc.did) || e.pages.Waiting() || told != tc.told || !e.quiet || e.pages.Quiet.Load() {
					t.Errorf("did %q, told %q, waiting %v", e.did, told, e.pages.Waiting())
				}
			})
		})
	}
	synctest.Test(t, func(t *testing.T) { // nothing runs any more
		e, want := newPages(t)
		want("saveFolders", later, `"state":"used"`)
		if !slices.Equal(e.did, []string{"save v1", "use"}) || e.pages.Waiting() {
			t.Errorf("did %q", e.did)
		}
		e.did, e.saveErr = nil, &cli.AppError{Code: "changed", Text: "no"}
		e.runs("1", nil)
		want("saveFolders", later, `"code":"changed"`)
		if e.pages.Waiting() {
			t.Error("waits, but nothing was saved")
		}
		e.saveErr = nil
		want("saveFolders", later, `"state":"later"`)
		e.runs("", errors.New("gone")) // as when the setup was removed
		time.Sleep(time.Hour)
		synctest.Wait()
		if e.pages.Waiting() {
			t.Error("waits for ever")
		}
	})
}

func TestUnsaved(t *testing.T) {
	e, want := newPages(t)
	for _, changed := range []bool{true, false, true} {
		want("unsaved", fmt.Sprintf(`{"changed":%v}`, changed), `"result":null`)
		if e.pages.Unsaved() != changed {
			t.Errorf("unsaved: %v", !changed)
		}
	}
	e.pages.Fresh() // the page was loaded again
	if e.pages.Unsaved() {
		t.Error("the changes are gone with the page")
	}
}

// The page cannot name a folder that the person has not chosen in the dialog.
func TestSaveOnlyWhatWasChosen(t *testing.T) {
	e, want := newPages(t)
	const change = `{"version":"v1","use":true,"change":{"add":[{"path":"~/d","every":"24h","exclude":[]}]}}`
	want("saveFolders", change, `"code":"bad-arguments"`)
	if len(e.did) > 0 {
		t.Errorf("did %q", e.did)
	}
	want("pickFolder", `{"draft":{"folders":[],"rules":[]}}`, `"path":"~/d"`)
	want("saveFolders", change, `"state":"used"`)
}

func TestNoDialog(t *testing.T) {
	e, want := newPages(t)
	e.pages.Choose = func(Kind) (string, error) { return "", errors.New("no window") }
	want("pickFolder", `{"draft":{"folders":[],"rules":[]}}`, "did not open")
	want("pickRule", `{"kind":"file","folders":[]}`, "did not open")
}

func TestSuggestions(t *testing.T) {
	e, want := newPages(t)
	want("suggestions", "{}", `"about":"Caches"`, `"data":false`, `"rules":["x"]`)
	want("saveSuggestions", `{"add":["x"],"shown":["x","y"]}`, `"state":"used"`)
	want("saveSuggestions", `{"add":[],"shown":["x"]}`, `"state":""`) // which changes nothing to use
	e.saveErr = errors.New("no")
	want("saveSuggestions", `{"add":["x"],"shown":["x"]}`, `"error"`)
	if did := []string{"suggestions", "add x of x,y", "use", "add  of x", "add x of x"}; !slices.Equal(e.did, did) {
		t.Errorf("did %q", e.did)
	}
}

func TestSuggestionsWaitForTheBackup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e, want := newPages(t)
		e.runs("one", nil)
		want("saveSuggestions", `{"add":["x"],"shown":["x"]}`, `"state":"later"`)
		e.runs("", nil)
		time.Sleep(time.Minute)
		if did := []string{"add x of x", "use"}; !slices.Equal(e.did, did) {
			t.Errorf("did %q", e.did)
		}
	})
}
