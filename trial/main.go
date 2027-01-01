// A trial for cloud_files on Windows: can restic read files that are only in the cloud,
// from a shadow copy and as SYSTEM?
package main

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const size = 1 << 20

var (
	cldapi  = windows.NewLazySystemDLL("cldapi.dll")
	content = bytes.Repeat([]byte("rootcellar cloud"), size/16)
	fetches atomic.Int64
)

func call(name string, args ...uintptr) {
	if hr, _, _ := cldapi.NewProc(name).Call(args...); hr != 0 {
		fmt.Printf("!! %s: HRESULT %#x\n", name, uint32(hr))
	}
}

func u(s string) *uint16 { p, _ := windows.UTF16PtrFromString(s); return p }

func fetch(info, params unsafe.Pointer) uintptr {
	fetches.Add(1)
	at := func(p unsafe.Pointer, off uintptr) int64 { return *(*int64)(unsafe.Add(p, off)) }
	offset, length := at(params, 16), at(params, 24)
	op := struct {
		size, kind          uint32
		connection, key     int64
		correlation, status uintptr
		request             int64
	}{kind: 0, connection: at(info, 8), key: at(info, 112), request: at(info, 144)}
	op.size = uint32(unsafe.Sizeof(op))
	p := struct {
		size, _        uint32
		flags          uint32
		status         int32
		buffer         *byte
		offset, length int64
	}{buffer: &content[offset], offset: offset, length: length}
	p.size = uint32(unsafe.Sizeof(p))
	call("CfExecute", uintptr(unsafe.Pointer(&op)), uintptr(unsafe.Pointer(&p)))
	return 0
}

// syncRoot makes folder one with a file that is only in the cloud, and one that was fetched.
func syncRoot(folder string, n byte, connect bool) {
	os.MkdirAll(folder, 0o700)
	root := u(folder)
	identity := []byte("trial")
	reg := struct {
		size               uint32
		provider, version  *uint16
		rootIdentity       *byte
		rootIdentityLength uint32
		fileIdentity       *byte
		fileIdentityLength uint32
		id                 windows.GUID
	}{provider: u("Trial"), version: u("1"), rootIdentity: &identity[0], rootIdentityLength: 5, id: windows.GUID{Data1: 0x7c1f7a52, Data4: [8]byte{n}}}
	reg.size = uint32(unsafe.Sizeof(reg))
	pol := struct {
		size                           uint32
		hydration, hm, population, pm  uint16
		inSync, hardLink, placeholders uint32
	}{hydration: 2, population: 3}
	pol.size = uint32(unsafe.Sizeof(pol))
	call("CfRegisterSyncRoot", uintptr(unsafe.Pointer(root)), uintptr(unsafe.Pointer(&reg)), uintptr(unsafe.Pointer(&pol)), 0)
	var ft windows.Filetime
	windows.GetSystemTimeAsFileTime(&ft)
	now := int64(ft.HighDateTime)<<32 | int64(ft.LowDateTime)
	for _, name := range []string{"online", "fetched"} {
		ph := struct {
			name       *uint16
			t          [4]int64
			attributes uint32
			_          uint32
			fileSize   int64
			identity   *byte
			length     uint32
			flags      uint32
			result     int32
			_          uint32
			usn        int64
		}{name: u(name), t: [4]int64{now, now, now, now}, attributes: 128, fileSize: size, identity: &identity[0], length: 5, flags: 2}
		var made uint32
		call("CfCreatePlaceholders", uintptr(unsafe.Pointer(root)), uintptr(unsafe.Pointer(&ph)), 1, 0, uintptr(unsafe.Pointer(&made)))
	}
	table := []struct {
		kind uint32
		f    uintptr
	}{{0, syscall.NewCallback(fetch)}, {0xffffffff, 0}}
	var key int64
	call("CfConnectSyncRoot", uintptr(unsafe.Pointer(root)), uintptr(unsafe.Pointer(&table[0])), 0, 0, uintptr(unsafe.Pointer(&key)))
	b, err := os.ReadFile(filepath.Join(folder, "fetched"))
	fmt.Printf("fetched: right content %v, %v\n", bytes.Equal(b, content), err)
	if !connect {
		call("CfDisconnectSyncRoot", uintptr(key))
	}
	os.WriteFile(filepath.Join(folder, "ordinary"), content, 0o600)
}

func attributes(p string) string {
	a, err := windows.GetFileAttributes(u(p))
	return fmt.Sprintf("%#x (only in the cloud: %v) %v", a, a&0x400000 != 0, err)
}

var stack = regexp.MustCompile(`(?s)\\n(github|main|runtime|golang|/).*?"`)

// run runs a script as SYSTEM or as this user, and returns its output.
func run(dir, script string, system bool) string {
	bat, out := filepath.Join(dir, "run.cmd"), filepath.Join(dir, "out.txt")
	os.WriteFile(bat, []byte("@echo off\r\n("+script+"\r\necho END) > \""+out+"\" 2>&1\r\n"), 0o700)
	if !system {
		exec.Command("cmd", "/c", bat).Run()
	} else {
		if b, err := exec.Command("schtasks", "/create", "/f", "/tn", "trial", "/ru", "SYSTEM", "/sc", "once", "/st", "23:59", "/tr", bat).CombinedOutput(); err != nil {
			return fmt.Sprintf("schtasks: %s", b)
		}
		exec.Command("schtasks", "/run", "/tn", "trial").Run()
	}
	for start := time.Now(); time.Since(start) < 3*time.Minute; time.Sleep(500 * time.Millisecond) {
		if b, _ := os.ReadFile(out); bytes.Contains(b, []byte("END")) {
			return string(b)
		}
	}
	b, _ := os.ReadFile(out)
	return "TIMEOUT " + string(b)
}

func main() {
	restic := os.Getenv("RESTIC_BIN")
	base := `C:\trial`
	n := byte(0)
	for _, c := range []struct {
		name                       string
		system, vss, connect, skip bool
	}{
		{"user, live", false, false, true, false},
		{"user, shadow copy", false, true, true, false},
		{"SYSTEM, live", true, false, true, false},
		{"SYSTEM, shadow copy", true, true, true, false},
		{"SYSTEM, shadow copy, cloud files left out", true, true, true, true},
		{"SYSTEM, live, cloud files left out", true, false, true, true},
		{"SYSTEM, shadow copy, provider not running", true, true, false, false},
		{"SYSTEM, live, provider not running", true, false, false, false},
	} {
		n++
		dir := filepath.Join(base, fmt.Sprint(n))
		src := filepath.Join(dir, "sync")
		fmt.Printf("\n===== %s\n", c.name)
		syncRoot(src, n, c.connect)
		before := fetches.Load()
		options := ""
		if c.vss {
			options += " --use-fs-snapshot"
		}
		if c.skip {
			options += " --exclude-cloud-files"
		}
		cmd := fmt.Sprintf("set RESTIC_PASSWORD=long-password-1\r\nset RESTIC_REPOSITORY=%s\\repo\r\nset RESTIC_CACHE_DIR=%s\\cache\r\nwhoami\r\n\"%s\" init -q\r\n\"%s\" backup --json%s \"%s\"\r\ncall echo exit %%^errorlevel%%\r\n\"%s\" ls -l latest", dir, dir, restic, restic, options, src, restic)
		for _, name := range []string{"online", "fetched", "ordinary"} {
			cmd += fmt.Sprintf("\r\n\"%s\" dump latest \"/C/trial/%d/sync/%s\" > %s\\%s.out 2>%s\\%s.err", restic, n, name, dir, name, dir, name)
		}
		for line := range strings.Lines(run(dir, cmd, c.system)) {
			if strings.Contains(line, `"status"`) || strings.Contains(line, "TMP") {
				continue
			}
			line = stack.ReplaceAllString(line, `"`)
			fmt.Println("  ", strings.TrimSpace(line)[:min(len(strings.TrimSpace(line)), 500)])
		}
		for _, name := range []string{"online", "fetched", "ordinary"} {
			b, _ := os.ReadFile(filepath.Join(dir, name+".out"))
			zero := len(b) > 0 && len(bytes.Trim(b, "\x00")) == 0
			e, _ := os.ReadFile(filepath.Join(dir, name+".err"))
			fmt.Printf("  in the backup, %s: %d bytes, right content %v, only zeros %v %s\n", name, len(b), sha256.Sum256(b) == sha256.Sum256(content), zero, strings.TrimSpace(string(e)))
			fmt.Printf("  on the disk now, %s: %s\n", name, attributes(filepath.Join(src, name)))
		}
		fmt.Printf("  fetches during the backup: %d\n", fetches.Load()-before)
	}
}
