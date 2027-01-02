// SPDX-License-Identifier: MPL-2.0

// Package ui has the page in the window.
package ui

import (
	"embed"
	"net/http"
	"path"
	"sync"

	"github.com/tn8or/rootcellar/assets/icon"
)

//go:embed *.html *.css *.js *.svg
var files embed.FS

// policy lets the page use its own files and nothing else.
const policy = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; connect-src 'self'; " +
	"base-uri 'none'; form-action 'none'; frame-ancestors 'none'"

var kinds = map[string]string{
	".html": "text/html; charset=utf-8",
	".css":  "text/css; charset=utf-8",
	".js":   "text/javascript; charset=utf-8",
	".svg":  "image/svg+xml",
}

// Page answers all requests of the window.
type Page struct {
	bridge http.Handler

	mu     sync.Mutex
	loaded bool // since the last call of Left
	lost   bool // Left has said so, and the page was not loaded since
}

// New returns a Page that sends the calls to the program to bridge.
func New(bridge http.Handler) *Page { return &Page{bridge: bridge} }

func (p *Page) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Content-Security-Policy", policy)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "no-store") // or a new version could show the old page
	if r.URL.Path == "/bridge" {
		p.bridge.ServeHTTP(w, r)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "only GET", http.StatusMethodNotAllowed)
		return
	}
	var content []byte
	kind := ""
	switch r.URL.Path {
	case "/":
		p.mu.Lock()
		p.loaded, p.lost = true, false
		p.mu.Unlock()
		content, _ = files.ReadFile("index.html")
		kind = kinds[".html"]
	case "/icon.svg":
		content, kind = icon.App, "image/svg+xml"
	default:
		content, _ = files.ReadFile(r.URL.Path[1:])
		kind = kinds[path.Ext(r.URL.Path)]
	}
	if content == nil {
		http.NotFound(w, r)
		return
	}
	h.Set("Content-Type", kind)
	w.Write(content)
}

// Left is for when the window has loaded something, and tells if that was not this page, so
// that the window must go back. If the way back fails too, it says no, or it would go on
// for ever.
func (p *Page) Left() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	left := !p.loaded && !p.lost
	p.lost = p.lost || left
	p.loaded = false
	return left
}
