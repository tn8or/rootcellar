// SPDX-License-Identifier: MPL-2.0

package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func testBridge() *Bridge {
	return New(map[string]Func{
		"greet": Call(func(_ context.Context, args struct{ Name string }) (string, error) {
			return "Hello " + args.Name, nil
		}),
		"nothing": Call(func(context.Context, struct{}) (any, error) { return nil, nil }),
		"refuse": Call(func(context.Context, struct{}) (any, error) {
			return nil, &Error{Code: "wrong-password", Text: "That password is not right.", Do: "Try again."}
		}),
		"fail":  Call(func(context.Context, struct{}) (any, error) { return nil, errors.New("the disk <b>is</b> full") }),
		"panic": Call(func(context.Context, struct{}) (any, error) { panic("secret") }),
		"odd":   Call(func(context.Context, struct{}) (any, error) { return func() {}, nil }),
	})
}

func post(body string, change func(*http.Request)) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "http://wails.localhost/bridge", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if change != nil {
		change(r)
	}
	w := httptest.NewRecorder()
	testBridge().ServeHTTP(w, r)
	return w
}

func TestBridge(t *testing.T) {
	for body, want := range map[string]string{
		`{"name":"greet","args":{"name":"Æ \"<b>\" 🥕"}}`: `{"result":"Hello Æ \"\u003cb\u003e\" 🥕"}`,
		`{"name":"nothing"}`:               `{"result":null}`,
		`{"name":"nothing","args":null}`:   `{"result":null}`,
		`{"name":"refuse","args":{}}`:      `{"error":{"code":"wrong-password","text":"That password is not right.","do":"Try again."}}`,
		`{"name":"fail"}`:                  `{"error":{"code":"other","text":"the disk \u003cb\u003eis\u003c/b\u003e full"}}`,
		`{"name":"panic"}`:                 `{"error":{"code":"internal","text":"Something went wrong in Rootcellar."}}`,
		`{"name":"odd"}`:                   `{"error":{"code":"internal","text":"Something went wrong in Rootcellar."}}`,
		`{"name":"Greet"}`:                 `{"error":{"code":"unknown-name","text":"Something went wrong in Rootcellar."}}`,
		`{"name":""}`:                      `{"error":{"code":"unknown-name","text":"Something went wrong in Rootcellar."}}`,
		`{"name":"greet","args":{"x":1}}`:  `{"error":{"code":"bad-arguments","text":"Something went wrong in Rootcellar."}}`,
		`{"name":"greet","args":[1]}`:      `{"error":{"code":"bad-arguments","text":"Something went wrong in Rootcellar."}}`,
		`{"name":"greet","args":{}} extra`: `{"error":{"code":"bad-request","text":"Something went wrong in Rootcellar."}}`,
		`nonsense`:                         `{"error":{"code":"bad-request","text":"Something went wrong in Rootcellar."}}`,
	} {
		w := post(body, nil)
		if got := strings.TrimSpace(w.Body.String()); w.Code != http.StatusOK || got != want || !json.Valid([]byte(got)) {
			t.Errorf("%s: %d %s, want %s", body, w.Code, got, want)
		}
	}
}

// Another page may not reach the program, should the window ever show one.
func TestBridgeRefuses(t *testing.T) {
	const body = `{"name":"nothing"}`
	set := func(name, value string) func(*http.Request) {
		return func(r *http.Request) { r.Header.Set(name, value) }
	}
	for what, test := range map[string]struct {
		change func(*http.Request)
		code   int
	}{
		"own page":         {set("Origin", "http://wails.localhost"), http.StatusOK},
		"own page, Mac":    {set("Origin", "wails://localhost"), http.StatusOK},
		"other page":       {set("Origin", "https://example.com"), http.StatusForbidden},
		"page with a name": {set("Origin", "http://wails.localhost.example.com"), http.StatusForbidden},
		"own computer":     {set("Origin", "http://localhost"), http.StatusForbidden},
		"a port on it":     {set("Origin", "http://localhost:8080"), http.StatusForbidden},
		"port, own name":   {set("Origin", "http://wails.localhost:8080"), http.StatusForbidden},
		"https, own name":  {set("Origin", "https://wails.localhost"), http.StatusForbidden},
		"no page":          {set("Origin", "null"), http.StatusForbidden},
		"a form":           {set("Content-Type", "text/plain"), http.StatusUnsupportedMediaType},
		"GET":              {func(r *http.Request) { r.Method = http.MethodGet }, http.StatusMethodNotAllowed},
	} {
		if w := post(body, test.change); w.Code != test.code {
			t.Errorf("%s: %d, want %d", what, w.Code, test.code)
		}
	}
	if w := post(`{"name":"`+strings.Repeat("a", maxBody)+`"}`, nil); w.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("a large request: %d", w.Code)
	}
}
