// SPDX-License-Identifier: MPL-2.0

package bucket_test

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/tn8or/rootcellar/internal/bucket"
	"github.com/tn8or/rootcellar/internal/config"
	"github.com/tn8or/rootcellar/internal/restic"
	"github.com/tn8or/rootcellar/internal/s3test"
)

func target(t *testing.T, text string) config.Target {
	t.Helper()
	c, err := config.Parse([]byte("target: "+text+"\nfolders: [{path: "+t.TempDir()+"}]\n"), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return c.Target
}

func TestCheck(t *testing.T) {
	s := s3test.New(t)
	good := bucket.Keys{ID: s3test.KeyID, Secret: s3test.Secret}
	there := target(t, `"`+s.Target("anna's pc+1 æ")+`"`)
	for _, c := range []struct {
		name   string
		keys   bucket.Keys
		change func(*s3test.State)
		want   restic.Kind
	}{
		{name: "good", keys: good, want: -1},
		{name: "wrong secret", keys: bucket.Keys{ID: s3test.KeyID, Secret: "hunter2"}, want: restic.KeyRejected},
		{name: "wrong ID", keys: bucket.Keys{ID: "nobody", Secret: s3test.Secret}, want: restic.KeyRejected},
		{name: "no bucket", keys: good, change: func(s *s3test.State) { s.NoBucket = true }, want: restic.NoBucket},
		{name: "down", keys: good, change: func(s *s3test.State) { s.Down = true }, want: restic.Offline},
	} {
		if c.change != nil {
			s.Set(c.change)
		}
		err := bucket.Check(t.Context(), there, c.keys)
		if c.want == -1 && err != nil || c.want != -1 && (err == nil || restic.KindOf(err) != c.want) {
			t.Errorf("%s: %v (%v)", c.name, err, restic.KindOf(err))
		}
		if err != nil && strings.Contains(err.Error(), "hunter2") {
			t.Errorf("%s: the error has the secret: %v", c.name, err)
		}
	}
}

func TestCheckNobodyThere(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := l.Addr().String()
	l.Close()
	if err := bucket.Check(t.Context(), target(t, "s3:http://"+address+"/b"), bucket.Keys{ID: "a", Secret: "b"}); restic.KindOf(err) != restic.Offline {
		t.Errorf("%v (%v)", err, restic.KindOf(err))
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := bucket.Check(ctx, target(t, "s3:http://"+address+"/b"), bucket.Keys{ID: "a", Secret: "b"}); restic.KindOf(err) != restic.Interrupted {
		t.Errorf("stopped: %v (%v)", err, restic.KindOf(err))
	}
}

// Only what is certain stops restic. It knows more about the storages than we do.
func TestCheckAnswers(t *testing.T) {
	for _, c := range []struct {
		status     int
		body, name string
		want       restic.Kind
	}{
		{status: 401, body: "<Error><Code>Unauthorized</Code><Message>Unauthorized</Message></Error>", want: restic.KeyRejected},
		{status: 403, body: "<Error><Code>AccessDenied</Code><Message>Access Denied</Message></Error>", want: restic.KeyRejected},
		{status: 403, body: "<Error><Code>RequestTimeTooSkewed</Code></Error>", want: restic.CannotStart},
		{status: 400, body: "<Error><Code>InvalidArgument</Code><Message>Credential access key has length 5, should be 32</Message></Error>", want: restic.KeyRejected},
		{status: 400, body: "<Error><Code>InvalidArgument</Code><Message>max-keys is wrong</Message></Error>", want: -1},
		{status: 400, body: "<Error><Code>InvalidBucketName</Code></Error>", want: restic.NoBucket},
		{status: 403, body: "", want: -1},
		{status: 400, body: "<Error><Code>AuthorizationHeaderMalformed</Code><Region>eu-west-1</Region></Error>", want: -1},
		{status: 301, body: "<Error><Code>PermanentRedirect</Code></Error>", want: -1},
		{status: 503, body: "<Error><Code>SlowDown</Code></Error>", want: -1},
		{status: 404, body: "<html>not a storage</html>", want: -1},
	} {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(c.status)
			w.Write([]byte(c.body))
		}))
		err := bucket.Check(t.Context(), target(t, "s3:"+s.URL+"/b"), bucket.Keys{ID: "a", Secret: "b"})
		if c.want == -1 && err != nil || c.want != -1 && (err == nil || restic.KindOf(err) != c.want) {
			t.Errorf("%d %s: %v (%v)", c.status, c.body, err, restic.KindOf(err))
		}
		s.Close()
	}
}

// The example is from Amazon's own documentation of the signature:
// https://docs.aws.amazon.com/AmazonS3/latest/API/sig-v4-header-based-auth.html
func TestSignature(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "https://examplebucket.s3.amazonaws.com/?max-keys=2&prefix=J", nil)
	r.Header.Set("X-Amz-Date", time.Date(2013, 5, 24, 0, 0, 0, 0, time.UTC).Format("20060102T150405Z"))
	r.Header.Set("X-Amz-Content-Sha256", bucket.EmptyHash)
	got := bucket.Signature(r, "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY", "20130524/us-east-1/s3/aws4_request", []string{"host", "x-amz-content-sha256", "x-amz-date"})
	if want := "34b48302e7b5fa45bde8084f4b7868a86f0a534bc59db6670ed5711ef69dc6f7"; got != want {
		t.Errorf("got %s", got)
	}
}

func TestKeys(t *testing.T) {
	k, err := bucket.NewKeys(" id\n", "\tse/cret+ ")
	if want := (bucket.Keys{ID: "id", Secret: "se/cret+"}); err != nil || k != want {
		t.Errorf("got %v, %v", k, err)
	}
	if again, err := bucket.ParseKeys(k.Stored()); err != nil || again != k {
		t.Errorf("stored and read: %v, %v", again, err)
	}
	for _, bad := range [][2]string{{"", "hunter2"}, {"id", " "}, {"id", "hunter2 x"}, {"i d", "hunter2"}, {"id", "hunter2\u00a0x"}, {"id", "hunter2\x00"}} {
		if _, err := bucket.NewKeys(bad[0], bad[1]); err == nil || strings.Contains(err.Error(), "hunter2") {
			t.Errorf("%q: %v", bad, err)
		}
	}
	if _, err := bucket.ParseKeys(""); err == nil {
		t.Error("nothing is a key")
	}
}
