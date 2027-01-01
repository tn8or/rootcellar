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

	"github.com/tn8or/rootcellar/desktop/internal/bridge"
	"github.com/tn8or/rootcellar/internal/cli"
)

const password = "abcd-efgh-2345-6723"

// fake is an engine that notes what it is asked to do.
type fake struct {
	did     []string
	busy    chan struct{} // closed when UseSetup has begun, if it is not nil
	install cli.Installed
	err     error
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
func (e *fake) Install(context.Context) (cli.Installed, error)    { return e.install, e.err }
func (e *fake) Access(_ context.Context, again bool) (cli.Access, error) {
	return cli.Access{Known: again}, e.err
}
func (e *fake) OpenAccessSettings() error { return e.err }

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
		Choose: func() (string, error) { return "", nil }, Restart: func(string) bool { return false }}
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
	f.want("install", "{}", `"code":"cancelled"`)
	if f.Unfinished() || into != nil {
		t.Error("it goes on after an error")
	}
	f.engine.err = nil
	f.engine.install = cli.Installed{State: "opened", App: "/Applications/Rootcellar.app"}
	f.want("install", "{}", `"state":"opened"`, `"restarts":true`, `"noFullAccess":false`)
	if !f.Unfinished() || len(into) != 1 || into[0] != f.engine.install.App {
		t.Errorf("restarted into %q", into)
	}
	f.engine.install.App = "" // as on Windows
	f.want("install", "{}", `"restarts":false`)
	f.want("access", `{"again":true}`, `"known":true`)
	f.want("openAccess", "{}", "null")
	f.want("finish", "{}", "null")
	f.want("finish", "{}", "null")
	if f.Unfinished() || f.Active() || f.log.Len() > 0 {
		t.Errorf("after the last page: %s", &f.log)
	}
}
