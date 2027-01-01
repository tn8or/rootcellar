// A trial for ROOT-35: what happens when several restics share one cache on Windows.
package main

import (
	"crypto/sha256"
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
	shared := trial("shared", true)
	own := trial("own", false)
	fmt.Printf("failures: %d with a shared cache, %d with one each\n", shared, own)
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
	cacheOf := func(who int) string {
		if share {
			who = 0
		}
		return filepath.Join(dir, fmt.Sprint("cache-", who))
	}
	src := filepath.Join(dir, "src")
	os.Mkdir(src, 0o700)
	os.WriteFile(filepath.Join(src, "f"), []byte("x"), 0o600)
	restic(cacheOf(0), "init")
	restic(cacheOf(0), "backup", src)
	for who := 1; who < 4; who++ {
		restic(cacheOf(who), "ls", "latest")
	}
	// This removes packs from one cache in the same way as another restic that starts does:
	// with os.Remove. It is restic's own cache, or that of the other one.
	data, _ := filepath.Glob(filepath.Join(cacheOf(1), "*", "data"))
	stop := time.Now().Add(50 * time.Second)
	var wg sync.WaitGroup
	for w := range 3 {
		wg.Go(func() {
			for i := 0; time.Now().Before(stop); i++ {
				id := fmt.Sprintf("%x", sha256.Sum256(fmt.Append(nil, w, i%200)))
				p := filepath.Join(data[0], id[:2], id)
				os.Mkdir(filepath.Dir(p), 0o700)
				os.WriteFile(p, []byte("old"), 0o600)
				os.Remove(p)
			}
		})
	}
	for range 3 {
		wg.Go(func() {
			for time.Now().Before(stop) {
				restic(cacheOf(0), "ls", "latest")
			}
		})
	}
	wg.Wait()
	fmt.Printf("%s: %d of %d runs failed\n", name, failed.Load(), runs.Load())
	return failed.Load()
}
