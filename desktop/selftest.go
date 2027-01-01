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

// selfTestLimit is for a slow computer where the window has never been opened. There, WebView2 once
// took 22 seconds to start the first time, and what comes after takes about 12.
const selfTestLimit = 90 * time.Second

// selfTest proves that the app works on this computer: it opens the window, lets the page
// call Go, looks for the tray icon, and tries to leave the page. It writes the result to a
// file, as a program with a window has no output on Windows.
type selfTest struct {
	file  *os.File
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

// newSelfTest makes the file, and never changes one that is there, as this may have access to
// more files than the program that starts it.
func newSelfTest(path string) (*selfTest, error) {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, err
	}
	t := &selfTest{file: file, pages: make(chan ready, 10)}
	time.AfterFunc(selfTestLimit, func() { t.end(fmt.Sprintf("not done after %v", selfTestLimit)) })
	return t, nil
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
			_, err = t.file.Write(append(text, '\n'))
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

// leavingHost is a name that no computer has.
const leavingHost = "rootcellar.invalid"

// stays tells what is wrong if the window can show a page from somewhere else.
func (t *selfTest) stays(s *shell) string {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err.Error()
	}
	var visits atomic.Int32
	go http.Serve(listener, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { visits.Add(1) }))
	server := "http://" + listener.Addr().String() + "/"
	// Without this, a server that does not work would look like a window that stays.
	if answer, err := http.Get(server); err != nil {
		return "the server for the test: " + err.Error()
	} else if answer.Body.Close(); visits.Swap(0) != 1 {
		return "the server for the test does not count"
	}
	for _, url := range []string{server, "http://" + leavingHost + "/"} {
		before := s.turnedBack()
		s.window.SetURL(url)
		// It must have tried to leave, or this proves nothing.
		for begin := time.Now(); s.turnedBack() == before; time.Sleep(50 * time.Millisecond) {
			if time.Since(begin) > 8*time.Second {
				return fmt.Sprintf("the window did not turn back from %s, which was asked %d times", url, visits.Load())
			}
		}
		time.Sleep(500 * time.Millisecond)
		for len(t.pages) > 0 { // the window has gone back to its page
			<-t.pages
		}
		s.window.Reload()
		<-t.pages
	}
	if n := visits.Load(); n > 0 {
		return fmt.Sprintf("the window asked another server %d times", n)
	}
	return ""
}

// turnedBack is how often the window was kept from leaving its page, or came back to it.
func (s *shell) turnedBack() int { return int(s.wentBack.Load()) + refusedPages() }

func until(done func() bool) {
	for !done() {
		time.Sleep(100 * time.Millisecond)
	}
}
