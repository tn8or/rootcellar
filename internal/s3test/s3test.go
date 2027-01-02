// SPDX-License-Identifier: MPL-2.0

// Package s3test is a small S3-compatible storage for tests. It has what restic uses, and can
// fail in the ways that a real one does. Its rules against deletion work as those of
// Cloudflare R2: https://developers.cloudflare.com/r2/buckets/bucket-locks/
package s3test

import (
	"bufio"
	"bytes"
	"crypto/md5"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tn8or/rootcellar/internal/bucket"
)

// The bucket of a new server, and its keys.
const (
	Bucket = "backups"
	KeyID  = "TESTKEYID"
	Secret = "test-secret/with+signs"
)

// Server is a storage with one bucket. Its fields may be changed through Set.
type Server struct {
	URL string

	mu      sync.Mutex
	objects map[string]object
	state   State
}

type object struct {
	data []byte
	made time.Time
}

// State is how the server behaves.
type State struct {
	Keys     bucket.Keys
	NoBucket bool
	Down     bool     // it drops every connection
	ReadOnly bool     // the keys may not write or delete
	Kept     []string // objects that begin with these cannot be replaced or deleted
	// Before, if set, sees each request first.
	Before func(s *State, r *http.Request)
	// Lose, if set, tells whether the connection is lost when a request is done, but before
	// the answer.
	Lose func(r *http.Request) bool
}

// New starts a server, which stops with the test.
func New(t testing.TB) *Server {
	s := &Server{objects: map[string]object{}, state: State{Keys: bucket.Keys{ID: KeyID, Secret: Secret}}}
	h := httptest.NewServer(s)
	t.Cleanup(h.Close)
	s.URL = h.URL
	return s
}

// Target is the setting for a folder in the bucket.
func (s *Server) Target(folder string) string { return "s3:" + s.URL + "/" + Bucket + "/" + folder }

// Set changes how the server behaves.
func (s *Server) Set(change func(*State)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	change(&s.state)
}

// Names returns the names of the objects that begin with prefix, in order.
func (s *Server) Names(prefix string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var names []string
	for _, name := range slices.Sorted(maps.Keys(s.objects)) {
		if strings.HasPrefix(name, prefix) {
			names = append(names, name)
		}
	}
	return names
}

// Remove removes an object, whatever the rules are.
func (s *Server) Remove(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.objects, name)
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	if s.state.Before != nil {
		s.state.Before(&s.state, r)
	}
	state := s.state
	s.mu.Unlock()
	if state.Down {
		panic(http.ErrAbortHandler)
	}
	if state.Lose != nil && state.Lose(r) {
		defer panic(http.ErrAbortHandler)
		w = httptest.NewRecorder()
	}
	if code, text := refusal(r, state.Keys); code != "" {
		fail(w, http.StatusForbidden, code, text)
		return
	}
	name, key, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if name != Bucket || state.NoBucket {
		fail(w, http.StatusNotFound, "NoSuchBucket", "The specified bucket does not exist.")
		return
	}
	writes := r.Method == http.MethodPut || r.Method == http.MethodDelete
	if writes && state.ReadOnly {
		fail(w, http.StatusForbidden, "AccessDenied", "Access Denied")
		return
	}
	switch {
	case key == "" && r.Method == http.MethodGet && r.URL.Query().Has("location"):
		fmt.Fprint(w, `<LocationConstraint xmlns="http://s3.amazonaws.com/doc/2006-03-01/">auto</LocationConstraint>`)
	case key == "" && r.Method == http.MethodGet:
		s.list(w, r)
	case key == "" && r.Method == http.MethodHead:
	case key != "" && writes:
		s.change(w, r, key, state.Kept)
	case key != "" && (r.Method == http.MethodGet || r.Method == http.MethodHead):
		s.mu.Lock()
		o, ok := s.objects[key]
		s.mu.Unlock()
		if !ok {
			fail(w, http.StatusNotFound, "NoSuchKey", "The specified key does not exist.")
			return
		}
		w.Header().Set("ETag", o.tag())
		http.ServeContent(w, r, "", o.made, bytes.NewReader(o.data))
	default:
		fail(w, http.StatusNotImplemented, "NotImplemented", "The test server does not have this.")
	}
}

func (o object) tag() string {
	sum := md5.Sum(o.data)
	return `"` + hex.EncodeToString(sum[:]) + `"`
}

// change stores or deletes an object.
func (s *Server) change(w http.ResponseWriter, r *http.Request, key string, kept []string) {
	data, err := body(r)
	if err != nil {
		fail(w, http.StatusBadRequest, "IncompleteBody", err.Error())
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, there := s.objects[key]
	if there && slices.ContainsFunc(kept, func(prefix string) bool { return strings.HasPrefix(key, prefix) }) {
		fail(w, http.StatusConflict, "ObjectLockedByBucketPolicy", "The object is locked by the bucket policy.")
		return
	}
	if r.Method == http.MethodDelete {
		delete(s.objects, key)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	o := object{data, time.Now()}
	s.objects[key] = o
	w.Header().Set("ETag", o.tag())
}

// body returns the content of a request, which may come in signed pieces.
func body(r *http.Request) ([]byte, error) {
	if !strings.HasPrefix(r.Header.Get("X-Amz-Content-Sha256"), "STREAMING-") {
		return io.ReadAll(r.Body)
	}
	var data []byte
	in := bufio.NewReader(r.Body)
	for {
		line, err := in.ReadString('\n')
		if err != nil {
			return nil, err
		}
		digits, _, _ := strings.Cut(strings.TrimSpace(line), ";")
		n, err := strconv.ParseInt(digits, 16, 32)
		if err != nil || n == 0 {
			return data, err
		}
		piece := make([]byte, n+2) // with the end of the line
		if _, err := io.ReadFull(in, piece); err != nil {
			return nil, err
		}
		data = append(data, piece[:n]...)
	}
}

type listed struct {
	XMLName     xml.Name `xml:"ListBucketResult"`
	Name        string
	Prefix      string
	KeyCount    int
	IsTruncated bool
	Contents    []content
}

type content struct {
	Key          string
	LastModified string
	ETag         string
	Size         int
}

// list lists everything at once, also when less was asked for.
func (s *Server) list(w http.ResponseWriter, r *http.Request) {
	prefix := r.URL.Query().Get("prefix")
	all := listed{Name: Bucket, Prefix: prefix}
	for _, name := range s.Names(prefix) {
		s.mu.Lock()
		o := s.objects[name]
		s.mu.Unlock()
		all.Contents = append(all.Contents, content{name, o.made.UTC().Format(time.RFC3339), o.tag(), len(o.data)})
	}
	all.KeyCount = len(all.Contents)
	w.Header().Set("Content-Type", "application/xml")
	xml.NewEncoder(w).Encode(all)
}

// refusal tells why the signature of r is not accepted, or returns "".
func refusal(r *http.Request, keys bucket.Keys) (code, text string) {
	part := map[string]string{}
	_, rest, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	for _, p := range strings.Split(rest, ",") {
		name, value, _ := strings.Cut(strings.TrimSpace(p), "=")
		part[name] = value
	}
	id, scope, _ := strings.Cut(part["Credential"], "/")
	if id != keys.ID {
		return "InvalidAccessKeyId", "The AWS Access Key Id you provided does not exist in our records."
	}
	if bucket.Signature(r, keys.Secret, scope, strings.Split(part["SignedHeaders"], ";")) != part["Signature"] {
		return "SignatureDoesNotMatch", "The request signature we calculated does not match the signature you provided. Check your key and signing method."
	}
	return "", ""
}

func fail(w http.ResponseWriter, status int, code, text string) {
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(status)
	xml.NewEncoder(w).Encode(struct {
		XMLName xml.Name `xml:"Error"`
		Code    string
		Message string
	}{Code: code, Message: text})
}
