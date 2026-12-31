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
	replace    func(app, folder string) error // replaceApp
	pause      func(context.Context, time.Duration) error
}

func (a launchAgent) domain() string { return fmt.Sprintf("gui/%d", a.uid) }
func (a launchAgent) target() string { return a.domain() + "/" + label }

// plistPath returns where the job is written.
func (a launchAgent) plistPath() (string, error) {
	home, err := a.homeDir()
	return filepath.Join(home, "Library", "LaunchAgents", label+".plist"), err
}

func (a launchAgent) Check() error {
	if a.uid == 0 {
		return errors.New("Rootcellar must run as you, to back up your files. Run this again without sudo, and not as root")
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

  https://github.com/tn8or/rootcellar/releases/download/dev/Rootcellar-mac.zip

Unpack it, and use the program in it, as in

  ~/Downloads/Rootcellar.app/Contents/MacOS/rootcellar install`)
	}
	return filepath.Dir(contents), nil
}

// Install puts the app in the shared folder, or in the user's own if that is refused,
// and writes the job. A job that is there is stopped first.
func (a launchAgent) Install(ctx context.Context, j Job) (program string, err error) {
	app, err := a.app()
	if err != nil {
		return "", err
	}
	path, err := a.plistPath()
	if err != nil {
		return "", err
	}
	if err := a.Stop(ctx); err != nil {
		return "", err
	}
	installed, err := a.installApp(app)
	if err != nil {
		return "", fmt.Errorf("the app was not installed: %w", err)
	}
	program = filepath.Join(installed, programInApp)
	if err := atomicfile.Write(path, jobPlist(program, j.DataDir), nil); err != nil {
		return "", fmt.Errorf("the background job was not written: %w", err)
	}
	return program, nil
}

func (a launchAgent) installApp(app string) (installed string, err error) {
	home, err := a.homeDir()
	if err != nil {
		return "", err
	}
	own := filepath.Join(home, "Applications")
	for _, folder := range []string{a.shared, own} {
		if installed := filepath.Join(folder, appName); sameFile(app, installed) {
			return installed, nil
		}
	}
	err = a.replace(app, a.shared)
	if err == nil {
		return filepath.Join(a.shared, appName), nil
	} else if !errors.Is(err, fs.ErrPermission) {
		return "", err
	}
	if err := os.MkdirAll(own, 0o700); err != nil {
		return "", err
	}
	return filepath.Join(own, appName), a.replace(app, own)
}

func sameFile(a, b string) bool {
	infoA, errA := os.Stat(a)
	infoB, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(infoA, infoB)
}

// replaceApp puts a copy of app in folder. If it fails, the one that was there stays.
func replaceApp(app, folder string) error {
	work, err := os.MkdirTemp(folder, ".rootcellar-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	copied := filepath.Join(work, appName)
	if err := os.CopyFS(copied, os.DirFS(app)); err != nil {
		return err
	}
	return swap(copied, filepath.Join(folder, appName), filepath.Join(work, "old"))
}

// swap moves from to path, and what was there to old. If it fails, path is as before.
func swap(from, path, old string) error {
	err := os.Rename(path, old)
	if errors.Is(err, fs.ErrNotExist) {
		return os.Rename(from, path)
	} else if err != nil {
		return err
	}
	if err := os.Rename(from, path); err != nil {
		return errors.Join(err, os.Rename(old, path))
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
	loaded, running, err := a.job(ctx)
	if err != nil || running {
		return err
	}
	if loaded { // but it has ended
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
	loaded, _, err := a.job(ctx)
	if err != nil || !loaded {
		return err
	}
	// Its answer tells little, as it can come before the job has ended.
	output, code, err := a.launchctl(ctx, "bootout", a.target())
	if err != nil {
		return err
	}
	for waited := time.Duration(0); ; waited += jobPoll {
		if loaded, _, err := a.job(ctx); err != nil || !loaded {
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
	loaded, running, err := a.job(ctx)
	if err != nil {
		return Status{}, err
	}
	_, err = os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Status{Installed: loaded, Running: running}, nil
	}
	return Status{Installed: err == nil, Running: running}, err
}

// The exit codes of launchctl when there is no such job, or nobody who is logged in.
const (
	noSuchDomain = 112
	noSuchJob    = 113
	noDomain     = 125
)

var jobState = regexp.MustCompile(`(?m)^\tstate = (.+)$`)

// job tells whether launchd knows the job, and whether it runs or is about to, as after
// a failure.
func (a launchAgent) job(ctx context.Context) (loaded, running bool, err error) {
	output, code, err := a.launchctl(ctx, "print", a.target())
	if err != nil {
		return false, false, err
	}
	switch code {
	case 0:
		state := jobState.FindStringSubmatch(output)
		return true, state != nil && state[1] != "not running", nil
	case noSuchDomain, noSuchJob, noDomain:
		return false, false, nil
	}
	return false, false, launchctlError("macOS does not tell about the background job", output, code)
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
