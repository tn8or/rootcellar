// SPDX-License-Identifier: MPL-2.0

package main

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

const selfTestLimit = 30 * time.Second

// selfTest proves that the app works on this computer: it opens the window, lets the page
// call Go, looks for the tray icon, and tries to leave the page. It writes the result to a
// file, as a program with a window has no output on Windows.
type selfTest struct {
	file  string
	pages chan ready

	once   sync.Once
	mu     sync.Mutex
	result selfTestResult
}

type selfTestResult struct {
	Window bool   `json:"window"`
	Tray   bool   `json:"tray"`
	Bridge bool   `json:"bridge"`
	Detail string `json:"detail,omitempty"` // what went wrong
}

func newSelfTest(file string) *selfTest {
	t := &selfTest{file: file, pages: make(chan ready, 10)}
	time.AfterFunc(selfTestLimit, func() { t.end(fmt.Sprintf("not done after %v", selfTestLimit)) })
	return t
}

func (t *selfTest) pageReady(page ready) {
	select {
	case t.pages <- page:
	default: // more than anybody asked for
	}
}

// end writes the result and ends the program. problem is "" if all went well.
func (t *selfTest) end(problem string) {
	t.once.Do(func() {
		t.mu.Lock()
		result := t.result
		t.mu.Unlock()
		result.Detail = problem
		text, err := json.Marshal(result)
		if err == nil {
			err = os.WriteFile(t.file, append(text, '\n'), 0o600)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "the result was not written:", err)
		}
		if problem != "" || err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	})
	select {} // another goroutine ends the program
}

func (t *selfTest) set(change func(*selfTestResult)) {
	t.mu.Lock()
	defer t.mu.Unlock()
	change(&t.result)
}

func (t *selfTest) run(s *shell) {
	page := <-t.pages // or the limit ends the program
	if page.Version != version() {
		t.end(fmt.Sprintf("the page shows version %q, want %q", page.Version, version()))
	}
	if !page.Guarded {
		t.end("the Content-Security-Policy does not stop a script in the page")
	}
	t.set(func(r *selfTestResult) { r.Bridge = true })

	until(s.window.IsVisible)
	t.set(func(r *selfTestResult) { r.Window = true })

	until(s.trayShown)
	t.set(func(r *selfTestResult) { r.Tray = true })

	if s.notes.problem != nil {
		t.end("notifications: " + s.notes.problem.Error())
	}
	if problem := t.stays(s); problem != "" {
		t.end(problem)
	}
	s.hide()
	until(func() bool { return !s.window.IsVisible() })
	if problem := t.rests(s); problem != "" {
		t.end(problem)
	}
	t.end("")
}

// rests tells what is wrong if the page goes on asking while nobody can see it, or does not
// when it is shown again.
func (t *selfTest) rests(s *shell) string {
	const long = 5 * time.Second // the page asks every other second
	time.Sleep(time.Second)      // for what was asked already
	before := s.asked.Load()
	time.Sleep(long)
	if n := s.asked.Load() - before; n > 0 {
		return fmt.Sprintf("the hidden page asked %d times in %v", n, long)
	}
	s.open()
	time.Sleep(long)
	if s.asked.Load() == before {
		return "the page did not ask when it was shown again"
	}
	s.hide()
	until(func() bool { return !s.window.IsVisible() })
	return ""
}

// stays tells what is wrong if the window can show a page from somewhere else.
func (t *selfTest) stays(s *shell) string {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err.Error()
	}
	var visits atomic.Int32
	go http.Serve(listener, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { visits.Add(1) }))
	s.window.SetURL("http://" + listener.Addr().String() + "/")
	time.Sleep(2 * time.Second)
	for len(t.pages) > 0 { // the window has gone back to its page
		<-t.pages
	}
	s.window.Reload()
	<-t.pages
	if n := visits.Load(); n > 0 {
		return fmt.Sprintf("the window asked another server %d times", n)
	}
	return ""
}

func until(done func() bool) {
	for !done() {
		time.Sleep(100 * time.Millisecond)
	}
}
