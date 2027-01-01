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
	// Packs that are no longer in the repository, as after a prune or a backup that was cut
	// off. Each restic that starts removes them from the cache.
	for round := 0; round < 8; round++ {
		for who := range 4 {
			data, _ := filepath.Glob(filepath.Join(cacheOf(who), "*", "data"))
			if len(data) != 1 {
				panic(fmt.Sprint(data))
			}
			for i := range 6000 {
				id := fmt.Sprintf("%x", sha256.Sum256(fmt.Append(nil, round, i)))
				os.Mkdir(filepath.Join(data[0], id[:2]), 0o700)
				os.WriteFile(filepath.Join(data[0], id[:2], id), []byte("old"), 0o600)
			}
			if share {
				break
			}
		}
		var wg sync.WaitGroup
		for who := range 4 {
			wg.Go(func() {
				time.Sleep(time.Duration(who*150) * time.Millisecond)
				restic(cacheOf(who), "ls", "latest")
			})
		}
		wg.Wait()
		left, _ := filepath.Glob(filepath.Join(cacheOf(0), "*", "data", "*", "*"))
		fmt.Println("left in the cache:", len(left))
	}
	fmt.Printf("%s: %d of %d runs failed\n", name, failed.Load(), runs.Load())
	return failed.Load()
}
