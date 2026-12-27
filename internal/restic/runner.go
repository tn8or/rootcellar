// SPDX-License-Identifier: MPL-2.0

// Package restic runs restic and interprets what it reports.
package restic

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

const stderrLimit = 64 << 10

// waitDelay is how long restic gets to stop after an interrupt before it is
// killed, and how long a child of restic may hold the output pipes open.
var waitDelay = defaultWaitDelay()

func defaultWaitDelay() time.Duration {
	if runtime.GOOS == "windows" {
		return 5 * time.Second // restic is killed at once; only the pipes remain
	}
	return 30 * time.Second
}

// Runner runs restic against one repository.
type Runner struct {
	Bin      string // path to the restic binary
	Repo     string
	Password string
	CacheDir string   // empty means restic's default
	SFTPArgs []string // options that come before the command; empty for local targets
}

// Run runs restic and calls onLine, which may be nil, with each complete line of
// stdout. onLine is called on the caller's goroutine. A failure is an *Error.
func (r *Runner) Run(ctx context.Context, onLine func([]byte), args ...string) error {
	cmd := exec.CommandContext(ctx, r.Bin, slices.Concat(r.SFTPArgs, args)...)
	cmd.Env = r.env()
	stdout := &lineQueue{ready: make(chan struct{}, 1)}
	stderr := &tail{limit: stderrLimit}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	cmd.WaitDelay = waitDelay
	// Windows cannot send an interrupt, so it keeps the default, which kills.
	if runtime.GOOS != "windows" {
		cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	}

	if err := cmd.Start(); err != nil {
		return r.failure(ctx, -1, "", err.Error())
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	var final string
	handle := func() {
		for line := range bytes.Lines(stdout.take()) {
			line = bytes.TrimSuffix(line, []byte("\n"))
			if _, ok := exitMessage(line); ok {
				final = string(line)
			}
			if onLine != nil {
				onLine(line)
			}
		}
	}
	for {
		select {
		case <-stdout.ready:
			handle()
		case waitErr := <-done:
			handle()
			// The exit code alone decides: Wait also reports an error when a
			// child kept the pipes open after restic succeeded.
			code := cmd.ProcessState.ExitCode()
			if code == 0 {
				return nil
			}
			text := stderr.String()
			if text == "" && final == "" && waitErr != nil {
				text = waitErr.Error()
			}
			return r.failure(ctx, code, final, text)
		}
	}
}

func (r *Runner) failure(ctx context.Context, code int, stdout, stderr string) error {
	e := Classify(code, stdout, stderr)
	if ctx.Err() != nil {
		e.Kind = Interrupted
	}
	if r.Password != "" {
		e.Message = strings.ReplaceAll(e.Message, r.Password, "***")
	}
	return e
}

// env is the inherited environment with only our own RESTIC_ variables.
func (r *Runner) env() []string {
	env := slices.DeleteFunc(os.Environ(), func(v string) bool {
		// Names are case-insensitive on Windows.
		return strings.HasPrefix(strings.ToUpper(v), "RESTIC_")
	})
	env = append(env, "RESTIC_REPOSITORY="+r.Repo, "RESTIC_PASSWORD="+r.Password)
	if r.CacheDir != "" {
		env = append(env, "RESTIC_CACHE_DIR="+r.CacheDir)
	}
	return env
}

// lineQueue holds output until the caller takes it, so that a slow caller never
// blocks the pipe and loses lines when waitDelay runs out.
type lineQueue struct {
	ready chan struct{} // signalled when there are complete lines

	mu       sync.Mutex
	complete []byte
	partial  []byte
}

func (q *lineQueue) Write(p []byte) (int, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	end := bytes.LastIndexByte(p, '\n') + 1
	if end == 0 {
		q.partial = append(q.partial, p...)
		return len(p), nil
	}
	q.complete = append(append(q.complete, q.partial...), p[:end]...)
	q.partial = append(q.partial[:0], p[end:]...)
	select {
	case q.ready <- struct{}{}:
	default:
	}
	return len(p), nil
}

// take returns the complete lines received since the last call.
func (q *lineQueue) take() []byte {
	q.mu.Lock()
	defer q.mu.Unlock()
	b := q.complete
	q.complete = nil
	return b
}

// tail keeps the last whole lines written to it, at most limit bytes.
type tail struct {
	limit int
	buf   []byte
	cut   bool // buf starts inside a line
}

func (t *tail) Write(p []byte) (int, error) {
	n := len(p)
	t.buf = append(t.buf, p...)
	if over := len(t.buf) - t.limit; over > 0 {
		t.cut = t.buf[over-1] != '\n'
		t.buf = append(t.buf[:0], t.buf[over:]...)
	}
	// The rest of a cut line could be anything, such as part of a file name.
	if t.cut {
		if i := bytes.IndexByte(t.buf, '\n'); i >= 0 {
			t.buf = append(t.buf[:0], t.buf[i+1:]...)
			t.cut = false
		}
	}
	return n, nil
}

// String returns what is kept, without a line whose start is lost.
func (t *tail) String() string {
	if t.cut {
		return ""
	}
	return string(t.buf)
}
