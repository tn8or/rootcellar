// SPDX-License-Identifier: MPL-2.0

// Package cli is the command line: it reads what the user wants, and puts the other
// packages together to do it.
package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/tn8or/rootcellar/internal/alert"
	"github.com/tn8or/rootcellar/internal/bundle"
	"github.com/tn8or/rootcellar/internal/cloud"
	"github.com/tn8or/rootcellar/internal/config"
	"github.com/tn8or/rootcellar/internal/datadir"
	"github.com/tn8or/rootcellar/internal/photos"
	"github.com/tn8or/rootcellar/internal/secrets"
	"github.com/tn8or/rootcellar/internal/service"
)

// The exit codes.
const (
	success = 0
	failure = 1
	misuse  = 2
)

// Program is the program with what it needs from the outside. All exported fields must
// be set.
type Program struct {
	In       io.Reader
	Out, Err io.Writer
	Version  string

	// Secrets returns the store with its files in dir, if it has any. inFolder is set if
	// dir is in a folder that the user chose, where all secrets must then be.
	Secrets func(dir string, inFolder bool) secrets.Store
	Restic  func(ctx context.Context, dir string) (path string, err error)
	Mail    func(cfg config.Alert, password func() (string, error)) alert.Mailer
	// KeepAwake returns engine.Engine.KeepAwake. It may be nil. failed is called if the
	// system refuses.
	KeepAwake func(failed func(error)) func(want bool)
	// OnBattery is as in engine.Engine. It may be nil.
	OnBattery func() bool
	// Photos opens the Photos library of this computer. dir is a folder on the disk that it
	// is fetched to. It is nil where there is no such library.
	Photos func(ctx context.Context, dir string) (photos.Source, error)
	// Cloud fetches files of a folder that are only in the cloud, and frees their space. It is
	// nil where that cannot be done.
	Cloud   func(ctx context.Context, folder string) (cloud.Service, error)
	Service service.Manager
	Hosted  bool // started by the system, not a person
	// ToolsDir is the folder for restic and what it writes, if that is not the data folder.
	// On Windows, the service has more rights than the person who can change that one.
	ToolsDir string
	// Approved returns the only data folder that the background job may use, and is nil if
	// it may use any. It is set together with ToolsDir.
	Approved func() (datadir.Approval, error)

	// WithWindow is set if this program is both the command and the window, as on Windows.
	WithWindow bool

	tool  string                               // the program rootcellar, if this is not it
	after func(time.Duration) <-chan time.Time // time.After if nil; tests do not wait
	// openAccessSettings is access.OpenSettings if nil; tests do not open anything.
	openAccessSettings func(context.Context) error
	// elevate is elevate.Run if nil.
	elevate func(ctx context.Context, program string, args []string) (code int, err error)
	// unshared is service.Unshared if nil.
	unshared func(path, user string) (better string, unshared bool)
	// CheckTarget is datadir.CheckTarget if nil. On Windows, that refuses the folders of tests.
	CheckTarget func(path string) error
}

// options are the flags of all commands.
type options struct {
	dataDir       string
	join          bool
	newRepository bool
	mailPassword  bool
	bucketKey     bool
	to            string
	anyway        bool
	files         bool
	report        string // see installForApp
}

// errStopped says that ctx has ended, instead of what restic said about it.
type errStopped struct{ error }

func (e errStopped) Error() string { return "stopped before it was done" }
func (e errStopped) Unwrap() error { return e.error }

// call is one use of a command.
type call struct {
	Program
	options
	ctx    context.Context
	dir    datadir.Dir
	args   []string
	person *prompter

	approval datadir.Approval // with folder
	folder   *os.Root         // the data folder of the background job, if it was approved
}

type command struct {
	name, params, help string
	least, most        int // arguments
	flags              func(*flag.FlagSet, *options)
	run                func(*call) error
}

var commands = []command{
	{name: "setup", params: "[--join] [--new-repository] [--mail-password] [--bucket-key]",
		help: "Connect to the backup storage and make the recovery code.\n" +
			"--join uses backups that exist, with their recovery code.\n" +
			"--new-repository starts over at a target without backups.\n" +
			"--mail-password asks for the mail password again.\n" +
			"--bucket-key asks for the access key of the bucket again.",
		flags: func(f *flag.FlagSet, o *options) {
			f.BoolVar(&o.join, "join", false, "")
			f.BoolVar(&o.newRepository, "new-repository", false, "")
			f.BoolVar(&o.mailPassword, "mail-password", false, "")
			f.BoolVar(&o.bucketKey, "bucket-key", false, "")
		}, run: (*call).setup},
	{name: "export", params: "<file>",
		help:  "Write this setup to a new file with a password, for import\non another computer.",
		least: 1, most: 1, run: (*call).export},
	{name: "import", params: "<file>",
		help:  "Set up this computer with a file from export.",
		least: 1, most: 1, run: (*call).importSetup},
	{name: "new-code", help: "Replace the recovery code.", run: (*call).newCode},
	{name: "trust-server", help: "Approve that the backup server has a new key.", run: (*call).trustServer},
	{name: "run", help: "Back up as the configuration says, until stopped.\nA changed configuration is used after a restart.", run: (*call).runEngine},
	{name: "backup", params: "[<folder>]", help: "Back up all folders, or one, now.\n\"photos\" is the Photos library.", most: 1, run: (*call).backup},
	{name: "status", params: "[--files]",
		help: "Tell when each folder was backed up, and what is wrong.\n" +
			"--files lists every file that could not be read.",
		flags: func(f *flag.FlagSet, o *options) { f.BoolVar(&o.files, "files", false, "") },
		run:   (*call).status},
	{name: "install", help: "Run in the background, " + afterRestart + ".\nRun it again after an update.",
		// Not in the help, as only the app uses it.
		flags: func(f *flag.FlagSet, o *options) { f.StringVar(&o.report, "report", "", "") },
		run:   (*call).install},
	{name: "uninstall", help: "Stop running in the background. The setup and the backups\nare kept.", run: (*call).uninstall},
	{name: "start", help: "Start what runs in the background.", run: (*call).startJob},
	{name: "stop", help: "Stop it, until the next restart or login.", run: (*call).stopJob},
	{name: "restart", help: "Stop it and start it again, so that it uses a configuration\nthat was changed.", run: (*call).restartJob},
	{name: "snapshots", params: "<folder>", help: "List the backups of a folder, or of \"photos\".", least: 1, most: 1, run: (*call).snapshots},
	{name: "restore", params: "<snapshot> <path> --to <folder>",
		help:  "Restore a file or folder to a new folder. The snapshot\nis an ID from snapshots, or latest.",
		least: 2, most: 2,
		flags: func(f *flag.FlagSet, o *options) { f.StringVar(&o.to, "to", "", "") },
		run:   (*call).restore},
	{name: "check", help: "Look for damage, and read 5 percent of the data, or all\nof it while the cleanup is paused after damage.", run: (*call).check},
	{name: "resume-cleanup", params: "[--anyway]",
		help: "Start the cleanup again after damage, when check has read\nall data and found none.\n" +
			"--anyway does it without such a check.",
		flags: func(f *flag.FlagSet, o *options) { f.BoolVar(&o.anyway, "anyway", false, "") },
		run:   (*call).resumeCleanup},
	{name: "test-mail", help: "Send a test mail.", run: (*call).testMail},
	{name: "version", help: "Show the version."},
	{name: "help", params: "[<command>]", help: "Show this text, or what it says about one command.", most: 1},
}

// usageError is about how the program was called.
type usageError string

func (e usageError) Error() string { return string(e) }

// notedError is an error with its own text about what to do, or how things are now.
type notedError struct {
	error
	note string
}

func (e notedError) Unwrap() error { return e.error }

// errDone ends a command that has told what is wrong.
var errDone = errors.New("the user knows")

// Main runs the command in args and returns the exit code. When ctx ends, it stops
// as soon as restic has.
func (p Program) Main(ctx context.Context, args []string) int {
	err := p.main(ctx, args)
	var wrong usageError
	switch {
	case err == nil:
		return success
	case errors.Is(err, errDone):
		return failure
	case errors.Is(err, flag.ErrHelp):
		fmt.Fprint(p.Out, usage())
		return success
	case errors.As(err, &wrong):
		fmt.Fprintf(p.Err, "rootcellar: %v\n\n%s", err, shortUsage())
		return misuse
	}
	p.explain(ctx, err)
	return failure
}

// explain writes what went wrong, and what to do about it.
func (p Program) explain(ctx context.Context, err error) {
	note := ""
	if advice := alert.Advice(err); advice != "" {
		note = "What to do: " + advice
	}
	if ctx.Err() != nil {
		err, note = errStopped{err}, ""
	}
	if noted := (notedError{}); errors.As(err, &noted) {
		note = noted.note
	}
	fmt.Fprintf(p.Err, "rootcellar: %v\n", err)
	if note != "" {
		fmt.Fprintf(p.Err, "\n%s\n", note)
	}
}

func (p Program) main(ctx context.Context, args []string) error {
	c := &call{Program: p, ctx: ctx, person: newPrompter(p.In, p.Out)}
	global := c.flagSet()
	if err := parse(global, args); err != nil {
		return err
	}
	name := global.Arg(0)
	if name == "" {
		return usageError("a command is needed")
	}
	for _, cmd := range commands {
		if cmd.name == name {
			return c.start(cmd, global.Args()[1:])
		}
	}
	return usageError(fmt.Sprintf("%q is not a command", name))
}

// Asked tells whether args ask for a command that exists, or for help.
func Asked(args []string) bool {
	flags := new(call).flagSet()
	if err := parse(flags, args); err != nil {
		return errors.Is(err, flag.ErrHelp)
	}
	return slices.ContainsFunc(commands, func(c command) bool { return c.name == flags.Arg(0) })
}

func (c *call) start(cmd command, args []string) error {
	flags := c.flagSet()
	if cmd.flags != nil {
		cmd.flags(flags, &c.options)
	}
	// The flag package stops at the first argument, but a flag may follow it.
	for len(args) > 0 {
		if err := parse(flags, args); err != nil {
			return err
		}
		left := flags.Args()
		if n := len(args) - len(left); n > 0 && args[n-1] == "--" {
			c.args = append(c.args, left...)
			break
		}
		if len(left) > 0 {
			c.args = append(c.args, left[0])
			left = left[1:]
		}
		args = left
	}
	if len(c.args) < cmd.least || len(c.args) > cmd.most {
		return usageError(strings.TrimSpace("use it as: rootcellar " + cmd.name + " " + cmd.params))
	}
	switch cmd.name {
	case "help":
		if len(c.args) == 0 {
			return flag.ErrHelp
		}
		for _, about := range commands {
			if about.name == c.args[0] {
				fmt.Fprint(c.Out, about.usage())
				return nil
			}
		}
		return usageError(fmt.Sprintf("%q is not a command", c.args[0]))
	case "version":
		fmt.Fprintf(c.Out, "rootcellar %s, with restic %s\n", c.Version, bundle.Version)
		return nil
	}

	var err error
	if c.dataDir != "" {
		c.dataDir, err = filepath.Abs(c.dataDir)
		c.dir = datadir.Dir(c.dataDir)
	} else {
		c.dir, err = datadir.Default()
	}
	if err != nil {
		return err
	}
	return cmd.run(c)
}

// flagSet has the flags of every command. They may come before the command too.
func (c *call) flagSet() *flag.FlagSet {
	flags := flag.NewFlagSet("rootcellar", flag.ContinueOnError)
	flags.SetOutput(io.Discard) // Main writes the errors
	flags.StringVar(&c.dataDir, "data-dir", c.dataDir, "")
	return flags
}

func parse(flags *flag.FlagSet, args []string) error {
	err := flags.Parse(args)
	if err != nil && !errors.Is(err, flag.ErrHelp) {
		return usageError(err.Error())
	}
	return err
}

func usage() string {
	var b strings.Builder
	b.WriteString("Usage: rootcellar <command> [--data-dir <folder>]\n\n")
	for _, c := range commands {
		b.WriteString(c.usage())
	}
	return b.String()
}

func (c command) usage() string {
	return "  " + strings.TrimSpace(c.name+" "+c.params) + "\n      " + strings.ReplaceAll(c.help, "\n", "\n      ") + "\n"
}

func shortUsage() string {
	var names []string
	for _, c := range commands {
		names = append(names, c.name)
	}
	return "Commands: " + strings.Join(names, ", ") + "\n\"rootcellar help\" tells about them.\n"
}

// say writes to the user.
func (c *call) say(format string, args ...any) { fmt.Fprintf(c.Out, format+"\n", args...) }

// command returns a command for the user to run, for the same data folder.
func (c *call) command(rest string) string {
	if c.dataDir == "" {
		return "rootcellar " + rest
	}
	return "rootcellar " + rest + " --data-dir " + quoted(c.dataDir)
}

// quotedProgram returns the path of a program as the start of a command. On Windows, that is
// for PowerShell, which takes what begins with a quote for a text.
func quotedProgram(path string) string {
	q := quoted(path)
	if runtime.GOOS == "windows" && q != path {
		return "& " + q
	}
	return q
}

// quoted returns a path as one argument for the shell, with quotes only if it needs them.
func quoted(path string) string {
	windows := runtime.GOOS == "windows"
	plain := func(r rune) bool {
		return unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("/:._-+~", r) || windows && r == '\\'
	}
	switch {
	case !strings.ContainsFunc(path, func(r rune) bool { return !plain(r) }):
		return path
	case windows: // where no name has a double quote
		return `"` + path + `"`
	}
	return "'" + strings.ReplaceAll(path, "'", `'\''`) + "'"
}
