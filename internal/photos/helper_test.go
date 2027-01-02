// SPDX-License-Identifier: MPL-2.0

package photos

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tn8or/rootcellar/internal/cloud"
)

const fakeHelperEnv = "ROOTCELLAR_FAKE_PHOTOS"

func TestMain(m *testing.M) {
	if os.Getenv(fakeHelperEnv) != "" {
		fakeHelper()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// fakeHelper answers as rootcellar-photos does. It answers space only after the request that
// comes next, so that the order is another one.
func fakeHelper() {
	late := ""
	for lines := bufio.NewScanner(os.Stdin); lines.Scan(); {
		var r request
		if json.Unmarshal(lines.Bytes(), &r) != nil {
			os.Exit(1)
		}
		answer := ""
		switch r.Do {
		case "authorize":
			answer = `"error":{"kind":"refused","text":"it may only see some of the photos"}`
		case "assets":
			answer = `"result":[{"id":"a","created":1714557600123,"modified":null,"favorite":true},{"id":"b","created":null,"modified":1714557600123,"favorite":false}]`
		case "resources":
			answer = `"error":{"kind":"gone","text":"it is gone"}`
		case "space":
			late = fmt.Sprintf(`{"id":%d,"result":{"free":1,"usable":2}}`, r.ID)
			continue
		case "download":
			if r.To != "/a" || r.Size != 7 || r.Floor != 5 && r.Floor != 6 {
				os.Exit(1)
			}
			answer = `"error":{"kind":"space","text":""}`
			if r.Floor == 6 {
				answer = `"error":{"kind":"cloud","text":"Operation timed out"}`
			}
		case "evict":
			answer = `"error":{"kind":"failed","text":"not now"}`
		case "fetch":
			os.Exit(0)
		}
		fmt.Printf("a line from macOS\n{\"id\":%d,%s}\n", r.ID, answer)
		if late != "" {
			fmt.Println(late)
			late = ""
		}
	}
}

func TestHelper(t *testing.T) {
	t.Setenv(fakeHelperEnv, "1")
	s, err := OpenHelper(t.Context(), os.Args[0], "/")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.Authorize(t.Context()); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "some of the photos") {
		t.Error(err)
	}
	space := make(chan Space)
	go func() {
		sp, _ := s.Space(t.Context())
		space <- sp
	}()
	time.Sleep(50 * time.Millisecond)
	all, err := s.Assets(t.Context())
	at := time.UnixMilli(1714557600123)
	if err != nil || len(all) != 2 || !all[0].Created.Equal(at) || all[0].Modified.IsZero() || !all[0].Favorite || !all[1].Created.IsZero() || !all[1].Modified.Equal(at) {
		t.Errorf("%+v, %v", all, err)
	}
	if sp := <-space; sp != (Space{1, 2}) {
		t.Errorf("%+v", sp)
	}
	if _, err := s.Resources(t.Context(), "a"); err == nil || err.Error() != "it is gone" {
		t.Error(err)
	}
	if _, err := s.Fetch(t.Context(), "a", Resource{}, "x", 0); !errors.Is(err, ErrStopped) {
		t.Error(err)
	}
	if _, err := s.Space(t.Context()); !errors.Is(err, ErrStopped) {
		t.Error(err)
	}
}

func TestHelperForCloudFiles(t *testing.T) {
	t.Setenv(fakeHelperEnv, "1")
	s, err := OpenHelper(t.Context(), os.Args[0], "/")
	if err != nil {
		t.Fatal(err)
	}
	c := CloudFiles(s)
	if err := c.Download(t.Context(), "/a", 7, 5); !errors.Is(err, cloud.ErrNoSpace) {
		t.Error(err)
	}
	if err := c.Download(t.Context(), "/a", 7, 6); !errors.Is(err, cloud.ErrBusy) || strings.Contains(err.Error(), "iCloud") || !strings.HasSuffix(err.Error(), ": Operation timed out") {
		t.Error(err)
	}
	if err := c.Evict(t.Context(), "/a"); err == nil || err.Error() != "not now" {
		t.Error(err)
	}
	c.Close()
	if err := c.Evict(t.Context(), "/a"); !errors.Is(err, cloud.ErrStopped) {
		t.Error(err)
	}
}
