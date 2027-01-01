// SPDX-License-Identifier: MPL-2.0

// Package bridge is the only way from the page in the window to the program: a name and
// JSON in, JSON out. Only the names that the program has given it can be called.
package bridge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"runtime/debug"
)

// Func answers one name. See Call.
type Func func(ctx context.Context, args json.RawMessage) (any, error)

// Call makes a Func of f. Arguments that f does not know are refused. The context ends
// when the page no longer waits for the answer.
func Call[A, R any](f func(context.Context, A) (R, error)) Func {
	return func(ctx context.Context, raw json.RawMessage) (any, error) {
		var args A
		if len(raw) > 0 {
			d := json.NewDecoder(bytes.NewReader(raw))
			d.DisallowUnknownFields()
			if err := d.Decode(&args); err != nil {
				return nil, internal("bad-arguments", err)
			}
		}
		return f(ctx, args)
	}
}

// Error is an error that the page shows. Another error gets the code "other" and its own
// text.
type Error struct {
	Code string `json:"code"`         // for the page
	Text string `json:"text"`         // what went wrong
	Do   string `json:"do,omitempty"` // what the person can do about it
}

func (e *Error) Error() string { return e.Text }

// internal is for a mistake in Rootcellar itself. The cause is only for the log.
func internal(code string, cause error) *Error {
	slog.Error("bridge", "code", code, "cause", cause)
	return &Error{Code: code, Text: "Something went wrong in Rootcellar."}
}

// maxBody is less than the 2 MB where WebView2 silently cuts a request.
const maxBody = 1 << 20

// Bridge answers the requests of the page.
type Bridge struct{ funcs map[string]Func }

// New returns a Bridge for these names.
func New(funcs map[string]Func) *Bridge { return &Bridge{funcs} }

type answer struct {
	Result any `json:"result"`
}

type failure struct {
	Error *Error `json:"error"`
}

func (b *Bridge) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Another page cannot send JSON without asking first, and nothing here says yes.
	kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	switch {
	case r.Method != http.MethodPost:
		http.Error(w, "only POST", http.StatusMethodNotAllowed)
		return
	case !fromOwnPage(r):
		http.Error(w, "only for the page of Rootcellar", http.StatusForbidden)
		return
	case kind != "application/json":
		http.Error(w, "only JSON", http.StatusUnsupportedMediaType)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if tooLarge := (*http.MaxBytesError)(nil); errors.As(err, &tooLarge) {
		http.Error(w, "too large", http.StatusRequestEntityTooLarge)
		return
	}
	var request struct {
		Name string          `json:"name"`
		Args json.RawMessage `json:"args"`
	}
	var out any
	if err == nil {
		err = json.Unmarshal(body, &request)
	}
	if err != nil {
		out = failure{internal("bad-request", err)}
	} else if result, err := b.call(r.Context(), request.Name, request.Args); err != nil {
		shown := (*Error)(nil)
		if !errors.As(err, &shown) {
			shown = &Error{Code: "other", Text: err.Error()}
		}
		out = failure{shown}
	} else {
		out = answer{Result: result}
	}
	text, err := json.Marshal(out)
	if err != nil {
		text, _ = json.Marshal(failure{internal("internal", err)})
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Write(text)
}

func (b *Bridge) call(ctx context.Context, name string, args json.RawMessage) (result any, err error) {
	f, ok := b.funcs[name]
	if !ok {
		return nil, internal("unknown-name", fmt.Errorf("%q", name))
	}
	defer func() {
		if p := recover(); p != nil { // which would end the program
			result, err = nil, internal("internal", fmt.Errorf("%v\n%s", p, debug.Stack()))
		}
	}()
	return f(ctx, args)
}

// fromOwnPage tells if the request is from the page of this program: wails://localhost on a
// Mac, http://wails.localhost on Windows. Not every request says where it is from.
func fromOwnPage(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	return err == nil && (u.Hostname() == "localhost" || u.Hostname() == "wails.localhost")
}
