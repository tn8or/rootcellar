// SPDX-License-Identifier: MPL-2.0

package ui

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/tn8or/rootcellar/desktop/internal/getback"
	"github.com/tn8or/rootcellar/internal/cli"
	"github.com/tn8or/rootcellar/internal/config"
)

func get(p *Page, method, path string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	p.ServeHTTP(w, httptest.NewRequest(method, "http://wails.localhost"+path, nil))
	return w
}

func TestPage(t *testing.T) {
	p := New(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("bridge")) }))
	for path, kind := range map[string]string{
		"/": "text/html", "/style.css": "text/css", "/app.js": "text/javascript", "/bridge.js": "text/javascript",
		"/paths.js": "text/javascript", "/setup.js": "text/javascript", "/folders.js": "text/javascript", "/restore.js": "text/javascript", "/suggestions.js": "text/javascript", "/texts.js": "text/javascript", "/icon.svg": "image/svg+xml", "/ground-light.svg": "image/svg+xml", "/ground-dark.svg": "image/svg+xml", "/bridge": "",
	} {
		w := get(p, http.MethodGet, path)
		if w.Code != http.StatusOK || !strings.HasPrefix(w.Header().Get("Content-Type"), kind) || w.Body.Len() == 0 {
			t.Errorf("%s: %d %s", path, w.Code, w.Header().Get("Content-Type"))
		}
		for _, rule := range []string{"default-src 'none'", "script-src 'self'", "connect-src 'self'", "form-action 'none'", "base-uri 'none'"} {
			if !strings.Contains(w.Header().Get("Content-Security-Policy"), rule) {
				t.Errorf("%s: no %s", path, rule)
			}
		}
		if w.Header().Get("X-Content-Type-Options") != "nosniff" || w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s: %v", path, w.Header())
		}
	}
	if got := get(p, http.MethodGet, "/bridge").Body.String(); got != "bridge" {
		t.Error(got)
	}
	// Above all not what Wails offers a page.
	for _, path := range []string{"/wails/runtime", "/wails/runtime.js", "/wails/custom.js", "/test/server.cjs", "/test/states.json", "/ui.go", "/ui_test.go", "/../ui.go", "/index.html/", "/bridge/x"} {
		if w := get(p, http.MethodGet, path); w.Code != http.StatusNotFound {
			t.Errorf("%s: %d", path, w.Code)
		}
	}
	if w := get(p, http.MethodPost, "/"); w.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST: %d", w.Code)
	}
}

// The tests of the page do not use Go, so this keeps what they show the page like the real
// thing.
func TestStatesOfThePage(t *testing.T) {
	sameAsSent(t, "test/states.json", new(map[string]cli.Overview))
	sameAsSent(t, "test/setup.json", new(struct {
		Preview   cli.Preview  `json:"preview"`
		Converted cli.Preview  `json:"converted"`
		Odd       cli.Preview  `json:"odd"`
		Others    cli.Imported `json:"others"`

		Begun    cli.NewSetup       `json:"begun"`
		OnServer cli.NewSetup       `json:"onServer"`
		InBucket cli.NewSetup       `json:"inBucket"`
		OnDisk   cli.NewSetup       `json:"onDisk"`
		Offered  cli.OfferedServer  `json:"offered"`
		Key      cli.OwnKey         `json:"key"`
		Code     cli.NewCode        `json:"code"`
		Home     cli.FolderSettings `json:"home"`
	}))
	sameAsSent(t, "test/folders.json", new(struct {
		Settings cli.FolderSettings `json:"settings"`
		Odd      cli.FolderSettings `json:"odd"`
		Picked   cli.PickedFolder   `json:"picked"`
		Rules    []cli.Rule         `json:"rules"`
		Within   []cli.Within       `json:"within"`

		Suggestions []config.SuggestionGroup `json:"suggestions"`
	}))
	sameAsSent(t, "test/history.json", new(struct {
		History    cli.Runs       `json:"history"`
		None       cli.Runs       `json:"none"`
		Off        cli.Runs       `json:"off"`
		Files      cli.RunDetails `json:"files"`
		Failed     cli.RunDetails `json:"failed"`
		NoSnapshot cli.RunDetails `json:"noSnapshot"`
	}))
	sameAsSent(t, "test/restore.json", new(struct {
		History     cli.History     `json:"history"`
		Others      cli.History     `json:"others"`
		Odd         cli.History     `json:"odd"`
		Top         getback.Listing `json:"top"`
		Work        getback.Listing `json:"work"`
		OddFolder   getback.Listing `json:"oddFolder"`
		Empty       getback.Listing `json:"empty"`
		Place       getback.Place   `json:"place"`
		None        getback.State   `json:"none"`
		Looking     getback.State   `json:"looking"`
		Fetching    getback.State   `json:"fetching"`
		RoomUnknown getback.State   `json:"roomUnknown"`
		Cleanup     getback.State   `json:"cleanup"`
		OldName     getback.State   `json:"oldName"`
		Refused     getback.State   `json:"refused"`
		Checking    getback.State   `json:"checking"`
		Done        getback.State   `json:"done"`
		NoFiles     getback.State   `json:"noFiles"`
		Partly      getback.State   `json:"partly"`
		Stopped     getback.State   `json:"stopped"`
		Nothing     getback.State   `json:"nothing"`
		Photos      cli.History     `json:"photos"`
		PhotosTop   getback.Listing `json:"photosTop"`
		Old         cli.OldBackups  `json:"old"`
		Deleted     cli.Deleted     `json:"deleted"`
	}))
}

// sameAsSent checks that a file has all that the program sends, and nothing else.
func sameAsSent(t *testing.T, file string, sent any) {
	t.Helper()
	text, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	d := json.NewDecoder(bytes.NewReader(text))
	d.DisallowUnknownFields()
	if err := d.Decode(sent); err != nil {
		t.Fatal(err)
	}
	var got, want any
	again, err := json.Marshal(sent)
	if err := errors.Join(err, json.Unmarshal(again, &got), json.Unmarshal(text, &want)); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s lacks something that the program sends", file)
	}
}

// The policy would stop these, but only when the page runs.
func TestPageHasNothingInline(t *testing.T) {
	html, err := files.ReadFile("index.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, wrong := range []string{`(?i)\son\w+=`, `(?i)\sstyle=`, `(?i)<style`, `(?i)<script[^>]*>[^<]`, `(?i)https?://`} {
		if found := regexp.MustCompile(wrong).Find(html); found != nil {
			t.Errorf("index.html has %q", found)
		}
	}
}

func TestLeft(t *testing.T) {
	p := New(nil)
	load := func() { get(p, http.MethodGet, "/") }
	check := func(what string, want bool) {
		t.Helper()
		if got := p.Left(); got != want {
			t.Errorf("%s: %v", what, got)
		}
	}
	load()
	check("the own page", false)
	get(p, http.MethodGet, "/style.css")
	check("another page", true)
	load()
	check("back again", false)
	check("another page again", true)
	check("the way back failed", false) // and would fail for ever
	load()
	check("back at last", false)
	check("another page after that", true)
}
