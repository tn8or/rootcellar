// SPDX-License-Identifier: MPL-2.0

package restic

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// fakeEnv makes the test binary act as restic. The name must not start with
// RESTIC_, because Run removes those.
const fakeEnv = "ROOTCELLAR_FAKE_RESTIC"

// fakeStart is how long it takes until there would be something to clean up. On Windows,
// restic is killed before that.
const fakeStart = 700 * time.Millisecond

var resticBin string

func TestMain(m *testing.M) {
	if mode := os.Getenv(fakeEnv); mode != "" {
		os.Exit(fake(mode))
	}
	resticBin = os.Getenv("RESTIC_BIN")
	os.Exit(m.Run())
}

const fakeSnapshot = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// fakeRootError is a restic that reports an error on the folder itself. mode
// says what it saved, and whether the snapshot can be removed.
func fakeRootError(mode string) int {
	args := os.Args[1:]
	switch args[0] {
	case "backup":
		folder := args[len(args)-1]
		files := 0
		if mode == "root-files" {
			files = 3
		}
		fmt.Fprintf(os.Stderr, `{"message_type":"error","error":{"message":"incomplete metadata"},"during":"archival","item":%q}`+"\n", folder)
		fmt.Printf(`{"message_type":"summary","total_files_processed":%d,"snapshot_id":%q}`+"\n", files, fakeSnapshot)
		return 3
	case "ls":
		if mode == "root-list-fails" {
			return 1
		}
		if mode == "root-empty-unlisted" {
			return 0
		}
		fmt.Printf(`{"message_type":"node","type":"dir","path":%q}`+"\n", os.Getenv("ROOTCELLAR_FAKE_NODE"))
		if mode == "root-folders" {
			fmt.Printf(`{"message_type":"node","type":"dir","path":%q}`+"\n", strings.Repeat("/a", 50))
		}
	case "forget":
		if !slices.Equal(args, []string{"forget", "--json", "--", fakeSnapshot}) || mode == "root-empty-stuck" {
			return 1
		}
	case "snapshots":
		if mode == "root-empty-kept" {
			fmt.Printf(`[{"id":%q}]`+"\n", fakeSnapshot)
		} else {
			fmt.Println("[]")
		}
	default:
		return 1
	}
	return 0
}

const noShadow = `VSS error: DoSnapshotSet() returned error: VSS_E_INSUFFICIENT_STORAGE (0x8004231f)`

// fakeSnapshotError is a restic that has trouble with a shadow copy. The words are from
// fs_local_vss.go and vss_windows.go in restic 0.19.1.
func fakeSnapshotError(trouble string) int {
	report := func(item, message string) {
		fmt.Fprintf(os.Stderr, `{"message_type":"error","error":{"message":%q},"during":"archival","item":%q}`+"\n", message, item)
	}
	asked := slices.Contains(os.Args[1:], "--use-fs-snapshot")
	code := 0
	switch {
	case !asked:
		if trouble == "no rights, and a file" {
			report(`C:\a`, "open a: The process cannot access the file")
			code = 3
		}
	case trouble == "no copy":
		report(`c:\`, `failed to create snapshot for [c:\]: `+noShadow)
	case trouble == "no copy, and a file":
		report(`c:\`, `failed to create snapshot for [c:\]: `+noShadow)
		report(`C:\a`, "open a: The process cannot access the file")
		code = 3
	case trouble == "no copy of a mounted disk":
		report(`c:\mnt\`, `VSS error: GetSnapshotProperties() for mount point c:\mnt\ returned error: %!(EXTRA *fs.vssError=x)`)
	case trouble == "not removed":
		fmt.Printf(`{"message_type":"summary","total_files_processed":1,"snapshot_id":%q}`+"\n", fakeSnapshot)
		report("c:", "failed to delete VSS snapshot: VSS error: x")
		return 0
	case strings.HasPrefix(trouble, "no rights"):
		message := "VSS error: The caller does not have sufficient backup privileges or is not an administrator: E_ACCESSDENIED (0x80070005)"
		fmt.Fprintf(os.Stderr, `{"message_type":"exit_error","code":1,"message":%q}`+"\n", message)
		return 1
	case trouble == "no library":
		fmt.Fprintln(os.Stderr, `{"message_type":"exit_error","code":1,"message":"Failed to load VssApi.dll: The specified module could not be found."}`)
		return 1
	case trouble == "another failure":
		fmt.Fprintln(os.Stderr, `{"message_type":"exit_error","code":1,"message":"Fatal: something else"}`)
		return 1
	}
	fmt.Printf(`{"message_type":"summary","total_files_processed":1,"snapshot_id":%q}`+"\n", fakeSnapshot)
	return code
}

func fake(mode string) int {
	switch mode {
	case "parent": // is not restic, but runs one that starts another program
		os.Setenv(fakeEnv, "child")
		r := &Runner{Bin: os.Args[0], Repo: "repo", Password: "x"}
		if err := r.Run(context.Background(), func(line []byte) { fmt.Println(string(line)) }); err != nil {
			return 1
		}
	case "args":
		for _, a := range os.Args[1:] {
			fmt.Println("arg " + a)
		}
		for _, e := range os.Environ() {
			if strings.HasPrefix(strings.ToUpper(e), "RESTIC_") {
				fmt.Println("env " + e)
			}
		}
	case "lines":
		fmt.Println(strings.Repeat("x", 3<<20))
		for i := range 5000 {
			fmt.Println(i)
		}
		fmt.Print("incomplete")
	case "leak":
		fmt.Fprintln(os.Stderr, "something about "+os.Getenv("RESTIC_PASSWORD"))
		return 1
	case "ssh-log", "ssh-log-long":
		f, err := os.OpenFile(os.Getenv("ROOTCELLAR_FAKE_LOG"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return 3
		}
		if mode == "ssh-log-long" {
			fmt.Fprintf(f, "connection refused\n%s", strings.Repeat("Load key: no\r\n", 20000))
		} else {
			fmt.Fprintf(f, "saw %s\r\nu@h: Permission denied (publickey).\r\n", os.Getenv("RESTIC_PASSWORD"))
		}
		f.Close()
		fallthrough
	case "no-session":
		fmt.Fprintln(os.Stderr, `{"message_type":"exit_error","code":1,"message":"Fatal: unable to start the sftp session"}`)
		return 1
	case "leak-ssh":
		fmt.Fprintln(os.Stderr, "subprocess ssh: saw "+os.Getenv("RESTIC_PASSWORD"))
		fmt.Fprintln(os.Stderr, `{"message_type":"exit_error","code":1,"message":"Fatal: no session"}`)
		return 1
	case "both":
		for i := range 2000 {
			fmt.Printf(`{"out":%d}`+"\n", i)
			fmt.Fprintf(os.Stderr, `{"message_type":"error","n":%d}`+"\n", i)
			fmt.Fprintln(os.Stderr, "plain text")
			fmt.Fprintln(os.Stderr, "{not JSON")
		}
		fmt.Fprint(os.Stderr, `{"incomplete":1}`)
	case "noisy":
		fmt.Fprintln(os.Stderr, "subprocess ssh: Permission denied (publickey).")
		// Enough per-file errors to push the start of stderr out of the tail.
		for range 3000 {
			fmt.Fprintln(os.Stderr, `{"message_type":"error","error":{"message":"open connection lost.txt: permission denied"},"during":"archival","item":"/x/connection lost.txt"}`)
		}
		fmt.Fprintln(os.Stderr, `{"message_type":"exit_error","code":1,"message":"Fatal: something else"}`)
		return 1
	case "stdout-exit-error":
		fmt.Println(`{"message_type":"exit_error","code":1,"message":"Fatal: repository contains errors"}`)
		return 1
	case "progress":
		fmt.Println(`{"message_type":"status","percent_done":0,"total_files":3,"total_bytes":100}`)
		fmt.Println(`{"message_type":"status","seconds_elapsed":2,"seconds_remaining":7,"percent_done":0.4,"total_files":5,"files_done":2,"total_bytes":200,"bytes_done":80,"current_files":["/x/a"]}`)
		fmt.Printf(`{"message_type":"summary","total_files_processed":1,"snapshot_id":%q}`+"\n", fakeSnapshot)
	case "cloud-file":
		// What macOS answers when restic may not have a file fetched.
		fmt.Fprintln(os.Stderr, `{"message_type":"error","error":{"message":"open /x/a: resource deadlock avoided"},"during":"archival","item":"/x/a"}`)
		fmt.Printf(`{"message_type":"summary","total_files_processed":1,"snapshot_id":%q}`+"\n", fakeSnapshot)
		return 3
	case "snapshot":
		// Prints what ROOTCELLAR_FAKE_LOG names about shadow copies, as restic does on Windows.
		return fakeSnapshotError(os.Getenv("ROOTCELLAR_FAKE_LOG"))
	case "stale-lock":
		// Refuses to back up until unlock has made the file.
		unlocked := os.Getenv("ROOTCELLAR_FAKE_LOG")
		if os.Args[1] == "unlock" {
			if os.WriteFile(unlocked, nil, 0o600) != nil {
				return 1
			}
			return 0
		}
		if _, err := os.Stat(unlocked); err != nil {
			return 11
		}
		fmt.Printf(`{"message_type":"summary","total_files_processed":1,"snapshot_id":%q}`+"\n", fakeSnapshot)
	case "cache-race", "cache-race-always", "cache-race-elsewhere":
		// Fails the first two times, or always. ROOTCELLAR_FAKE_LOG gets a byte for each run.
		f, err := os.OpenFile(os.Getenv("ROOTCELLAR_FAKE_LOG"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return 1
		}
		defer f.Close()
		f.WriteString("x")
		info, err := f.Stat()
		if err != nil {
			return 1
		}
		if mode == "cache-race" && info.Size() > 2 {
			fmt.Printf(`{"message_type":"summary","total_files_processed":1,"snapshot_id":%q}`+"\n", fakeSnapshot)
			return 0
		}
		dir := os.Getenv("RESTIC_CACHE_DIR")
		if mode == "cache-race-elsewhere" {
			dir = "repo"
		}
		message := "CreateFile " + filepath.Join(dir, "91ad", "data", "c7", "c72a") + ": Access is denied.\nWalk\ngithub.com/restic"
		fmt.Fprintf(os.Stderr, `{"message_type":"exit_error","code":1,"message":%q}`+"\n", message)
		return 1
	case "local-full":
		// What restic writes when the disk with its cache, in ROOTCELLAR_FAKE_LOG,
		// or the one with the temporary files is full.
		path := os.Getenv("ROOTCELLAR_FAKE_LOG")
		full := "write " + path + ": no space left on device"
		load := "Load(<index/2da4b5ccde>, 0, 0) returned error, retrying after 1.1s: Copy: " + full
		switch os.Args[1] {
		case "check":
			fmt.Fprintf(os.Stderr, `{"message_type":"error","message":%q}`+"\n", load)
			fmt.Fprintln(os.Stderr, `{"message_type":"error","message":"error: failed to load index: circuit breaker open for file <index/2da4b5ccde>\n"}`)
			if strings.Contains(path, "damage") {
				fmt.Fprintln(os.Stderr, `{"message_type":"error","message":"pack 1 contains 1 errors: [blob 2: decrypting blob <data/2> from pack 1 failed: ciphertext verification failed]\n"}`)
			}
			fmt.Fprintln(os.Stderr, `{"message_type":"exit_error","code":1,"message":"Fatal: repository contains errors"}`)
		case "snapshots":
			fmt.Println("[]")
			fmt.Fprintln(os.Stderr, load)
			fmt.Fprintf(os.Stderr, `Ignoring "03a2": failed to load snapshot 03a2419c: Copy: %s`+"\n", full)
			return 0
		case "ls":
			fmt.Fprintln(os.Stderr, load)
			fmt.Fprintln(os.Stderr, `{"message_type":"exit_error","code":1,"message":"circuit breaker open for file <index/2da4b5ccde>"}`)
		case "backup":
			fmt.Fprintf(os.Stderr, `{"message_type":"exit_error","code":1,"message":%q}`+"\n", "Fatal: unable to save snapshot: Write: "+full)
		}
		return 1
	case "log-args":
		f, err := os.OpenFile(os.Getenv("ROOTCELLAR_FAKE_LOG"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return 1
		}
		defer f.Close()
		fmt.Fprintln(f, strings.Join(os.Args[1:], " "))
		if os.Args[1] == "snapshots" {
			fmt.Println("[]")
		}
	case "reindex-long":
		fmt.Fprintln(os.Stderr, "reindexing pack file "+fakeSnapshot+" with unexpected size 1000 instead of 2000")
		for range 3000 {
			fmt.Fprintln(os.Stderr, "adding pack file to index "+fakeSnapshot)
		}
	case "add-key":
		// Fails unless the password comes on stdin only.
		b, err := io.ReadAll(os.Stdin)
		if err != nil || strings.TrimSuffix(string(b), "\n") != "second-password" {
			return 1
		}
		if strings.Contains(strings.Join(os.Args[1:], " "), "password") {
			return 1
		}
	case "keys-unloadable":
		fmt.Println(`[{"current":true,"id":"1","userName":"u"}]`)
		fmt.Fprintln(os.Stderr, "LoadKey() failed: LoadRaw(<key/402c37f3da>): "+os.Getenv("ROOTCELLAR_FAKE_REASON"))
	case "init-half":
		fmt.Fprintln(os.Stderr, "subprocess ssh: note: a line from ssh")
		fmt.Fprintln(os.Stderr, `{"message_type":"exit_error","code":1,"message":"Fatal: Fatal: create key in repository at /x failed: repository already contains keys"}`)
		return 1
	case "backup-no-summary":
		fmt.Println(`{"message_type":"status","percent_done":1}`)
	case "restore-damaged":
		fmt.Fprintln(os.Stderr, `{"message_type":"error","error":{"message":"write /x/f1: no space left on device"},"during":"restore","item":"/f1"}`)
		fmt.Fprintln(os.Stderr, `{"message_type":"error","error":{"message":"decrypting blob <data/1> from pack 2 failed: ciphertext verification failed"},"during":"restore","item":"/f2"}`)
		fmt.Fprintln(os.Stderr, `{"message_type":"exit_error","code":1,"message":"Fatal: There were 2 errors"}`)
		return 1
	case "restore-progress":
		fmt.Println(`{"message_type":"status","percent_done":0,"total_files":3}`)
		fmt.Println(`{"message_type":"status","percent_done":0.4,"total_files":3,"files_restored":1,"total_bytes":100,"bytes_restored":40}`)
		fmt.Println(`{"message_type":"summary","total_files":3,"files_restored":3,"total_bytes":100,"bytes_restored":100}`)
		return 0
	case "restore-some", "restore-killed":
		fmt.Fprintln(os.Stderr, `{"message_type":"error","error":{"message":"open /x/a: permission denied"},"during":"restore","item":"/a"}`)
		if mode == "restore-killed" {
			if p, err := os.FindProcess(os.Getpid()); err == nil {
				p.Kill()
			}
			time.Sleep(20 * time.Second)
		}
		fmt.Println(`{"message_type":"summary","total_files":3,"files_restored":2,"total_bytes":100,"bytes_restored":90}`)
		fmt.Fprintln(os.Stderr, `{"message_type":"exit_error","code":1,"message":"Fatal: There were 1 errors"}`)
		return 1
	case "restore-full":
		fmt.Fprintln(os.Stderr, `{"message_type":"error","error":{"message":"write /x/f1: no space left on device"},"during":"restore","item":"/f1"}`)
		fmt.Fprintln(os.Stderr, `{"message_type":"exit_error","code":1,"message":"Fatal: There were 1 errors"}`)
		return 1
	case "restore-path":
		fmt.Fprintln(os.Stderr, `{"message_type":"error","error":{"message":"open /x/ciphertext verification failed/no space left on device: permission denied"},"during":"restore","item":"/ciphertext verification failed/no space left on device"}`)
		fmt.Fprintln(os.Stderr, `{"message_type":"exit_error","code":1,"message":"Fatal: There were 1 errors"}`)
		return 1
	case "root-files", "root-folders", "root-empty", "root-empty-kept", "root-empty-stuck",
		"root-empty-unlisted", "root-empty-other", "root-list-fails":
		return fakeRootError(mode)
	case "check-lines":
		// Reports the lines in ROOTCELLAR_FAKE_LOG as check does.
		for line := range strings.Lines(os.Getenv("ROOTCELLAR_FAKE_LOG")) {
			b, err := json.Marshal(map[string]string{"message_type": "error", "message": line})
			if err != nil {
				return 2
			}
			fmt.Fprintln(os.Stderr, string(b))
		}
		fmt.Fprintln(os.Stderr, `{"message_type":"exit_error","code":1,"message":"Fatal: repository contains errors"}`)
		return 1
	case "check-dropped", "check-dropped-name", "check-dropped-damaged":
		if mode == "check-dropped-name" {
			fmt.Fprintln(os.Stderr, `{"message_type":"error","message":"  tree 1: file \"a \\\"ciphertext verification failed\" blob 2 not found in index\n"}`)
		}
		if mode == "check-dropped-damaged" {
			fmt.Fprintln(os.Stderr, `{"message_type":"error","message":"pack 1 contains 1 errors: [blob 2: decrypting blob <data/2> from pack 1 failed: ciphertext verification failed]\n"}`)
		}
		fmt.Fprintln(os.Stderr, `{"message_type":"error","message":"Load(<data/3>, 16975377, 0) returned error, retrying after 931ms: readFull: connection lost"}`)
		fmt.Fprintln(os.Stderr, `{"message_type":"error","message":"Load(<data/3>, 16975377, 0) failed: ssh command exited: exit status 255"}`)
		fmt.Fprintln(os.Stderr, `{"message_type":"exit_error","code":1,"message":"Fatal: repository contains errors"}`)
		return 1
	case "interrupt":
		c := make(chan os.Signal, 1)
		signal.Notify(c, os.Interrupt)
		time.Sleep(fakeStart)
		fmt.Println("ready")
		select {
		case <-c:
			return 130
		case <-time.After(20 * time.Second):
			return 1
		}
	case "stubborn":
		signal.Notify(make(chan os.Signal, 1), os.Interrupt) // to ignore it would end the program on Windows
		time.Sleep(fakeStart)
		fmt.Println("ready")
		time.Sleep(20 * time.Second)
	case "child", "child-exit":
		// Like ssh, the child inherits the pipes and outlives its parent.
		cmd := exec.Command(os.Args[0])
		cmd.Env = append(os.Environ(), fakeEnv+"=sleep")
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		if err := cmd.Start(); err != nil {
			return 1
		}
		fmt.Println(strconv.Itoa(cmd.Process.Pid))
		if mode == "child" {
			time.Sleep(20 * time.Second)
		}
	case "sleep":
		time.Sleep(20 * time.Second)
	}
	return 0
}
