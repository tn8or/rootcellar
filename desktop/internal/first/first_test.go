// SPDX-License-Identifier: MPL-2.0

package first

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tn8or/rootcellar/desktop/internal/bridge"
	"github.com/tn8or/rootcellar/internal/cli"
)

const password = "abcd-efgh-2345-6723"

// fake is an engine that notes what it is asked to do.
type fake struct {
	access  func(context.Context) (cli.Access, error) // or nil
	without int                                       // how often the backups were told not to wait for the access
	did     []string
	busy    chan struct{} // closed when UseSetup has begun, if it is not nil
	install cli.Installed
	during  func() // called while something is installed
	job     bool
	places  cli.Places
	err     error

	newFake
}

func (e *fake) OpenSetupFile(_ context.Context, f cli.SetupFile, typed string) (cli.Preview, error) {
	e.did = append(e.did, "open "+f.Name+" "+typed)
	return cli.Preview{Target: "the server example.com"}, e.err
}
func (e *fake) ForgetSetup() { e.did = append(e.did, "forget") }
func (e *fake) UseSetup(ctx context.Context) (cli.Imported, error) {
	e.did = append(e.did, "use")
	if e.busy != nil {
		close(e.busy)
		<-ctx.Done()
		return cli.Imported{}, &cli.AppError{Code: "cancelled", Text: "stopped", Do: "go on"}
	}
	return cli.Imported{}, e.err
}
func (e *fake) ResumeSetup(context.Context) (cli.Imported, error) { return cli.Imported{}, e.err }
func (e *fake) Install(context.Context) (cli.Installed, error)    { return e.installs("install") }
func (e *fake) Replace(context.Context) (cli.Installed, error)    { return e.installs("replace") }
func (e *fake) Keep(context.Context) (cli.Installed, error)       { return e.installs("keep") }
func (e *fake) HasJob(context.Context) (bool, error)              { return e.job, nil }
func (e *fake) Places(context.Context) (cli.Places, error)        { return e.places, e.err }
func (e *fake) installs(how string) (cli.Installed, error) {
	e.did = append(e.did, how)
	if e.during != nil {
		e.during()
	}
	return e.install, e.err
}
func (e *fake) Access(ctx context.Context, again bool) (cli.Access, error) {
	if e.access != nil {
		return e.access(ctx)
	}
	return cli.Access{Known: again}, e.err
}
func (e *fake) OpenAccessSettings() error { return e.err }
func (e *fake) GoOnWithoutAccess() error  { e.without++; return e.err }

type flow struct {
	*Flow
	t      *testing.T
	engine *fake
	bridge *bridge.Bridge
	log    bytes.Buffer
}

func newFlow(t *testing.T) *flow {
	f := &flow{t: t, engine: &fake{}}
	f.Flow = &Flow{Engine: f.engine, Work: &sync.Mutex{}, Quiet: &atomic.Bool{}, Marker: filepath.Join(t.TempDir(), "own", "unfinished"),
		Choose: func() (string, error) { return "", nil }, ChoosePlace: func() (string, error) { return "", nil },
		Copy: func(string) bool { return false }, Browse: func(string) error { return nil }, Restart: func(string) bool { return false }}
	f.bridge = bridge.New(f.Funcs())
	was := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&f.log, nil)))
	t.Cleanup(func() { slog.SetDefault(was) })
	return f
}

// call asks as the page does, and returns the whole answer.
func (f *flow) call(name, args string) string {
	r := httptest.NewRequest(http.MethodPost, "/bridge", strings.NewReader(`{"name":"`+name+`","args":`+args+`}`))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	f.bridge.ServeHTTP(w, r)
	return w.Body.String()
}

func (f *flow) want(name, args string, parts ...string) {
	f.t.Helper()
	got := f.call(name, args)
	for _, part := range parts {
		if !strings.Contains(got, part) {
			f.t.Errorf("%s: %q is not in %s", name, part, got)
		}
	}
}

// sealed looks like a file from export. Only its password tells that it is none.
func sealed(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "sealed"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestFile(t *testing.T) {
	f := newFlow(t)
	f.want("chooseFile", "{}", `"name":""`)
	path := filepath.Join(t.TempDir(), "for <bo>.rootcellar")
	f.Choose = func() (string, error) { return path, nil }
	f.want("chooseFile", "{}", `"code":"other"`) // it is gone
	if err := os.WriteFile(path, []byte("dear me"), 0o600); err != nil {
		t.Skip("no such name on this system")
	}
	f.want("chooseFile", "{}", `"code":"not-a-setup"`)
	if err := os.WriteFile(path, []byte(sealed(t)), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := f.call("chooseFile", "{}"); strings.Contains(got, filepath.Base(filepath.Dir(path))) || !strings.Contains(got, ".rootcellar") {
		t.Errorf("the page gets %s", got)
	}
	// The page cannot name one.
	f.want("chooseFile", `{"path":"/etc/passwd"}`, `"code":"bad-arguments"`)
	f.want("openSetup", `{"password":"x","path":"/etc/passwd"}`, `"code":"bad-arguments"`)

	text, _ := json.Marshal(sealed(t))
	f.want("dropFile", `{"name":"dropped","text":"dear me"}`, `"code":"not-a-setup"`)
	f.want("dropFile", `{"name":"dropped","text":`+string(text)+`}`, `"name":"dropped"`)
	f.want("openSetup", `{"password":"`+password+`"}`, "example.com")
	if got := f.engine.did; len(got) != 1 || got[0] != "open dropped "+password {
		t.Errorf("did %q", got)
	}
	f.Choose = func() (string, error) { return "", errors.New("no window") }
	f.want("chooseFile", "{}", `"code":"other"`, "Drag")
}

func TestPasswordIsNotKept(t *testing.T) {
	f := newFlow(t)
	f.engine.err = errors.New("no")
	for _, args := range []string{`{"password":"` + password + `"}`, `{"password":"` + password + `","x":1}`, `{"password":["` + password + `"]}`} {
		if got := f.call("openSetup", args); strings.Contains(got, password) || !strings.Contains(got, "error") {
			t.Errorf("the answer is %s", got)
		}
	}
	if strings.Contains(f.log.String(), password) {
		t.Errorf("the log says %s", &f.log)
	}
}

func TestCancel(t *testing.T) {
	f := newFlow(t)
	f.Cancel() // nothing is being done
	f.engine.busy = make(chan struct{})
	answer := make(chan string)
	go func() { answer <- f.call("useSetup", "{}") }()
	<-f.engine.busy
	if !f.Active() || f.Work.TryLock() {
		t.Error("it is not known that something is being done")
	}
	f.call("cancel", "{}")
	if got := <-answer; !strings.Contains(got, `"code":"cancelled"`) {
		t.Errorf("the answer is %s", got)
	}
	f.call("leaveSetup", "{}")
	if f.Active() || f.engine.did[len(f.engine.did)-1] != "forget" {
		t.Errorf("after the person has left: %q", f.engine.did)
	}
}

func TestInstall(t *testing.T) {
	f := newFlow(t)
	var into []string
	f.Restart = func(app string) bool { into = append(into, app); return true }
	f.engine.err = &cli.AppError{Code: "cancelled", Text: "no", Do: "yes"}
	f.want("install", `{"newer":""}`, `"code":"cancelled"`)
	if f.Unfinished() || into != nil {
		t.Error("it goes on after an error")
	}
	f.engine.err = nil
	f.engine.install = cli.Installed{State: "opened", App: "/Applications/Rootcellar.app"}
	f.engine.during = func() { f.engine.job = true }
	f.want("install", `{"newer":""}`, `"state":"opened"`, `"restarts":true`, `"noFullAccess":false`)
	if !f.Unfinished() || len(into) != 1 || into[0] != f.engine.install.App {
		t.Errorf("restarted into %q", into)
	}
	f.engine.install.App = "" // as on Windows
	f.want("install", `{"newer":""}`, `"restarts":false`)
	f.want("access", `{"again":true}`, `"known":true`)
	f.want("openAccess", "{}", "null")
	f.want("withoutAccess", "{}", "null")
	if f.engine.without != 1 {
		t.Error("the backup still waits for the access")
	}
	f.want("finish", "{}", "null")
	f.want("finish", "{}", "null")
	if f.Unfinished() || f.Active() || f.log.Len() > 0 {
		t.Errorf("after the last page: %s", &f.log)
	}
}

// macOS offers to quit the app and open it again when the access is given, which is when the
// background job is started again. It does not open an app that says that it must wait.
func TestAccessDoesNotKeepTheApp(t *testing.T) {
	f := newFlow(t)
	waits := make(chan struct{})
	f.engine.access = func(ctx context.Context) (cli.Access, error) {
		close(waits)
		<-ctx.Done()
		return cli.Access{}, nil
	}
	ended := make(chan error)
	go func() { _, err := f.Access(true); ended <- err }()
	<-waits
	f.Cancel()
	if err := <-ended; err != nil {
		t.Error(err)
	}
	if !f.Work.TryLock() {
		t.Error("the app may not end")
	}
}

// The last page comes also if the computer was turned off while the install went on.
func TestUnfinished(t *testing.T) {
	gone := func(f *flow) *flow { // the same files, for a program that starts
		f.Flow = &Flow{Engine: f.engine, Work: &sync.Mutex{}, Quiet: &atomic.Bool{}, Marker: f.Marker}
		return f
	}
	for name, tc := range map[string]struct {
		had, has bool // a job, before and after
		during   bool // it ends while the install goes on
		err      error
		state    string
		want     bool
	}{
		"ended after the job was installed":            {has: true, during: true, want: true},
		"ended before that":                            {during: true},
		"does not start":                               {has: true, err: errors.New("does not start"), want: true},
		"not installed":                                {err: errors.New("no")},
		"refused, with an older job":                   {had: true, has: true, err: errors.New("no")},
		"an older job, and the new one does not start": {had: true, has: true, err: &cli.AppError{Code: "does-not-start", Text: "no"}, want: true},
		"the newer one is kept":                        {state: "kept"},
		"done":                                         {has: true, state: "opened", want: true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFlow(t)
			f.engine.job, f.engine.err, f.engine.install.State = tc.had, tc.err, tc.state
			checked := false
			f.engine.during = func() {
				f.engine.job = tc.has
				if tc.during {
					after := *f
					checked = true
					if got := gone(&after).Unfinished(); got != tc.want {
						t.Errorf("unfinished: %v", got)
					}
				}
			}
			f.call("install", `{"newer":""}`)
			if checked {
				return
			}
			if got := gone(f).Unfinished(); got != tc.want {
				t.Errorf("unfinished: %v", got)
			}
		})
	}
}

// An update is not the first start, so its pages do not come after it.
func TestUpdate(t *testing.T) {
	f := newFlow(t)
	f.engine.job = true
	f.engine.install = cli.Installed{State: "opened", App: "/Applications/Rootcellar.app"}
	var into string
	f.Restart = func(app string) bool { into = app; return true }
	f.engine.during = func() {
		if !f.Quiet.Load() || f.Active() || f.Unfinished() {
			t.Error("it is news, or the first start")
		}
	}
	f.want("install", `{"newer":"","update":true}`, `"state":"opened"`, `"restarts":true`)
	f.want("install", `{"newer":"replace","update":true}`, `"state":"opened"`)
	if got := strings.Join(f.engine.did, " "); got != "install replace" || into != f.engine.install.App || f.Unfinished() || f.Quiet.Load() {
		t.Errorf("did %s, opened %q", got, into)
	}
	f.engine.err = &cli.AppError{Code: "newer-installed", Text: "no"}
	f.want("install", `{"newer":"","update":true}`, `"code":"newer-installed"`)
}

func TestNewer(t *testing.T) {
	f := newFlow(t)
	f.engine.install = cli.Installed{State: "opened", Version: "version 0.1.42", Before: "version 0.1.50"}
	f.engine.places = cli.Places{App: "/a", Other: "/b"}
	f.want("placed", "{}", `"before":""`)
	for _, how := range []string{"keep", "replace"} {
		f.want("install", `{"newer":"`+how+`"}`, `"state":"opened"`)
	}
	f.want("install", `{"newer":"other"}`, `"code":"bad-arguments"`)
	if got := strings.Join(f.engine.did, " "); got != "keep replace" {
		t.Errorf("did %s", got)
	}
	f.want("placed", "{}", `"app":"/a"`, `"other":"/b"`, `"version":"version 0.1.42"`, `"before":"version 0.1.50"`)
}

// The keys to the backups do not stay in a window that nobody looks at.
func TestAway(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFlow(t)
		f.Away(true)
		time.Sleep(forgetAfter - time.Second)
		f.Away(false)
		time.Sleep(2 * forgetAfter)
		if len(f.engine.did) > 0 {
			t.Errorf("did %q while the person was there", f.engine.did)
		}
		f.Away(true)
		f.Away(true)
		time.Sleep(forgetAfter + time.Second)
		synctest.Wait()
		if len(f.engine.did) != 1 || f.engine.did[0] != "forget" {
			t.Errorf("did %q", f.engine.did)
		}
		f.call("forgetOpened", "{}") // as Back does
		if len(f.engine.did) != 2 {
			t.Errorf("did %q", f.engine.did)
		}
	})
}
