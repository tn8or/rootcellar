// SPDX-License-Identifier: MPL-2.0

package getback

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
	"testing"
	"time"

	"github.com/tn8or/rootcellar/desktop/internal/bridge"
	"github.com/tn8or/rootcellar/internal/cli"
)

type fake struct {
	mu      sync.Mutex
	did     []string
	wait    chan struct{} // Restore and List wait for this, or for the end of their context
	entries []cli.Entry
	err     error
	failed  cli.Restored
}

func (e *fake) note(format string, args ...any) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.did = append(e.did, fmt.Sprintf(format, args...))
}

func (e *fake) pause(ctx context.Context) error {
	if e.wait != nil {
		select {
		case <-e.wait:
		case <-ctx.Done():
			return &cli.AppError{Code: "cancelled", Text: "stopped"}
		}
	}
	return nil
}

func (e *fake) Snapshots(_ context.Context, folder string) (cli.History, error) {
	e.note("snapshots %q", folder)
	return cli.History{Folders: []cli.HistoryFolder{{Folder: "/docs"}}}, e.err
}

func (e *fake) List(ctx context.Context, snapshot, folder string) ([]cli.Entry, error) {
	e.note("list %s %s", snapshot, folder)
	return e.entries, errors.Join(e.pause(ctx), e.err)
}

func (e *fake) NewPlace(snapshot, parent string) (string, error) {
	e.note("place %s %q", snapshot, parent)
	return parent + "/new", e.err
}

func (e *fake) Restore(ctx context.Context, snapshot, item, into string) (cli.Restored, error) {
	e.note("restore %s %s %s", snapshot, item, into)
	if err := e.pause(ctx); err != nil {
		return e.failed, err
	}
	return cli.Restored{Folder: into, Files: 1}, e.err
}

func (e *fake) Restoring() cli.RestoreProgress {
	return cli.RestoreProgress{Phase: "fetching", Percent: 40}
}
func (e *fake) ForgetHistory() { e.note("forget") }

func (e *fake) OldBackups(context.Context) (cli.OldBackups, error) {
	e.note("old")
	return cli.OldBackups{Folders: []cli.OldFolder{{ID: "m:/docs"}}}, e.err
}

func (e *fake) DeleteBackups(ctx context.Context, id, code string) (cli.Deleted, error) {
	e.note("delete %s %s", id, code)
	return cli.Deleted{Count: 2}, errors.Join(ctx.Err(), e.err)
}

func (e *fake) wantDid(t *testing.T, want ...string) {
	t.Helper()
	e.mu.Lock()
	defer e.mu.Unlock()
	if !slices.Equal(e.did, want) {
		t.Errorf("did %q, want %q", e.did, want)
	}
	e.did = nil
}

// ask calls the bridge as the page does, and looks for parts of the answer.
func ask(t *testing.T, p *Pages, name, args string, parts ...string) string {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/bridge", strings.NewReader(`{"name":"`+name+`","args":`+args+`}`))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	bridge.New(p.Funcs()).ServeHTTP(w, r)
	if !json.Valid(w.Body.Bytes()) {
		t.Errorf("%s: %d %s", name, w.Code, w.Body)
	}
	for _, part := range parts {
		if !strings.Contains(w.Body.String(), part) {
			t.Errorf("%s: no %s in %s", name, part, w.Body)
		}
	}
	return w.Body.String()
}

func until(t *testing.T, what string, done func() bool) {
	t.Helper()
	for begin := time.Now(); !done(); time.Sleep(time.Millisecond) {
		if time.Since(begin) > 10*time.Second {
			t.Fatalf("not %s", what)
		}
	}
}

func (p *Pages) hasEnded() bool { return !p.Busy() }

func TestPages(t *testing.T) {
	e := &fake{}
	opened, news := "", make(chan string, 1)
	p := &Pages{Engine: e, Choose: func() (string, error) { return "/disk", nil }, Open: func(path string) error { opened = path; return nil },
		Ended: func(text string) { news <- text }}
	ask(t, p, "backups", `{"folder":""}`, `"folder":"/docs"`)
	ask(t, p, "restoring", `{}`, `"state":"none"`)
	// The page cannot restore before Go has a place, and never says where.
	ask(t, p, "restore", `{"snapshot":"s","path":"/docs/a"}`, `"code":"no-place"`)
	ask(t, p, "restore", `{"snapshot":"s","path":"/docs/a","into":"/etc"}`, `"code":"bad-arguments"`)
	ask(t, p, "openRestored", `{}`, `"code":"bad-arguments"`)
	ask(t, p, "openRestored", `{"path":"/etc"}`, `"code":"bad-arguments"`)
	e.wantDid(t, `snapshots ""`)

	ask(t, p, "restorePlace", `{"snapshot":"s","choose":false}`, `"place":"/new"`)
	ask(t, p, "restorePlace", `{"snapshot":"s","choose":true}`, `"place":"/disk/new"`)
	p.Choose = func() (string, error) { return "", nil } // the person has changed their mind
	ask(t, p, "restorePlace", `{"snapshot":"s","choose":true}`, `"result":null`)
	// A place is for the backup that it was named after.
	ask(t, p, "restore", `{"snapshot":"other","path":"/docs/a"}`, `"code":"no-place"`)
	ask(t, p, "restore", `{"snapshot":"s","path":"/docs/a"}`, `"result":null`)
	until(t, "done", p.hasEnded)
	e.wantDid(t, `place s ""`, `place s "/disk"`, "restore s /docs/a /disk/new")
	ask(t, p, "restoring", `{}`, `"state":"ended"`, `"folder":"/disk/new"`, `"problem":null`)
	if text := <-news; !strings.Contains(text, "are restored") {
		t.Errorf("the person was told %q", text)
	}
	ask(t, p, "openRestored", `{}`, `"result":null`)
	if opened != "/disk/new" {
		t.Errorf("opened %q", opened)
	}
	// Before more files are chosen, the outcome is forgotten, and not what was listed.
	e.wantDid(t)
	ask(t, p, "forgetOutcome", `{}`, `"result":null`)
	ask(t, p, "restoring", `{}`, `"state":"none"`)
	e.wantDid(t)
	// The same place is not used twice.
	ask(t, p, "restore", `{"snapshot":"s","path":"/docs/a"}`, `"code":"no-place"`)
	ask(t, p, "leaveRestore", `{}`, `"result":null`)
	ask(t, p, "restoring", `{}`, `"state":"none"`)
	ask(t, p, "openRestored", `{}`, `"code":"bad-arguments"`)
	e.wantDid(t, "forget")
}

func TestNoDialogAndNoFileManager(t *testing.T) {
	e := &fake{}
	p := &Pages{Engine: e, Choose: func() (string, error) { return "", errors.New("no window") }, Open: func(string) error { return errors.New("no") }}
	ask(t, p, "restorePlace", `{"snapshot":"s","choose":true}`, "did not open")
	ask(t, p, "restorePlace", `{"snapshot":"s","choose":false}`)
	ask(t, p, "restore", `{"snapshot":"s","path":"/a"}`)
	until(t, "done", p.hasEnded)
	ask(t, p, "openRestored", `{}`, "did not open", "/new")
}

func TestRestoreGoesOnAndIsCancelled(t *testing.T) {
	e := &fake{wait: make(chan struct{}), failed: cli.Restored{Folder: "/new", Failed: []cli.FailedItem{{Name: "a"}}}}
	news := make(chan string, 1)
	p := &Pages{Engine: e, Ended: func(text string) { news <- text }}
	ask(t, p, "restorePlace", `{"snapshot":"s","choose":false}`)
	ask(t, p, "restore", `{"snapshot":"s","path":"/a"}`, `"result":null`)
	ask(t, p, "restoring", `{}`, `"state":"running"`, `"percent":40`)
	ask(t, p, "restore", `{"snapshot":"s","path":"/a"}`, `"code":"busy"`)
	ask(t, p, "restorePlace", `{"snapshot":"s","choose":false}`, `"code":"busy"`)
	// The page is gone, as when the window has loaded it again, and nothing is lost.
	ask(t, p, "leaveRestore", `{}`)
	if !p.Busy() {
		t.Error("the restore has ended as the page was left")
	}
	ask(t, p, "restoring", `{}`, `"state":"running"`)
	ask(t, p, "cancelRestore", `{}`, `"result":null`)
	until(t, "done", p.hasEnded)
	ask(t, p, "restoring", `{}`, `"state":"ended"`, `"code":"cancelled"`, `"failed":[{"name":"a","folder":false}]`, `"folder":"/new"`)
	select {
	case text := <-news:
		t.Errorf("a person who cancels is told %q", text)
	default:
	}
}

// To quit ends a restore, and waits for restic to remove its lock.
func TestStop(t *testing.T) {
	e := &fake{wait: make(chan struct{})}
	p := &Pages{Engine: e}
	p.Stop(time.Second) // nothing runs
	ask(t, p, "restorePlace", `{"snapshot":"s","choose":false}`)
	ask(t, p, "restore", `{"snapshot":"s","path":"/a"}`)
	p.Stop(10 * time.Second)
	if p.Busy() {
		t.Error("it still runs")
	}
}

func TestList(t *testing.T) {
	e := &fake{}
	for i := range 1000 {
		e.entries = append(e.entries, cli.Entry{Name: fmt.Sprintf("File %d", i)})
	}
	e.entries = append(e.entries, cli.Entry{Name: "Æble og Kål.txt"}, cli.Entry{Name: "cafe\u0301"})
	p := &Pages{Engine: e}
	count := func(answer string) int { return strings.Count(answer, `"name":`) }
	if n := count(ask(t, p, "listBackup", `{"snapshot":"s","path":"/","find":"","from":0}`, `"total":1002`, `"found":1002`, `"File 0"`)); n != pageSize {
		t.Errorf("%d entries were sent", n)
	}
	if n := count(ask(t, p, "listBackup", `{"snapshot":"s","path":"/","find":"","from":1000}`, `"Æble`)); n != 2 {
		t.Errorf("%d entries at the end", n)
	}
	for find, want := range map[string]int{"FILE 99": 11, " æble ": 1, "kål": 1, "ka\u030al": 1, "café": 1, "zzz": 0} {
		if n := count(ask(t, p, "listBackup", `{"snapshot":"s","path":"/","find":"`+find+`","from":0}`, fmt.Sprintf(`"found":%d}`, want))); n != want {
			t.Errorf("%q: %d entries, want %d", find, n, want)
		}
	}
	ask(t, p, "listBackup", `{"snapshot":"s","path":"/","find":"","from":5000}`, `"entries":[]`)
	ask(t, p, "listBackup", `{"snapshot":"s","path":"/","find":"","from":-1}`, `"entries":[]`)
}

// A slow server must not keep a person who has gone on to something else.
func TestReadingIsCancelled(t *testing.T) {
	e := &fake{wait: make(chan struct{})}
	p := &Pages{Engine: e}
	var all sync.WaitGroup
	all.Go(func() {
		ask(t, p, "listBackup", `{"snapshot":"s","path":"/a","find":"","from":0}`, `"code":"cancelled"`)
	})
	begun := func(n int) func() bool {
		return func() bool { e.mu.Lock(); defer e.mu.Unlock(); return len(e.did) == n }
	}
	until(t, "begun", begun(1))
	all.Go(func() { // takes the place of the first
		ask(t, p, "listBackup", `{"snapshot":"s","path":"/b","find":"","from":0}`, `"code":"cancelled"`)
	})
	until(t, "begun", begun(2))
	ask(t, p, "cancelReading", `{}`)
	all.Wait()
}

func TestDeleteBackups(t *testing.T) {
	e := &fake{wait: make(chan struct{})}
	p := &Pages{Engine: e, Work: &sync.Mutex{}}
	ask(t, p, "oldBackups", `{}`, `"id":"m:/docs"`)
	ask(t, p, "deleteBackups", `{"id":"m:/docs","code":"the code"}`, `"count":2`)
	e.wantDid(t, "old", "delete m:/docs the code")
	// What is being restored may have no lock at the target.
	p.place, p.placeFor = "/new", "one"
	ask(t, p, "restore", `{"snapshot":"one","path":"/docs"}`)
	ask(t, p, "deleteBackups", `{"id":"m:/docs","code":"the code"}`, `"code":"busy"`)
	p.Stop(time.Minute)
	e.mu.Lock()
	defer e.mu.Unlock()
	if slices.ContainsFunc(e.did, func(did string) bool { return strings.HasPrefix(did, "delete") }) {
		t.Errorf("did %q", e.did)
	}
}
