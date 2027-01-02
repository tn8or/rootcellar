// SPDX-License-Identifier: MPL-2.0

package config

import (
	"strings"
	"testing"
)

func TestBucketTarget(t *testing.T) {
	for _, c := range []struct {
		text, again string
		want        Target
	}{
		{text: "s3:https://abc.eu.r2.cloudflarestorage.com/my-backups/anna", want: Target{Host: "abc.eu.r2.cloudflarestorage.com", Port: 443, Bucket: "my-backups", Path: "anna"}},
		{text: "s3:http://nas.local:9000/b/home/anna/", again: "s3:http://nas.local:9000/b/home/anna", want: Target{Host: "nas.local", Port: 9000, Bucket: "b", Path: "home/anna", Plain: true}},
		{text: "s3:https://s3.example.com:443/b", again: "s3:https://s3.example.com/b", want: Target{Host: "s3.example.com", Port: 443, Bucket: "b"}},
		{text: "s3:https://s3.example.com/b/my%20pc", want: Target{Host: "s3.example.com", Port: 443, Bucket: "b", Path: "my pc"}},
	} {
		got, err := parseTarget(c.text, "/home/anna")
		if err != nil || got != c.want {
			t.Errorf("%s: %+v, %v", c.text, got, err)
			continue
		}
		if !got.IsBucket() || got.IsServer() || got.IsLocal() {
			t.Errorf("%s is not known as a bucket", c.text)
		}
		if c.again == "" {
			c.again = c.text
		}
		if again := got.BucketURL(); again != c.again {
			t.Errorf("%s is written as %s", c.text, again)
		}
	}
}

func TestWrongBucketTarget(t *testing.T) {
	for _, text := range []string{
		"s3:", "s3:https://", "s3:https://host", "s3:https://host/", "s3:https:///bucket", "s3:ftp://host/bucket", "s3://bucket/path", "s3:host/bucket",
		"s3:https://KEY:hunter2@host/bucket", "s3:https://host/bucket?key=hunter2", "s3:https://host/bucket#x", "s3:https://host:0/bucket",
		"s3:https://host/bucket/../other", "s3:https://host/bucket//a", "s3:https://host/bucket/%0a", "s3:https://ho st/bucket",
	} {
		_, err := parseTarget(text, "/home/anna")
		if err == nil {
			t.Errorf("%s was accepted", text)
		} else if strings.Contains(err.Error(), "hunter2") {
			t.Errorf("the error repeats a secret: %v", err)
		}
	}
}

// What was fingerprinted before there were buckets must not change, or each computer looks as
// if it runs with an old configuration.
func TestKindsOfTarget(t *testing.T) {
	server, err := parseTarget("sftp://u@host/backup", "/home/anna")
	if err != nil || !server.IsServer() || server.IsBucket() || server.IsLocal() {
		t.Errorf("%+v, %v", server, err)
	}
	if local := (Target{Path: "/disk"}); !local.IsLocal() || local.IsServer() || local.IsBucket() {
		t.Errorf("%+v", local)
	}
}

func TestBucketForAnotherSystem(t *testing.T) {
	out, err := ForHomeFolder([]byte("target: s3:https://host/bucket/pc\nfolders: [{path: /home/anna}]\n"), "windows")
	if err != nil || !strings.Contains(string(out), "s3:https://host/bucket/pc") {
		t.Errorf("%v\n%s", err, out)
	}
}
