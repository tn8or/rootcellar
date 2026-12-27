// SPDX-License-Identifier: MPL-2.0

package restic

import (
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"testing"
	"time"
)

// fakeEnv makes the test binary act as restic. The name must not start with
// RESTIC_, because Run removes those.
const fakeEnv = "ROOTCELLAR_FAKE_RESTIC"

var resticBin string

func TestMain(m *testing.M) {
	if mode := os.Getenv(fakeEnv); mode != "" {
		os.Exit(fake(mode))
	}
	resticBin = os.Getenv("RESTIC_BIN")
	os.Exit(m.Run())
}

func fake(mode string) int {
	switch mode {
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
	case "interrupt":
		c := make(chan os.Signal, 1)
		signal.Notify(c, os.Interrupt)
		fmt.Println("ready")
		select {
		case <-c:
			return 130
		case <-time.After(20 * time.Second):
			return 1
		}
	case "stubborn":
		signal.Ignore(os.Interrupt)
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
