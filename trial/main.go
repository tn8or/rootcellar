// A trial for ROOT-35: what happens when several restics share one cache on Windows.
package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var ids = regexp.MustCompile(`[0-9a-f]{64}`)

func main() {
	micro()
	shared := trial("shared", true)
	own := trial("own", false)
	fmt.Printf("failures: %d with a shared cache, %d with one each\n", shared, own)
}

// micro looks at a file with Lstat while another goroutine removes it.
func micro() {
	dir, _ := os.MkdirTemp("", "micro")
	errs := map[string]int{}
	stop := time.Now().Add(20 * time.Second)
	n := 0
	for ; time.Now().Before(stop); n++ {
		p := filepath.Join(dir, "f")
		os.WriteFile(p, []byte("x"), 0o600)
		done := make(chan struct{})
		go func() { os.Remove(p); close(done) }()
		for range 20 {
			if _, err := os.Lstat(p); err != nil {
				errs[strings.ReplaceAll(err.Error(), p, "F")]++
			}
		}
		<-done
	}
	fmt.Println("micro:", n, "files,", errs)
}

func trial(name string, share bool) int64 {
	dir, _ := os.MkdirTemp("", name)
	var failed, runs atomic.Int64
	var mu sync.Mutex
	seen := map[string]int{}
	restic := func(cache string, args ...string) {
		cmd := exec.Command(os.Getenv("RESTIC_BIN"), args...)
		cmd.Env = append(os.Environ(), "RESTIC_REPOSITORY="+filepath.Join(dir, "repo"), "RESTIC_PASSWORD=p", "RESTIC_CACHE_DIR="+cache)
		out, err := cmd.CombinedOutput()
		runs.Add(1)
		if err == nil {
			return
		}
		failed.Add(1)
		text := ids.ReplaceAllString(strings.ReplaceAll(string(out), dir, "DIR"), "ID")
		mu.Lock()
		defer mu.Unlock()
		if seen[args[0]+"\n"+text]++; len(seen) <= 15 && seen[args[0]+"\n"+text] == 1 {
			fmt.Printf("--- %s: %s failed: %v\n%s\n", name, args[0], err, text)
		}
	}
	cacheOf := func(who string) string {
		if share {
			who = "shared"
		}
		return filepath.Join(dir, "cache-"+who)
	}
	restic(cacheOf("first"), "init")
	src := filepath.Join(dir, "src")
	os.Mkdir(src, 0o700)
	stop := time.Now().Add(6 * time.Minute)
	var wg sync.WaitGroup
	// One that backs up, as the background job, and ones that read, as a person does.
	for w, args := range [][]string{{"backup", "--json", src}, {"ls", "latest"}, {"ls", "latest"}} {
		wg.Go(func() {
			cache := cacheOf(fmt.Sprint(w))
			for i := 0; time.Now().Before(stop); i++ {
				if args[0] == "backup" {
					os.MkdirAll(filepath.Join(src, fmt.Sprint(i%50)), 0o700)
					os.WriteFile(filepath.Join(src, fmt.Sprint(i%50), "f"), fmt.Append(nil, i), 0o600)
				}
				restic(cache, args...)
			}
		})
	}
	wg.Wait()
	fmt.Printf("%s: %d of %d runs failed\n", name, failed.Load(), runs.Load())
	return failed.Load()
}
