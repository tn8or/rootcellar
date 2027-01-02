// SPDX-License-Identifier: MPL-2.0

// Package bucket asks an S3-compatible storage if its bucket can be used. restic does the rest,
// but it tries for 15 minutes before it tells that a key is wrong or that nobody answers.
package bucket

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// Keys are what a program logs in to the storage with.
type Keys struct{ ID, Secret string }

// NewKeys returns keys that a person has typed or pasted. Its errors do not repeat them.
func NewKeys(id, secret string) (Keys, error) {
	k := Keys{strings.TrimSpace(id), strings.TrimSpace(secret)}
	wrong := func(s string) bool {
		return s == "" || strings.ContainsFunc(s, func(r rune) bool { return r <= ' ' || r > '~' })
	}
	if wrong(k.ID) {
		return Keys{}, errors.New("the access key ID is missing, or has characters that do not belong in it")
	} else if wrong(k.Secret) {
		return Keys{}, errors.New("the secret access key is missing, or has characters that do not belong in it")
	}
	return k, nil
}

// Stored returns both parts as one text, so that they cannot be stored without each other.
func (k Keys) Stored() string { return k.ID + " " + k.Secret }

// ParseKeys reads what Stored returned.
func ParseKeys(stored string) (Keys, error) {
	id, secret, _ := strings.Cut(stored, " ")
	return NewKeys(id, secret)
}

const (
	algorithm  = "AWS4-HMAC-SHA256"
	timeFormat = "20060102T150405Z"
	// EmptyHash is the SHA-256 of a request without a body.
	EmptyHash = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
)

// sign signs a request without a body, by version 4 of Amazon's signatures.
func sign(r *http.Request, k Keys, region string, now time.Time) {
	stamp := now.UTC().Format(timeFormat)
	r.Header.Set("X-Amz-Date", stamp)
	r.Header.Set("X-Amz-Content-Sha256", EmptyHash)
	signed := []string{"host", "x-amz-content-sha256", "x-amz-date"}
	scope := stamp[:8] + "/" + region + "/s3/aws4_request"
	r.Header.Set("Authorization", fmt.Sprintf("%s Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		algorithm, k.ID, scope, strings.Join(signed, ";"), Signature(r, k.Secret, scope, signed)))
}

// Signature returns the signature of r, whose headers have the time and the hash of the body.
// scope is the day, the region and the service.
func Signature(r *http.Request, secret, scope string, signed []string) string {
	var headers strings.Builder
	for _, name := range signed {
		value := strings.Join(r.Header.Values(name), ",")
		if name == "host" {
			value = r.Host
		} else if name == "content-length" && value == "" {
			value = fmt.Sprint(r.ContentLength)
		}
		headers.WriteString(name + ":" + strings.TrimSpace(value) + "\n")
	}
	request := strings.Join([]string{r.Method, escapePath(r.URL.Path), canonicalQuery(r.URL.Query()),
		headers.String(), strings.Join(signed, ";"), r.Header.Get("X-Amz-Content-Sha256")}, "\n")
	hash := sha256.Sum256([]byte(request))
	text := strings.Join([]string{algorithm, r.Header.Get("X-Amz-Date"), scope, hex.EncodeToString(hash[:])}, "\n")
	key := []byte("AWS4" + secret)
	for _, part := range append(strings.Split(scope, "/"), text) {
		mac := hmac.New(sha256.New, key)
		mac.Write([]byte(part))
		key = mac.Sum(nil)
	}
	return hex.EncodeToString(key)
}

func canonicalQuery(q url.Values) string {
	var all []string
	for name, values := range q {
		for _, v := range values {
			all = append(all, escape(name)+"="+escape(v))
		}
	}
	slices.Sort(all)
	return strings.Join(all, "&")
}

// escapePath escapes a path as the signature wants it, which is more than Go does.
func escapePath(path string) string {
	parts := strings.Split(path, "/")
	for i := range parts {
		parts[i] = escape(parts[i])
	}
	return strings.Join(parts, "/")
}

func escape(s string) string { return strings.ReplaceAll(url.QueryEscape(s), "+", "%20") }
