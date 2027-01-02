// SPDX-License-Identifier: MPL-2.0

package photos

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// helperName is the program in Rootcellar.app that talks to Photos. Only Apple's own
// languages can do that, so it is apart. Its source is packaging/macos/photos/main.swift.
const helperName = "rootcellar-photos"

// ErrNoHelper means that this is not the Mac app.
var ErrNoHelper = errors.New("only Rootcellar.app can read the Photos library, and not the program by itself")

// Opener returns what opens the Photos library of this computer, or nil if it is no Mac.
func Opener() func(ctx context.Context, dir string) (Source, error) {
	if runtime.GOOS != "darwin" {
		return nil
	}
	return func(ctx context.Context, dir string) (Source, error) {
		program, err := os.Executable()
		if err != nil {
			return nil, err
		}
		helper, err := Helper(program)
		if err != nil {
			return nil, err
		}
		return OpenHelper(ctx, helper, dir)
	}
}

// Helper returns the program that OpenHelper needs, given this program.
func Helper(program string) (string, error) {
	if real, err := filepath.EvalSymlinks(program); err == nil {
		program = real
	}
	path := filepath.Join(filepath.Dir(program), helperName)
	if _, err := os.Stat(path); err != nil {
		return "", ErrNoHelper
	}
	return path, nil
}

// helper is the running program. It gets one request on each line, and answers each with a
// line, in any order.
type helper struct {
	cmd *exec.Cmd
	in  io.WriteCloser

	mu      sync.Mutex
	next    int
	waiting map[int]chan answer
	ended   chan struct{} // closed when it answers no more
}

type request struct {
	ID    int      `json:"id"`
	Do    string   `json:"do"`
	Asset string   `json:"asset,omitempty"`
	IDs   []string `json:"ids,omitempty"`
	Type  string   `json:"type,omitempty"`
	Name  string   `json:"name,omitempty"`
	To    string   `json:"to,omitempty"` // a file, or a folder to tell the space of
	Size  int64    `json:"size,omitempty"`
	Floor int64    `json:"floor,omitempty"`
}

type answer struct {
	ID    int `json:"id"`
	Error *struct {
		Kind string `json:"kind"` // a key in helperErrors, or anything else
		Text string `json:"text"`
	} `json:"error"`
	Result json.RawMessage `json:"result"`
}

var helperErrors = map[string]error{"refused": ErrRefused, "space": ErrNoSpace, "cloud": ErrNoCloud}

// OpenHelper starts the program at path. dir is a folder on the disk whose space counts.
// It ends with ctx.
func OpenHelper(ctx context.Context, path, dir string) (Source, error) {
	cmd := exec.CommandContext(ctx, path)
	cmd.WaitDelay = 5 * time.Second
	cmd.Stderr = helperLog{}
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	h := &helper{cmd: cmd, in: in, waiting: map[int]chan answer{}, ended: make(chan struct{})}
	go h.read(out)
	return source{h, dir}, nil
}

type helperLog struct{}

func (helperLog) Write(b []byte) (int, error) {
	log.Printf("photos: %s", strings.TrimSpace(string(b)))
	return len(b), nil
}

func (h *helper) read(out io.Reader) {
	defer close(h.ended)
	lines := bufio.NewReader(out)
	for {
		line, err := lines.ReadBytes('\n')
		if err != nil {
			return
		}
		var a answer
		if err := json.Unmarshal(line, &a); err != nil {
			continue // something that macOS wrote
		}
		h.mu.Lock()
		to := h.waiting[a.ID]
		delete(h.waiting, a.ID)
		h.mu.Unlock()
		if to != nil {
			to <- a
		}
	}
}

// ask sends a request and stores the result in v.
func (h *helper) ask(ctx context.Context, r request, v any) error {
	to := make(chan answer, 1)
	h.mu.Lock()
	h.next++
	r.ID = h.next
	h.waiting[r.ID] = to
	b, err := json.Marshal(r)
	if err == nil {
		_, err = h.in.Write(append(b, '\n'))
	}
	h.mu.Unlock()
	if err != nil {
		return fmt.Errorf("%w: %v", ErrStopped, err)
	}
	var a answer
	select {
	case a = <-to:
	case <-ctx.Done():
		return ctx.Err()
	case <-h.ended:
		select {
		case a = <-to: // just before
		default:
			return ErrStopped
		}
	}
	if a.Error != nil {
		if known := helperErrors[a.Error.Kind]; known != nil {
			if a.Error.Text == "" {
				return known
			}
			return fmt.Errorf("%w: %s", known, a.Error.Text)
		}
		return errors.New(a.Error.Text)
	}
	if v == nil {
		return nil
	}
	return json.Unmarshal(a.Result, v)
}

// source is the helper as a Source.
type source struct {
	*helper
	dir string
}

func (s source) Authorize(ctx context.Context) error {
	return s.ask(ctx, request{Do: "authorize"}, nil)
}

func (s source) Assets(ctx context.Context) (all []Asset, err error) {
	// In milliseconds, as a number with decimals could be another one after a round trip.
	var listed []struct {
		ID       string `json:"id"`
		Created  *int64 `json:"created"`
		Modified *int64 `json:"modified"`
		Favorite bool   `json:"favorite"`
	}
	if err := s.ask(ctx, request{Do: "assets"}, &listed); err != nil {
		return nil, err
	}
	for _, l := range listed {
		a := Asset{ID: l.ID, Favorite: l.Favorite}
		if l.Created != nil {
			a.Created = time.UnixMilli(*l.Created).UTC()
		}
		if l.Modified != nil {
			a.Modified = time.UnixMilli(*l.Modified).UTC()
		} else { // zero means that it is not fetched
			a.Modified = time.Unix(0, 0).UTC()
		}
		all = append(all, a)
	}
	return all, nil
}

func (s source) CloudIDs(ctx context.Context, ids []string) (of map[string]string, err error) {
	err = s.ask(ctx, request{Do: "cloud-ids", IDs: ids}, &of)
	return of, err
}

func (s source) Resources(ctx context.Context, id string) (all []Resource, err error) {
	err = s.ask(ctx, request{Do: "resources", Asset: id}, &all)
	return all, err
}

func (s source) Fetch(ctx context.Context, id string, r Resource, to string, floor int64) (f Fetched, err error) {
	err = s.ask(ctx, request{Do: "fetch", Asset: id, Type: r.Type, Name: r.Name, To: to, Floor: floor}, &f)
	return f, err
}

func (s source) Albums(ctx context.Context) (all []Album, err error) {
	err = s.ask(ctx, request{Do: "albums"}, &all)
	return all, err
}

func (s source) Space(ctx context.Context) (sp Space, err error) {
	err = s.ask(ctx, request{Do: "space", To: s.dir}, &sp)
	return sp, err
}

// Close ends the program. Without input, it ends by itself.
func (s source) Close() error {
	s.in.Close()
	select {
	case <-s.ended:
	case <-time.After(5 * time.Second):
		s.cmd.Process.Kill()
		<-s.ended
	}
	return s.cmd.Wait()
}
