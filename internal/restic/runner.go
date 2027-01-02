// SPDX-License-Identifier: MPL-2.0

// Package restic runs restic and interprets what it reports.
package restic

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

const stderrLimit = 64 << 10

// waitDelay is how long restic gets to stop after an interrupt before it is
// killed. pipeDelay is how long its children may hold the output pipes open
// after it has exited.
var (
	waitDelay = 30 * time.Second
	pipeDelay = 5 * time.Second
)

// Runner runs restic against one repository.
type Runner struct {
	Bin      string // path to the restic binary
	Repo     string
	Password string
	CacheDir string   // empty means restic's default
	SFTPArgs []string // options that come before the command; empty for local targets
	SSHLog   string   // file that SFTPArgs make our SSH client log to; read when restic fails; empty if there is none
	// Threads is how many files restic reads and processor cores it uses at a time; 0
	// means restic's defaults.
	Threads int
	// Connections is how many connections SFTPArgs allow. There are at least so many
	// transfers at a time, and at least as many as Threads.
	Connections int
	// Check, if not nil, is asked before each run. If it returns an error, restic does not
	// start.
	Check func(context.Context) error

	Bucket *BucketAccess // set if Repo is in a bucket

	NoLock bool // read also while another restic cleans up, which may remove what is being read
}

// BucketAccess is how restic gets into a bucket.
type BucketAccess struct {
	KeyID, Secret string
	// Ask asks the storage if the bucket can be used, and returns an *Error if not. It is asked
	// before each run, as restic tries for 15 minutes before it gives up, and after one that
	// failed, as it may know why.
	Ask func(context.Context) error
}

// Run runs restic and calls onLine, which may be nil, with each complete line of
// stdout and each complete JSON line of stderr, where restic reports errors. "repair" has
// no JSON for what it finds, so there it is every line.
// onLine is called on the caller's goroutine, one line at a time. Lines of one
// stream arrive in order; the two streams may interleave in any way. A failure
// is an *Error.
func (r *Runner) Run(ctx context.Context, onLine func([]byte), args ...string) error {
	_, err := r.run(ctx, "", onLine, args...)
	return err
}

// cacheTries is how many times restic is started when another one is in the way of its cache.
const cacheTries = 3

// run is Run with text for stdin. It also returns the end of stderr, as restic
// reports some failures only there and exits with 0.
//
// It starts restic again if it ended because of a file in its cache. Every restic that
// loads the index first removes old packs from the cache. On Windows, a file that another
// one is removing at that moment cannot be looked at, "Access is denied", and restic
// 0.19.1 takes that as fatal. A restore during a backup can do that to either of them.
func (r *Runner) run(ctx context.Context, stdin string, onLine func([]byte), args ...string) (stderrText string, err error) {
	for try := 1; ; try++ {
		stderrText, err = r.runOnce(ctx, stdin, onLine, args...)
		if try == cacheTries || ctx.Err() != nil || !r.cacheInUse(err) {
			return stderrText, err
		}
	}
}

// cacheInUse tells whether restic could not look at or remove a file in its cache. The
// reason at the end may be in the language of the system, so it does not count.
func (r *Runner) cacheInUse(err error) bool {
	var e *Error
	cache := r.cacheDir()
	if !errors.As(err, &e) || cache == "" {
		return false
	}
	for _, op := range []string{"CreateFile ", "remove "} {
		if strings.HasPrefix(e.Message, op+cache+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

func (r *Runner) runOnce(ctx context.Context, stdin string, onLine func([]byte), args ...string) (stderrText string, err error) {
	if r.Check != nil {
		if err := r.Check(ctx); err != nil {
			e := &Error{Kind: CannotStart, ExitCode: -1, Message: err.Error()}
			if ctx.Err() != nil {
				e.Kind = Interrupted
			}
			return "", e
		}
	}
	if r.Bucket != nil {
		if err := r.Bucket.Ask(ctx); err != nil {
			return "", r.hideSecret(err)
		}
	}
	oldLog := r.clearSSHLog()
	options := slices.Clone(r.SFTPArgs)
	if r.Threads > 0 {
		backend, transfers := "local", r.Threads
		if strings.HasPrefix(r.Repo, "sftp:") {
			backend, transfers = "sftp", max(r.Threads, r.Connections)
		} else if r.Bucket != nil {
			backend, transfers = "s3", max(r.Threads, r.Connections)
		}
		options = append(options, "-o", fmt.Sprintf("%s.connections=%d", backend, transfers))
	}
	if r.NoLock {
		options = append(options, "--no-lock")
	}
	running, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	cmd := exec.CommandContext(running, r.Bin, append(options, args...)...)
	cmd.Env = r.env()
	cmd.Stdin = strings.NewReader(stdin)
	lines := &lineQueue{ready: make(chan struct{}, 1)}
	stderr := &tail{limit: stderrLimit}
	cmd.WaitDelay = waitDelay
	stopGently(cmd)

	errs := []io.Writer{stderr, &lineWriter{queue: lines, jsonOnly: len(args) == 0 || args[0] != "repair"}}
	if r.Bucket != nil {
		errs = append(errs, &ruleWatcher{refused: func(err *Error) { stop(err) }})
	}
	wait, err := start(cmd, &lineWriter{queue: lines}, io.MultiWriter(errs...))
	if err != nil {
		return "", r.failure(ctx, -1, "", err.Error())
	}
	done := make(chan error, 1)
	go func() { done <- wait() }()

	var final string
	handle := func() {
		for line := range bytes.Lines(lines.take()) {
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
		case <-lines.ready:
			handle()
		case waitErr := <-done:
			handle()
			code := cmd.ProcessState.ExitCode()
			text := stderr.String()
			if code == 0 {
				return text, nil
			}
			if text == "" && final == "" && waitErr != nil {
				text = waitErr.Error()
			}
			if rule := (*Error)(nil); ctx.Err() == nil && errors.As(context.Cause(running), &rule) {
				return text, r.hideSecret(rule)
			}
			return text, r.askWhy(ctx, r.failure(ctx, code, final, text+"\n"+r.readSSHLog(oldLog)))
		}
	}
}

// start starts cmd and copies its output. The returned function waits for cmd
// and for the output. It uses its own pipes, because Cmd.WaitDelay would give a
// child that holds them as long as restic gets to stop.
func start(cmd *exec.Cmd, stdout, stderr io.Writer) (wait func() error, err error) {
	var readers, writers []*os.File
	closeAll := func(files []*os.File) {
		for _, f := range files {
			f.Close()
		}
	}
	// Once started, restic has its own copies of the write ends.
	defer func() { closeAll(writers) }()
	var copies sync.WaitGroup
	for range 2 {
		pr, pw, err := os.Pipe()
		if err != nil {
			closeAll(readers)
			return nil, err
		}
		readers, writers = append(readers, pr), append(writers, pw)
	}
	cmd.Stdout, cmd.Stderr = writers[0], writers[1]
	if err := cmd.Start(); err != nil {
		closeAll(readers)
		return nil, err
	}
	copies.Go(func() { io.Copy(stdout, readers[0]) })
	copies.Go(func() { io.Copy(stderr, readers[1]) })
	return func() error {
		err := cmd.Wait()
		copied := make(chan struct{})
		go func() {
			copies.Wait()
			close(copied)
		}()
		select {
		case <-copied:
		case <-time.After(pipeDelay):
		}
		closeAll(readers) // ends a copy that a child is holding up
		<-copied
		return err
	}, nil
}

// clearSSHLog removes the log of an earlier run. It returns the size of what it
// could not remove, as on Windows an ssh that is still running holds the file.
func (r *Runner) clearSSHLog() (left int64) {
	if r.SSHLog == "" {
		return 0
	}
	os.Remove(r.SSHLog)
	if info, err := os.Stat(r.SSHLog); err == nil {
		left = info.Size()
	}
	return left
}

// NotePrefix starts a line in SSHLog that is not about why restic failed.
const NotePrefix = "note: "

// readSSHLog returns the end of what ssh logged after the first skip bytes. The
// lines look like those that restic relays when ssh writes to stderr. restic may
// exit before it has relayed them, but ssh logs before it lets go of restic.
func (r *Runner) readSSHLog(skip int64) string {
	if r.SSHLog == "" {
		return ""
	}
	f, err := os.Open(r.SSHLog)
	if err != nil {
		return ""
	}
	defer f.Close()
	if _, err := f.Seek(skip, io.SeekStart); err != nil {
		return ""
	}
	log := &tail{limit: stderrLimit}
	io.Copy(log, f)
	var b strings.Builder
	for line := range strings.Lines(log.String()) {
		if !strings.HasPrefix(line, NotePrefix) {
			b.WriteString(sshPrefix + line)
		}
	}
	return b.String()
}

func (r *Runner) failure(ctx context.Context, code int, stdout, stderr string) error {
	e := r.classify(code, stdout, stderr)
	if ctx.Err() != nil {
		e.Kind = Interrupted
	}
	if r.Password != "" {
		e.Message = strings.ReplaceAll(e.Message, r.Password, "***")
	}
	return r.hideSecret(e)
}

func (r *Runner) classify(code int, stdout, stderr string) *Error {
	return classify(code, stdout, stderr, r.localFull)
}

// cacheDir returns the folder of restic's cache, or "" if it is not known.
func (r *Runner) cacheDir() string {
	if r.CacheDir != "" {
		return filepath.Clean(r.CacheDir)
	}
	if dir, err := os.UserCacheDir(); err == nil {
		return filepath.Join(dir, "restic")
	}
	return ""
}

// localFull tells whether text says that there is no room for restic's cache or
// its temporary files.
func (r *Runner) localFull(text string) bool {
	path := `restic-temp-pack-[0-9]+`
	if cache := r.cacheDir(); cache != "" {
		path += "|" + regexp.QuoteMeta(cache+string(filepath.Separator)) + ".*"
	}
	full, err := regexp.Compile("(?i)(" + path + "): (no space left on device|disk quota exceeded|there is not enough space on the disk)")
	return err == nil && full.MatchString(text)
}

// env is the inherited environment with only our own RESTIC_ variables.
func (r *Runner) env() []string {
	env := slices.DeleteFunc(os.Environ(), func(v string) bool {
		// Names are case-insensitive on Windows.
		return strings.HasPrefix(strings.ToUpper(v), "RESTIC_")
	})
	if b := r.Bucket; b != nil {
		// What others have set for their programs, such as a region, is not for this storage.
		env = slices.DeleteFunc(env, func(v string) bool {
			v = strings.ToUpper(v)
			return strings.HasPrefix(v, "AWS_") || strings.HasPrefix(v, "MINIO_")
		})
		env = append(env, "AWS_ACCESS_KEY_ID="+b.KeyID, "AWS_SECRET_ACCESS_KEY="+b.Secret)
	}
	env = append(env, "RESTIC_REPOSITORY="+r.Repo, "RESTIC_PASSWORD="+r.Password)
	if r.CacheDir != "" {
		env = append(env, "RESTIC_CACHE_DIR="+r.CacheDir)
	}
	if r.Threads > 0 {
		env = append(env, fmt.Sprintf("RESTIC_READ_CONCURRENCY=%d", r.Threads),
			fmt.Sprintf("GOMAXPROCS=%d", min(r.Threads, runtime.NumCPU())))
	}
	return env
}

// lineQueue holds output until the caller takes it, so that a slow caller never
// blocks the pipes and loses lines when pipeDelay runs out.
type lineQueue struct {
	ready chan struct{} // signalled when there are lines

	mu    sync.Mutex
	lines []byte
}

func (q *lineQueue) add(lines []byte) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.lines = append(q.lines, lines...)
	select {
	case q.ready <- struct{}{}:
	default:
	}
}

// take returns the lines added since the last call.
func (q *lineQueue) take() []byte {
	q.mu.Lock()
	defer q.mu.Unlock()
	b := q.lines
	q.lines = nil
	return b
}

// lineWriter puts the complete lines of one stream in a queue.
type lineWriter struct {
	queue    *lineQueue
	jsonOnly bool
	partial  []byte
}

func (w *lineWriter) Write(p []byte) (int, error) {
	end := bytes.LastIndexByte(p, '\n') + 1
	if end == 0 {
		w.partial = append(w.partial, p...)
		return len(p), nil
	}
	lines := append(w.partial, p[:end]...)
	if w.jsonOnly {
		var kept []byte
		for line := range bytes.Lines(lines) {
			if line[0] == '{' && json.Valid(line) {
				kept = append(kept, line...)
			}
		}
		lines = kept
	}
	if len(lines) > 0 {
		w.queue.add(lines)
	}
	w.partial = append(w.partial[:0], p[end:]...)
	return len(p), nil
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
