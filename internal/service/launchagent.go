// SPDX-License-Identifier: MPL-2.0

package service

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/tn8or/rootcellar/internal/atomicfile"
)

// The names that macOS knows Rootcellar by. They cannot change, as the permissions that
// a person has given follow them.
const (
	bundleID = "dk.rootcellar.app"
	label    = "dk.rootcellar.agent"
)

const (
	appName      = "Rootcellar.app"
	programInApp = "Contents/MacOS/rootcellar"

	jobPoll    = 250 * time.Millisecond
	stopLimit  = time.Minute // more than ExitTimeOut, after which launchd kills the job
	startTries = 5
	startPause = 2 * time.Second
)

// launchAgent is the Manager on macOS. The job belongs to one user, and runs while that
// user is logged in. This file has nothing that needs a Mac, so that it can be tested
// anywhere.
type launchAgent struct {
	uid        int
	shared     string // the folder for the apps of all users
	homeDir    func() (string, error)
	executable func() (string, error)
	launchctl  func(ctx context.Context, args ...string) (output string, code int, err error)
	replace    func(app, folder string) error // mover.replaceApp
	pause      func(context.Context, time.Duration) error
}

func (a launchAgent) domain() string { return fmt.Sprintf("gui/%d", a.uid) }
func (a launchAgent) target() string { return a.domain() + "/" + label }

// plistPath returns where the job is written.
func (a launchAgent) plistPath() (string, error) {
	home, err := a.homeDir()
	return filepath.Join(home, "Library", "LaunchAgents", label+".plist"), err
}

// errRoot is also for what only looks at the job: launchd has other jobs for root, so
// the one of the person would seem to be gone.
var errRoot = errors.New("Rootcellar must run as you, to back up your files. Run this again without sudo, and not as root")

func (a launchAgent) Check() error {
	if a.uid == 0 {
		return errRoot
	}
	_, err := a.app()
	return err
}

// app returns the bundle that the program is in.
func (a launchAgent) app() (string, error) {
	program, err := a.executable()
	if err != nil {
		return "", err
	}
	if program, err = filepath.EvalSymlinks(program); err != nil {
		return "", err
	}
	contents := filepath.Dir(filepath.Dir(program))
	info, err := os.ReadFile(filepath.Join(contents, "Info.plist"))
	if err != nil || !bytes.Contains(info, []byte("<string>"+bundleID+"</string>")) {
		return "", errors.New(`only the Mac app can run in the background, and this program is not in it. Download

  https://github.com/tn8or/rootcellar/releases/latest/download/Rootcellar-mac.zip

Unpack it, and use the program in it, as in

  ~/Downloads/Rootcellar.app/Contents/MacOS/rootcellar install`)
	}
	return filepath.Dir(contents), nil
}

// Copies has the app in the shared folder and the one in the user's own.
func (a launchAgent) Copies(string) (Copies, error) {
	app, err := a.app()
	if err != nil {
		return Copies{}, err
	}
	home, err := a.homeDir()
	if err != nil {
		return Copies{}, err
	}
	found := Copies{This: Copy{Path: app, Version: appVersion(app), Same: true}}
	for _, folder := range []string{a.shared, filepath.Join(home, "Applications")} {
		if path := filepath.Join(folder, appName); exists(path) {
			found.Placed = append(found.Placed, Copy{path, appVersion(path), sameFile(app, path)})
		}
	}
	return found, nil
}

// Install puts the app in the shared folder, or in the user's own if that is refused,
// and writes the job. A job that is there is stopped first.
func (a launchAgent) Install(ctx context.Context, j Job) (Installed, error) {
	app, err := a.app()
	if err != nil {
		return Installed{}, err
	}
	path, err := a.plistPath()
	if err != nil {
		return Installed{}, err
	}
	if err := a.Stop(ctx); err != nil {
		return Installed{}, err
	}
	installed, err := a.installApp(app)
	if err != nil {
		return Installed{}, fmt.Errorf("the app was not installed: %w", err)
	}
	if err := atomicfile.Write(path, jobPlist(installed.Program, j.DataDir), nil); err != nil {
		return Installed{}, fmt.Errorf("the background job was not written: %w", err)
	}
	return installed, nil
}

// installApp puts the app in place, unless it is the installed one.
func (a launchAgent) installApp(app string) (Installed, error) {
	home, err := a.homeDir()
	if err != nil {
		return Installed{}, err
	}
	own := filepath.Join(home, "Applications")
	folder, elsewhere := a.shared, own
	installed := Installed{Version: appVersion(app)}
	switch {
	case sameFile(app, filepath.Join(a.shared, appName)):
	case sameFile(app, filepath.Join(own, appName)):
		folder, elsewhere = own, a.shared
	default:
		installed.Before = appVersion(filepath.Join(a.shared, appName))
		err := a.replace(app, a.shared)
		if errors.Is(err, fs.ErrPermission) {
			folder, elsewhere = own, a.shared
			installed.Before = appVersion(filepath.Join(own, appName))
			if err = os.MkdirAll(own, 0o700); err == nil {
				err = a.replace(app, own)
			}
		}
		if err != nil {
			return Installed{}, err
		}
	}
	removeLeftovers(folder)
	installed.Program = filepath.Join(folder, appName, programInApp)
	if other := filepath.Join(elsewhere, appName); exists(other) {
		installed.Other = other
	}
	return installed, nil
}

var versionInInfo = regexp.MustCompile(`<key>CFBundleShortVersionString</key>\s*<string>([^<]*)</string>`)

// appVersion returns the version of an app, or "" if it does not tell.
func appVersion(app string) string {
	info, _ := os.ReadFile(filepath.Join(app, "Contents", "Info.plist"))
	if found := versionInInfo.FindSubmatch(info); found != nil {
		return string(found[1])
	}
	return ""
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func sameFile(a, b string) bool {
	infoA, errA := os.Stat(a)
	infoB, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(infoA, infoB)
}

// workPrefix starts the names of the folders where a new app is made ready.
const workPrefix = ".rootcellar-"

// removeLeftovers removes the work folders in folder that an install has left. One may
// have the only copy of an app, so it is for when a new one is in place.
func removeLeftovers(folder string) {
	entries, _ := os.ReadDir(folder)
	for _, e := range entries {
		path := filepath.Join(folder, e.Name())
		if !e.IsDir() || !strings.HasPrefix(e.Name(), workPrefix) {
			continue
		}
		// Those of other users cannot be read, and may be in use.
		if _, err := os.ReadDir(path); err == nil {
			os.RemoveAll(path)
		}
	}
}

// mover has the ways to move an app.
type mover struct {
	exchange func(a, b string) error // swaps the two in one step; fails where that cannot be done
	rename   func(from, to string) error
	program  bool // it is a program and not an app, for texts
}

// strandedError says that the app that was there is now in old. It does not wrap err, as
// nothing else may be tried before a person has seen it.
type strandedError struct {
	err       error
	what      string
	path, old string
}

func (e strandedError) Is(target error) bool { return target == ErrNoApp }

func (e strandedError) Error() string {
	return fmt.Sprintf("%v. The %s that was there could not be put back. It is now\n\n  %s\n\nand belongs at\n\n  %s", e.err, e.what, e.old, e.path)
}

// replaceApp puts a copy of app in folder. If it fails, the one that was there stays, or
// the error is a strandedError.
func (m mover) replaceApp(app, folder string) error {
	work, err := os.MkdirTemp(folder, workPrefix+"*")
	if err != nil {
		return err
	}
	copied := filepath.Join(work, appName)
	if err = copyApp(app, copied); err == nil {
		err = m.swap(copied, filepath.Join(folder, appName), filepath.Join(work, "Old "+appName))
	}
	if !errors.As(err, new(strandedError)) {
		os.RemoveAll(work)
	}
	return err
}

// copyApp copies the files with their permissions, whatever the umask is.
func copyApp(app, to string) error {
	if err := os.CopyFS(to, os.DirFS(app)); err != nil {
		return err
	}
	return filepath.WalkDir(app, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.Type()&fs.ModeSymlink != 0 {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(app, path)
		if err != nil {
			return err
		}
		return os.Chmod(filepath.Join(to, rel), info.Mode().Perm())
	})
}

// swap moves from to path. What was at path is then at from or old. Usually this is one
// step, so that there is an app at path all the time. Otherwise there is none for a
// moment. If it fails, path is as before, or the error is a strandedError.
func (m mover) swap(from, path, old string) error {
	if m.exchange(from, path) == nil {
		return nil
	}
	// There is nothing at path, or the file system cannot do it.
	err := m.rename(path, old)
	if errors.Is(err, fs.ErrNotExist) {
		return m.rename(from, path)
	} else if err != nil {
		return err
	}
	if err := m.rename(from, path); err != nil {
		if back := m.rename(old, path); back != nil {
			what := "app"
			if m.program {
				what = "program"
			}
			return strandedError{errors.Join(err, back), what, path, old}
		}
		return err
	}
	return nil
}

// jobPlist returns the job as launchd reads it. dataDir may be "". launchd starts it again
// when it has failed, but not when it has stopped as asked.
func jobPlist(program, dataDir string) []byte {
	args := []string{program, "run"}
	if dataDir != "" {
		args = append(args, "--data-dir", dataDir)
	}
	var arguments bytes.Buffer
	for _, arg := range args {
		arguments.WriteString("\n\t\t<string>")
		xml.EscapeText(&arguments, []byte(arg)) // a buffer takes everything
		arguments.WriteString("</string>")
	}
	return fmt.Appendf(nil, `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>%s</string>
	<key>ProgramArguments</key>
	<array>%s
	</array>
	<key>EnvironmentVariables</key>
	<dict>
		<key>%s</key>
		<string>1</string>
	</dict>
	<key>RunAtLoad</key>
	<true/>
	<key>KeepAlive</key>
	<dict>
		<key>SuccessfulExit</key>
		<false/>
	</dict>
	<key>ThrottleInterval</key>
	<integer>60</integer>
	<key>ExitTimeOut</key>
	<integer>45</integer>
	<key>ProcessType</key>
	<string>Standard</string>
	<key>AssociatedBundleIdentifiers</key>
	<string>%s</string>
</dict>
</plist>
`, label, arguments.Bytes(), HostedEnv, bundleID)
}

// plistArguments returns the program and its arguments from a job.
func plistArguments(plist []byte) ([]string, error) {
	d := xml.NewDecoder(bytes.NewReader(plist))
	key := ""
	for {
		token, err := d.Token()
		if err != nil {
			return nil, fmt.Errorf("it has no ProgramArguments: %w", err)
		}
		start, ok := token.(xml.StartElement)
		if ok && start.Name.Local == "key" {
			key = ""
			err = d.DecodeElement(&key, &start)
		} else if ok && start.Name.Local == "array" && key == "ProgramArguments" {
			var array struct {
				Strings []string `xml:"string"`
			}
			err = d.DecodeElement(&array, &start)
			return array.Strings, err
		}
		if err != nil {
			return nil, err
		}
	}
}

// Uninstall leaves the app, as it may be the only program here that can restore, and
// others who use this Mac may use it too.
func (a launchAgent) Uninstall(ctx context.Context) error {
	path, err := a.plistPath()
	if err != nil {
		return err
	}
	if err := a.Stop(ctx); err != nil {
		return err
	}
	if err := os.Remove(path); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func (a launchAgent) Start(ctx context.Context) error {
	path, err := a.plistPath()
	if err != nil {
		return err
	}
	job, err := a.job(ctx)
	if err != nil || job.running {
		return err
	}
	if job.loaded { // but it has ended
		if err := a.Stop(ctx); err != nil {
			return err
		}
	}
	if off, err := a.turnedOff(ctx); err != nil {
		return err
	} else if off {
		return errors.New(`Rootcellar is not allowed to run in the background on this Mac. Open System Settings, General, Login Items, and turn on Rootcellar under what may run in the background. Then run "rootcellar start"`)
	}
	// Just after another job with this name has ended, macOS can refuse the new one.
	for try := 1; ; try++ {
		output, code, err := a.launchctl(ctx, "bootstrap", a.domain(), path)
		switch {
		case err != nil || code == 0:
			return err
		case code == noDomain:
			return errors.New("macOS only runs this in the background for someone who is logged in at the screen of the Mac. It starts when you log in there")
		case try == startTries:
			return launchctlError("macOS did not start the background job", output, code)
		}
		if err := a.pause(ctx, startPause); err != nil {
			return err
		}
	}
}

func (a launchAgent) Stop(ctx context.Context) error {
	job, err := a.job(ctx)
	if err != nil || !job.loaded {
		return err
	}
	// Its answer tells little, as it can come before the job has ended.
	output, code, err := a.launchctl(ctx, "bootout", a.target())
	if err != nil {
		return err
	}
	for waited := time.Duration(0); ; waited += jobPoll {
		if job, err := a.job(ctx); err != nil || !job.loaded {
			return err
		}
		if waited >= stopLimit {
			return launchctlError("the background job did not stop", output, code)
		}
		if err := a.pause(ctx, jobPoll); err != nil {
			return err
		}
	}
}

func (a launchAgent) Query() (Status, error) {
	path, err := a.plistPath()
	if err != nil {
		return Status{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	job, err := a.job(ctx)
	if err != nil {
		return Status{}, err
	}
	args := job.args
	switch plist, err := os.ReadFile(path); {
	case err == nil:
		if args, err = plistArguments(plist); err != nil {
			return Status{}, fmt.Errorf(`the background job in %s cannot be read: %w. "rootcellar uninstall" removes it`, path, err)
		}
	case !errors.Is(err, fs.ErrNotExist):
		return Status{}, err
	case !job.loaded:
		return Status{}, nil
	}
	status := Status{Installed: true, Running: job.running, DataDir: dataDirIn(args)}
	if len(args) > 0 {
		app, ok := strings.CutSuffix(filepath.ToSlash(args[0]), "/"+programInApp)
		if app = filepath.FromSlash(app); ok && exists(app) {
			status.App = app
		}
	}
	return status, nil
}

// The exit codes of launchctl when there is no such job, or nobody who is logged in.
const (
	noSuchDomain = 112
	noSuchJob    = 113
	noDomain     = 125
)

var (
	jobState = regexp.MustCompile(`(?m)^\tstate = (.+)$`)
	jobArgs  = regexp.MustCompile(`(?m)^\targuments = \{\n((?:\t\t.*\n)*)\t\}$`)
)

// launched is what launchd says about the job.
type launched struct {
	loaded  bool     // it knows the job
	running bool     // or is about to, as after a failure
	args    []string // the program and its arguments
}

func (a launchAgent) job(ctx context.Context) (launched, error) {
	if a.uid == 0 {
		return launched{}, errRoot
	}
	output, code, err := a.launchctl(ctx, "print", a.target())
	if err != nil {
		return launched{}, err
	}
	switch code {
	case 0:
		job := launched{loaded: true}
		if state := jobState.FindStringSubmatch(output); state != nil {
			job.running = state[1] != "not running"
		}
		if args := jobArgs.FindStringSubmatch(output); args != nil {
			for line := range strings.Lines(args[1]) {
				job.args = append(job.args, strings.TrimSuffix(strings.TrimPrefix(line, "\t\t"), "\n"))
			}
		}
		return job, nil
	case noSuchDomain, noSuchJob, noDomain:
		return launched{}, nil
	}
	return launched{}, launchctlError("macOS does not tell about the background job", output, code)
}

var offInList = regexp.MustCompile(`"` + regexp.QuoteMeta(label) + `" => (disabled|true)`)

// turnedOff tells whether the person has turned the job off in System Settings.
func (a launchAgent) turnedOff(ctx context.Context) (bool, error) {
	output, _, err := a.launchctl(ctx, "print-disabled", a.domain())
	return offInList.MatchString(output), err
}

// launchctlError has the first line of what launchctl said. The next one tells to try as
// root, which is wrong here.
func launchctlError(what, output string, code int) error {
	line, _, _ := strings.Cut(strings.TrimSpace(output), "\n")
	if line == "" {
		line = fmt.Sprintf("launchctl ended with %d", code)
	}
	return fmt.Errorf("%s: %s", what, line)
}
