// SPDX-License-Identifier: MPL-2.0

package cli

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/tn8or/rootcellar/internal/access"
	"github.com/tn8or/rootcellar/internal/alert"
	"github.com/tn8or/rootcellar/internal/config"
	"github.com/tn8or/rootcellar/internal/datadir"
	"github.com/tn8or/rootcellar/internal/elevate"
	"github.com/tn8or/rootcellar/internal/restic"
	"github.com/tn8or/rootcellar/internal/service"
	"github.com/tn8or/rootcellar/internal/transfer"
)

// SetupFile is a file from export that the person has chosen. It is still closed.
type SetupFile struct {
	Name   string
	sealed []byte
}

// ReadSetupFile reads the file at path. Another kind of file is an error, which needs no
// password to be seen.
func ReadSetupFile(path string) (SetupFile, error) {
	sealed, err := readSealed(path)
	if err != nil {
		return SetupFile{}, openError(err)
	}
	return SetupFile{filepath.Base(path), sealed}, nil
}

// NewSetupFile is ReadSetupFile for a file whose content is known already.
func NewSetupFile(name, content string) (SetupFile, error) {
	if err := checkSealed([]byte(content)); err != nil {
		return SetupFile{}, openError(err)
	}
	return SetupFile{name, []byte(content)}, nil
}

// Preview is what a setup file would do on this computer.
type Preview struct {
	Folders   []PreviewFolder `json:"folders"`
	LeftOut   []string        `json:"leftOut"`   // in plain words
	Rules     []string        `json:"rules"`     // the exclude rules for all folders, as they are
	Target    string          `json:"target"`    // as in "the server example.com, with the account u12345"
	Converted bool            `json:"converted"` // made for this system from a setup of another
	Edited    bool            `json:"edited"`    // the configuration on this computer was changed after an earlier import, and counts
	Network   []string        `json:"network"`   // folders on the network, which the background job may not be able to open
}

// PreviewFolder is one folder that is going to be backed up.
type PreviewFolder struct {
	Path    string `json:"path"`
	Missing bool   `json:"missing"` // it is not on this computer
}

// Imported is how UseSetup went.
type Imported struct {
	// Others is set if another computer has made backups with this setup. If this one
	// replaces it, the person should get the files back before the first backup.
	Others *OtherBackups `json:"others"`
}

// OtherBackups are backups that another computer has made.
type OtherBackups struct {
	Folder   string   `json:"folder"`
	When     string   `json:"when"`     // the newest one
	Commands []string `json:"commands"` // to see them, and to get them back
}

// Installed is how Install went.
type Installed struct {
	// State is "opened" if the job runs and has opened the backups, "starting" if it runs but
	// has not told yet, or "waiting" if it cannot open them now and keeps trying.
	State        string `json:"state"`
	NoFullAccess bool   `json:"noFullAccess"` // macOS keeps files from it
	NoShare      bool   `json:"noShare"`      // a folder on the network cannot be opened
	App          string `json:"-"`            // the app that was put in place, on a Mac
}

// Access is whether the background job can read all files, which a person must allow on a
// Mac. If it is not Known, the job has not told.
type Access struct {
	Known   bool `json:"known"`
	Granted bool `json:"granted"`
}

// What the person can do about a setup file that is no good.
const (
	askForFile   = "Ask the person who made the file to send it once more, or to make a new one."
	thenTry      = "Then try again."
	noFileIsOpen = "No setup file is open."
)

// OpenSetup opens the file at path and returns what it would do. It changes nothing. The
// setup, but not the password, is kept in memory until UseSetup or ForgetSetup.
func (a *App) OpenSetup(ctx context.Context, path, password string) (Preview, error) {
	a.opened = nil
	f, err := ReadSetupFile(path)
	if err != nil {
		return Preview{}, err
	}
	return a.OpenSetupFile(ctx, f, password)
}

// OpenSetupFile is OpenSetup for a file that was read before.
func (a *App) OpenSetupFile(ctx context.Context, f SetupFile, password string) (Preview, error) {
	a.opened = nil
	if len(f.sealed) == 0 {
		return Preview{}, noFile()
	}
	if strings.TrimSpace(password) == "" {
		return Preview{}, &AppError{"wrong-password", "No password was typed.", "Type or paste the password of the file."}
	}
	c, err := a.call(ctx)
	if err != nil {
		return Preview{}, Explain(err)
	}
	b, err := transfer.Open(f.sealed, password)
	if err != nil {
		return Preview{}, openError(err)
	}
	p, err := c.preview(b)
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		return Preview{}, importError(ctx, err)
	}
	a.opened = &b
	return p, nil
}

// ForgetSetup removes what OpenSetup has kept.
func (a *App) ForgetSetup() { a.opened = nil }

func noFile() *AppError {
	return &AppError{"no-file", noFileIsOpen, "Open the setup file again. What was done before is not lost."}
}

// openError is err from opening a setup file, for the person.
func openError(err error) *AppError {
	switch {
	case errors.Is(err, transfer.ErrPassword):
		return &AppError{"wrong-password", "The password does not open the file.",
			"Check it and try again. It is not the recovery code. If it does not help, the file may be damaged: ask the person who made it to send it once more, or to make a new one."}
	case errors.Is(err, transfer.ErrNewer):
		return &AppError{"not-a-setup", "The file is from a newer version of Rootcellar.", "Install the newest version on this computer, and open the file again."}
	case errors.Is(err, transfer.ErrNotOurs):
		return &AppError{"not-a-setup", "This is not a setup file from Rootcellar.", "Choose the file that you were given. If this is the one, ask the person who made it to send it once more."}
	case transfer.IsDamaged(err):
		return &AppError{"not-a-setup", "The file is damaged or not complete.", askForFile}
	}
	return &AppError{"other", err.Error(), "Check that the file is still there and can be read, or choose it again."}
}

// importError is err from an import, for the person.
func importError(ctx context.Context, err error) *AppError {
	known, held := (*AppError)(nil), (*datadir.HeldError)(nil)
	unusable, unproven, noted := unusableError{}, unprovenError{}, notedError{}
	note := ""
	if errors.As(err, &noted) {
		note = unwrapped(noted.note)
	}
	switch {
	case errors.As(err, &known):
		return known
	case ctx.Err() != nil:
		return &AppError{"cancelled", "This was stopped before it was done.", "Nothing is broken by that. Go on when you like."}
	case errors.As(err, &held) && held.Command == "run":
		return &AppError{"running", "Rootcellar already runs on this computer, so it has a setup.", "Go back to see how your backups are."}
	case errors.As(err, &held):
		return busyWith(held.Command)
	case errors.As(err, &unusable):
		return &AppError{"not-a-setup", sentence(unusable.Error()) + ".", note}
	case errors.Is(err, errOldFile):
		return &AppError{"not-a-setup", sentence(err.Error()) + ".", note}
	case errors.Is(err, errOtherSetup):
		return &AppError{"other-setup", sentence(err.Error()) + ".", note}
	case errors.Is(err, errNotSetUp):
		return &AppError{"not-set-up", "Rootcellar is not set up on this computer.", "Open the setup file that you were given."}
	case errors.As(err, &unproven) && restic.KindOf(err) == restic.Offline:
		return &AppError{"not-reachable", "The setup is in place, but this computer cannot reach the place for the backups.", strings.TrimSpace(alert.Advice(err)) + " " + thenTry}
	case errors.As(err, &unproven):
		return &AppError{"other", "The setup is in place, but it was not shown to work: " + unproven.Error(), strings.TrimSpace(alert.Advice(err) + " When that is solved, try again.")}
	}
	return &AppError{"other", err.Error(), cmp.Or(note, alert.Advice(err), thenTry)}
}

func busyWith(command string) *AppError {
	return &AppError{"busy", fmt.Sprintf(`Rootcellar is busy with another command ("%s").`, command), tryAgainLater}
}

var lineEnd = regexp.MustCompile(`([^\n])\n([^\s])`)

// unwrapped makes one line of each paragraph, as the window has its own width.
func unwrapped(note string) string { return lineEnd.ReplaceAllString(note, "$1 $2") }

// preview tells what the setup in b would do here. It changes nothing.
func (c *call) preview(b transfer.Bundle) (Preview, error) {
	s, text, err := c.usable(b)
	if err != nil {
		return Preview{}, err
	}
	// Found now, and not when the person has read everything and wants to begin.
	_, edited, err := s.compare(b, text)
	if err != nil {
		return Preview{}, err
	}
	if edited {
		there, err := os.ReadFile(c.dir.Config())
		if err != nil {
			return Preview{}, err
		}
		text = string(there)
	}
	cfg, err := config.Parse([]byte(text), s.home) // without what leaveOut adds
	if err != nil {
		return Preview{}, err
	}
	p := Preview{Folders: []PreviewFolder{}, LeftOut: []string{}, Rules: cfg.Exclude, Network: []string{},
		Target: inWords(cfg.Target), Converted: b.System != runtime.GOOS && !edited, Edited: edited}
	if p.Rules == nil {
		p.Rules = []string{}
	}
	p.Network = append(p.Network, s.shares()...)
	plain, others := config.PlainExcludes(runtime.GOOS, s.home, cfg.Exclude)
	p.LeftOut = append(p.LeftOut, plain...)
	if len(others) > 0 {
		p.LeftOut = append(p.LeftOut, "What has these names: "+strings.Join(others, ", "))
	}
	for _, f := range cfg.Folders {
		_, err := os.Stat(f.Path)
		p.Folders = append(p.Folders, PreviewFolder{f.Path, errors.Is(err, fs.ErrNotExist)})
		if len(f.Exclude) > 0 {
			p.LeftOut = append(p.LeftOut, fmt.Sprintf("In %s, what has these names: %s", f.Path, strings.Join(f.Exclude, ", ")))
		}
		if c.holdsOwnFiles(f.Path) {
			p.LeftOut = append(p.LeftOut, "Rootcellar's own files, as they hold the keys to the backups")
		}
	}
	if restic.KnowsCloudFiles && !cfg.CloudFiles {
		p.LeftOut = append(p.LeftOut, "Files that are only in the cloud, as OneDrive, iCloud and Dropbox can keep them")
	}
	return p, nil
}

// inWords is a target for someone who knows no addresses.
func inWords(t config.Target) string {
	switch {
	case t.Host != "" && t.User != "":
		return fmt.Sprintf("the server %s, with the account %s", t.Host, t.User)
	case t.Host != "":
		return "the server " + t.Host
	case isShare(t.Path):
		return "the network folder " + t.Path
	}
	return "the folder " + t.Path
}

// UseSetup puts the setup from OpenSetup in place, and shows that it can open the backups.
// If that fails or is cancelled, it can be called again, or the same file can be opened
// again later. It starts nothing.
func (a *App) UseSetup(ctx context.Context) (Imported, error) {
	if a.opened == nil {
		return Imported{}, noFile()
	}
	c, err := a.call(ctx)
	if err != nil {
		return Imported{}, Explain(err)
	}
	i, err := c.startImport(*a.opened)
	if err != nil {
		return Imported{}, importError(ctx, err)
	}
	defer i.lock.Unlock()
	others, err := i.finish()
	if err == nil || errors.Is(err, errOldFile) {
		a.opened = nil
	}
	if err != nil {
		return Imported{}, importError(ctx, err)
	}
	return a.imported(i.s, others), nil
}

// ResumeSetup is for when the app was closed after UseSetup and before Install. It shows
// again that the setup works, and if there are backups of another computer.
func (a *App) ResumeSetup(ctx context.Context) (Imported, error) {
	c, err := a.call(ctx)
	if err != nil {
		return Imported{}, Explain(err)
	}
	lock, err := c.lock("import")
	if err != nil {
		return Imported{}, importError(ctx, err)
	}
	defer lock.Unlock()
	s, err := c.loadSetUp()
	if err != nil {
		return Imported{}, importError(ctx, err)
	}
	others, err := s.prove(s.state.RepositoryID)
	switch {
	case errors.Is(err, errOldFile) && ctx.Err() == nil:
		// With the file, UseSetup removes what it had put in place.
		do := "Open the setup file that you were given once more. Then Rootcellar can make this right, or tell you to ask for a new file."
		if hasBackedUp(s.state) {
			do = "Ask the person who made the setup for the recovery code, and run this, which asks for it: " + a.command(c, "setup --join")
		}
		return Imported{}, &AppError{"not-a-setup", "The setup on this computer can no longer open the backups.", do}
	case err != nil:
		return Imported{}, importError(ctx, unprovenError{err})
	}
	return a.imported(s, others), nil
}

func (a *App) imported(s *session, others *restic.Snapshot) Imported {
	if others == nil {
		return Imported{}
	}
	folder := others.Paths[0]
	return Imported{&OtherBackups{Folder: folder, When: others.Time.Local().Format(timeFormat), Commands: []string{
		a.command(s.call, `snapshots "`+folder+`"`),
		a.command(s.call, `restore latest "`+folder+`" --to "`+filepath.Join(s.home, "restored")+`"`),
	}}}
}

// Install makes the setup on this computer run in the background, and waits until it does.
// On Windows, that asks for an administrator. What it does is finished also if ctx ends.
func (a *App) Install(ctx context.Context) (Installed, error) {
	version, err := a.installJob(ctx)
	a.forgetJob()
	if err != nil {
		return Installed{}, err
	}
	c, err := a.call(ctx)
	if err != nil {
		return Installed{}, Explain(err)
	}
	now, runs := c.started(version, hasOpened)
	job, _, _ := c.job()
	done := Installed{NoFullAccess: now.NoFullAccess, NoShare: now.NoShare, App: job.App}
	switch {
	case hasOpened(now):
		done.State = "opened"
	case !runs && ctx.Err() == nil:
		return Installed{}, &AppError{"does-not-start", "Rootcellar was installed, but does not start. No backups are made until this is solved.", "This file may tell why: " + c.logOf(job)}
	case now.Repository == "":
		done.State = "starting"
	default:
		done.State = "waiting"
	}
	return done, nil
}

// installJob installs and starts the job. It returns the version of the configuration that
// the job must use.
func (a *App) installJob(ctx context.Context) (version string, err error) {
	c, err := a.call(context.WithoutCancel(ctx))
	if err != nil {
		return "", Explain(err)
	}
	if onWindows && a.tool == "" {
		return "", &AppError{"no-program", "The program rootcellar.exe is not beside this one, so nothing can be installed.", "Unpack the whole file that you have downloaded, and open Rootcellar from there."}
	} else if !onWindows {
		if err := c.Service.Check(); err != nil {
			return "", Explain(err)
		}
	}
	switch job, other, err := c.job(); {
	case err != nil:
		return "", Explain(err)
	case other != "":
		return "", &AppError{"other-setup", fmt.Sprintf(otherSetup, other), "Ask the person who made the file what to do. To end the backups of the other setup: " + a.inTerminal(c, "uninstall")}
	default:
		holder, held := c.dir.Holder()
		if held && holder.Command != "run" {
			return "", busyWith(holder.Command)
		} else if held && !holder.Hosted && !job.Running {
			return "", &AppError{"window", "Rootcellar runs in a window already.", `Stop the command "rootcellar run" in its window first. Then try again.`}
		}
	}
	p, err := c.plannedForApp()
	if err != nil {
		return "", installError(err)
	}
	if onWindows {
		return p.s.version, a.installElevated(ctx, c)
	}
	if err := p.allow(); err != nil {
		return "", installError(err)
	}
	if _, err := p.carryOut(); err != nil {
		return "", installError(err)
	}
	return p.s.version, nil
}

// plannedForApp is planInstall where nobody can be asked.
func (c *call) plannedForApp() (*installPlan, error) {
	p, err := c.planInstall()
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(c.dir.HomeFile()); errors.Is(err, fs.ErrNotExist) {
		return nil, &AppError{"other", "This setup does not say whose folders it is for, as an older version of Rootcellar has made it.",
			"Open the setup file that you were given once more, or run this, which asks: " + c.commandHere("install")}
	} else if err != nil {
		return nil, err
	}
	return p, nil
}

// installError is err from an install, for the person.
func installError(err error) *AppError {
	held := (*datadir.HeldError)(nil)
	switch {
	case errors.Is(err, errNotSetUp):
		return &AppError{"not-set-up", "Rootcellar is not set up yet.", "Open the setup file that you were given."}
	case errors.As(err, &held):
		return busyWith(held.Command)
	case errors.Is(err, service.ErrNoApp):
		return &AppError{"other", err.Error(), "No backups are made until this is solved. Open the downloaded app again, and install from there."}
	}
	e := *Explain(err)
	e.Do = cmp.Or(unwrapped(e.Do), "Try again. If it does not help, ask the person who made the file for help.")
	return &e
}

// installElevated runs the command install of the program beside this one as an
// administrator, who may be someone else than the person. See installForApp.
func (a *App) installElevated(ctx context.Context, c *call) error {
	run := c.elevate
	if run == nil {
		run = elevate.Run
	}
	random := make([]byte, 16)
	rand.Read(random)
	id := hex.EncodeToString(random)
	args := []string{"install", "--report", id}
	if a.dataDir != "" {
		args = append(args, "--data-dir", a.dataDir)
	}
	// It goes on also if nobody waits for it, and so it is waited for.
	code, err := run(context.WithoutCancel(ctx), a.tool, args)
	switch {
	case errors.Is(err, elevate.ErrRefused):
		return &AppError{"cancelled", "Windows was not allowed to install Rootcellar. Nothing was changed.", "Press the button again, and answer Yes when Windows asks. If Windows wants a password that you do not have, ask the person who takes care of this computer."}
	case err != nil:
		return &AppError{"other", err.Error(), "If a program against viruses has stopped it, allow Rootcellar there. " + thenTry}
	case code == success:
		return nil
	}
	told := AppError{}
	text, err := c.Service.Reported(id)
	if err == nil {
		err = json.Unmarshal([]byte(text), &told)
	}
	if err != nil || told.Text == "" {
		return &AppError{"other", fmt.Sprintf("The installation ended with exit code %d.", code), "Try again. If it ends like this again, do this to see why: " + a.installAdvice(c)}
	}
	return &told
}

var reportID = regexp.MustCompile(`^[0-9a-f]{32}$`)

// installForApp is install for the app on Windows, which cannot show what it says. It asks
// nothing, leaves it to the app to wait for the job, and reports why it failed.
func (c *call) installForApp() error {
	if !reportID.MatchString(c.report) {
		return usageError("--report is only for the app")
	}
	if err := c.Service.Check(); err != nil {
		return err
	}
	p, err := c.plannedForApp()
	if err == nil {
		err = p.allow()
	}
	if err == nil {
		_, err = p.carryOut()
	}
	if err == nil {
		return nil
	}
	text, jsonErr := json.Marshal(installError(err))
	return errors.Join(err, jsonErr, c.Service.Report(c.report, string(text)))
}

// readsAll tells whether this program can read what macOS keeps from others. It is the
// app that the access was given to, also for the background job.
func readsAll(s *session) bool {
	_, refused := access.Refused(s.cfg, s.home)
	return !refused
}

// Access tells whether the background job can read all files. macOS gives the access to no
// program that runs, so the job must be started again to have it. That is done if again is
// set and it has none, and by itself once, when this program can see that it was given.
func (a *App) Access(ctx context.Context, again bool) (Access, error) {
	c, err := a.call(ctx)
	if err != nil {
		return Access{}, Explain(err)
	}
	holder, held := c.dir.Holder()
	if !held || holder.Command != "run" || !holder.Hosted || holder.Repository == "" {
		return Access{}, nil
	}
	if !holder.NoFullAccess {
		return Access{Known: true, Granted: true}, nil
	}
	s, err := c.loadSetUp()
	if err != nil {
		return Access{}, Explain(err)
	}
	if !again {
		if a.accessTried || !a.hasAccess(s) {
			return Access{Known: true}, nil
		}
		a.accessTried = true
	}
	if c, err = a.ownJob(context.WithoutCancel(ctx)); err != nil {
		return Access{}, Explain(err)
	}
	defer a.forgetJob()
	now, runs, err := c.startAnew(s.version)
	if err != nil {
		return Access{}, installError(err)
	}
	known := runs && now.Repository != ""
	return Access{Known: known, Granted: known && !now.NoFullAccess}, nil
}

// OpenAccessSettings shows the page in System Settings where a person can give the access.
func (a *App) OpenAccessSettings() error {
	open := a.program.openAccessSettings
	if open == nil {
		open = access.OpenSettings
	}
	if err := open(context.Background()); err != nil {
		return &AppError{"other", "System Settings did not open.", "Open it yourself, and go to Privacy & Security, Full Disk Access."}
	}
	return nil
}
