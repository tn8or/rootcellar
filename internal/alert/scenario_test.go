// SPDX-License-Identifier: MPL-2.0

package alert

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tn8or/rootcellar/internal/config"
	"github.com/tn8or/rootcellar/internal/engine"
	"github.com/tn8or/rootcellar/internal/restic"
	"github.com/tn8or/rootcellar/internal/state"
)

// machine runs the real engine with an Alerter, on the clock of a synctest bubble.
type machine struct {
	t       *testing.T
	folders []config.Folder
	path    string
	state   *state.State
	mails   []sentMail
	sentAt  []time.Time

	mailWorks func() bool
	backup    func(ctx context.Context, folder string) error
	upkeep    func(name string) error
	access    func() (path string, refused bool)
}

func TestMain(m *testing.M) {
	log.SetOutput(io.Discard) // the engine complains each minute that a state is not saved, see simulate
	os.Exit(m.Run())
}

func simulate(t *testing.T, test func(t *testing.T, m *machine)) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		file := filepath.Join(t.TempDir(), "file")
		if err := os.WriteFile(file, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		test(t, &machine{
			t:       t,
			folders: []config.Folder{{Path: folderA, Every: 4 * time.Hour}},
			// It cannot be written, as thousands of real saves take minutes on some
			// systems. The tests of the engine show what is saved and when.
			path:      filepath.Join(file, "state.json"),
			state:     &state.State{MachineID: "m", RecoveryConfirmed: true},
			mailWorks: func() bool { return true },
			backup:    func(context.Context, string) error { return nil },
			upkeep:    func(string) error { return nil },
			access:    func() (string, bool) { return "", false },
		})
	})
}

func (m *machine) Send(_ context.Context, subject, body string) error {
	if !m.mailWorks() {
		return errors.New("no such host")
	}
	m.mails = append(m.mails, sentMail{subject, body})
	m.sentAt = append(m.sentAt, time.Now())
	return nil
}

// start returns the parts of the program after a restart of the machine.
func (m *machine) start() *engine.Engine {
	b, err := json.Marshal(m.state)
	if err != nil {
		m.t.Fatal(err)
	}
	m.state = &state.State{}
	if err := json.Unmarshal(b, m.state); err != nil {
		m.t.Fatal(err)
	}
	a := &Alerter{
		State: m.state, Cfg: config.Alert{NoSuccessFor: 3 * day, MailTo: "me@example.com", SMTPHost: "mail.example.com"},
		Folders: m.folders, Mail: m, Now: time.Now, Host: "laptop",
	}
	return &engine.Engine{
		Cfg: &config.Config{Folders: m.folders}, State: m.state, StatePath: m.path, Repo: machineRepo{m}, Now: time.Now, Access: m.access,
		Report: a.Report, AfterTick: func(ctx context.Context) { a.Flush(ctx) },
	}
}

// on starts the machine and shuts it down after d.
func (m *machine) on(d time.Duration) {
	ctx, cancel := context.WithTimeout(m.t.Context(), d)
	defer cancel()
	if err := m.start().Run(ctx); err != nil {
		m.t.Fatal(err)
	}
}

// want compares the subjects of all mails since the last call.
func (m *machine) want(subjects ...string) {
	m.t.Helper()
	var got []string
	for _, mail := range m.mails {
		got = append(got, strings.TrimPrefix(mail.subject, "Rootcellar on laptop: "))
	}
	if !slices.Equal(got, subjects) {
		m.t.Errorf("mails %q, want %q", got, subjects)
	}
	m.mails = nil
}

type machineRepo struct{ *machine }

func (r machineRepo) Backup(ctx context.Context, folder string, _ []string) (restic.BackupResult, error) {
	return restic.BackupResult{SnapshotID: "1"}, r.backup(ctx, folder)
}
func (r machineRepo) Reindex(context.Context) error          { return nil }
func (r machineRepo) Forget(context.Context, int, int) error { return r.upkeep("forget") }
func (r machineRepo) Prune(context.Context) error            { return r.upkeep("prune") }
func (r machineRepo) Check(context.Context, int) error       { return r.upkeep("check") }
func (r machineRepo) Snapshots(context.Context, string) ([]restic.Snapshot, error) {
	return []restic.Snapshot{{ID: "1", Paths: []string{folderA}}}, r.upkeep("trial")
}
func (r machineRepo) List(context.Context, string) ([]restic.Node, error)   { return nil, nil }
func (r machineRepo) Restore(context.Context, string, string, string) error { return nil }

func broken(kind restic.Kind) error {
	return &restic.Error{Kind: kind, ExitCode: 1, Message: "it failed"}
}

// takes is a backup that needs d, unless it is stopped.
func takes(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return broken(restic.Interrupted)
	case <-time.After(d):
		return nil
	}
}

func TestConnectionAlwaysLost(t *testing.T) {
	simulate(t, func(t *testing.T, m *machine) {
		var down time.Time
		m.mailWorks = func() bool { return !time.Now().Before(down) }
		m.backup = func(ctx context.Context, _ string) error {
			if err := takes(ctx, 8*time.Hour); err != nil {
				return err
			}
			down = time.Now().Add(2 * time.Minute)
			return broken(restic.Offline)
		}
		m.on(3 * day)
		m.want()
		m.on(9 * time.Hour)
		if len(m.mails) != 1 || !strings.Contains(m.mails[0].body, "is running now") {
			t.Errorf("body %q", m.mails)
		}
		m.want(aStale)
	})
}

func TestBackupStoppedEveryDay(t *testing.T) {
	simulate(t, func(t *testing.T, m *machine) {
		m.backup = func(ctx context.Context, _ string) error { return takes(ctx, 100*day) }
		for range 5 {
			m.on(8 * time.Hour)
			time.Sleep(16 * time.Hour)
		}
		m.want(aStale)
	})
}

func TestLaptopAfterLongPause(t *testing.T) {
	simulate(t, func(t *testing.T, m *machine) {
		m.on(time.Hour)
		time.Sleep(14 * day)
		works := time.Now().Add(15 * time.Minute)
		m.backup = func(context.Context, string) error {
			if time.Now().Before(works) {
				return broken(restic.Offline)
			}
			return nil
		}
		m.on(3 * time.Hour)
		m.want()
		if len(m.state.Problems) != 0 {
			t.Errorf("left %+v", m.state.Problems)
		}
	})
}

func TestShortSessions(t *testing.T) {
	for _, kind := range []restic.Kind{restic.Offline, restic.Locked, restic.LocalDiskFull} {
		t.Run(kind.String(), func(t *testing.T) {
			simulate(t, func(t *testing.T, m *machine) {
				m.backup = func(context.Context, string) error { return broken(kind) }
				for range 8 {
					m.on(20 * time.Minute)
					time.Sleep(day - 20*time.Minute)
				}
				m.want(aStale)
			})
		})
	}
}

func TestSendIsRetriedDuringBackup(t *testing.T) {
	simulate(t, func(t *testing.T, m *machine) {
		m.backup = func(ctx context.Context, _ string) error { return takes(ctx, 100*day) }
		works := time.Now().Add(3*day + 7*time.Hour)
		m.mailWorks = func() bool { return !time.Now().Before(works) }
		m.on(4 * day)
		m.want(aStale)
		if len(m.sentAt) > 0 && m.sentAt[0].Sub(works) > 15*time.Minute {
			t.Errorf("sent %v after mail worked", m.sentAt[0].Sub(works))
		}
	})
}

func TestDamageAgainAfterResume(t *testing.T) {
	for name, mailWorks := range map[string]bool{"mail works": true, "solved mail not sent": false} {
		t.Run(name, func(t *testing.T) {
			simulate(t, func(t *testing.T, m *machine) {
				m.upkeep = func(name string) error {
					if name == "check" {
						return broken(restic.Damaged)
					}
					return nil
				}
				m.on(time.Hour)
				m.want(damaged)
				m.mailWorks = func() bool { return mailWorks }
				if err := m.start().ResumeCleanup(true); err == nil {
					t.Error("the state cannot be saved here")
				}
				if mailWorks {
					m.on(time.Hour)
					m.want(resumed)
				}
				m.on(7 * day)
				m.mailWorks = func() bool { return true }
				m.on(time.Hour)
				if mailWorks {
					m.want(damaged)
				} else {
					m.want(damaged + ", and 1 more") // the cleanup was started again before
				}
				m.on(8 * day)
				m.want("the backups have not been checked for too long")
			})
		})
	}
}

// Damage does not hide that the backups have become unusable.
func TestNoRepositoryDuringDamage(t *testing.T) {
	simulate(t, func(t *testing.T, m *machine) {
		m.upkeep = func(name string) error {
			if name == "check" {
				return broken(restic.Damaged)
			}
			return nil
		}
		m.on(time.Hour)
		m.want(damaged)
		m.backup = func(context.Context, string) error { return broken(restic.NoRepository) }
		m.on(5 * time.Hour)
		m.want("the backups are gone from the backup storage")
		m.backup = func(context.Context, string) error { return nil }
		m.on(5 * time.Hour)
		m.want(solved + "the backups are gone from the backup storage")
	})
}

func TestOneFolderIsFull(t *testing.T) {
	simulate(t, func(t *testing.T, m *machine) {
		m.folders = append(m.folders, config.Folder{Path: folderB, Every: time.Hour})
		full := true
		m.backup = func(_ context.Context, folder string) error {
			if full && folder == folderA {
				return broken(restic.TargetFull)
			}
			return nil
		}
		m.on(2 * day)
		m.want(storageFull)
		full = false
		m.on(5 * time.Hour)
		m.want(solved + storageFull)
	})
}

func TestStaleWhenLoginFailureBecomesOffline(t *testing.T) {
	simulate(t, func(t *testing.T, m *machine) {
		kind := restic.AuthRejected
		m.backup = func(context.Context, string) error { return broken(kind) }
		m.on(2*day + 12*time.Hour)
		m.want(loginRejected)
		kind = restic.Offline
		m.on(12*time.Hour + 30*time.Minute)
		m.want()
		m.on(time.Hour)
		m.want(aStale)
	})
}

// The parts of the upkeep are judged by themselves, whatever the backups do.
func TestUpkeepOverdue(t *testing.T) {
	for name, tc := range map[string]struct {
		limit time.Duration
		kinds []restic.Kind // fewer for the long ones, which are slow to simulate
		title string
	}{
		"forget": {4 * day, []restic.Kind{restic.Offline, restic.LocalDiskFull, restic.Unknown}, "old backups have not been removed for too long"},
		"prune":  {10 * day, []restic.Kind{restic.Offline, restic.LocalDiskFull}, "unused space has not been freed for too long"},
		"check":  {10 * day, []restic.Kind{restic.Offline}, "the backups have not been checked for too long"},
		"trial":  {33 * day, []restic.Kind{restic.LocalDiskFull}, "no trial restore has succeeded for too long"},
	} {
		for _, kind := range tc.kinds {
			t.Run(name+" "+kind.String(), func(t *testing.T) {
				simulate(t, func(t *testing.T, m *machine) {
					m.folders[0].Every = day // or the trial takes long to simulate
					fails := true
					m.upkeep = func(part string) error {
						if fails && part == name {
							return broken(kind)
						}
						return nil
					}
					m.on(tc.limit)
					m.want()
					m.on(2 * time.Hour)
					if len(m.mails) == 1 {
						happened := explain("", kind.String()).happened
						if body := m.mails[0].body; !strings.Contains(body, happened) || !strings.Contains(body, "it failed") {
							t.Errorf("no reason in %q", body)
						}
					}
					m.want(tc.title)
					m.on(2 * day)
					m.want()
					fails = false
					m.on(2 * time.Hour)
					m.want(solved + tc.title)
				})
			})
		}
	}
}

func TestCleanupIsNotOverdueWhilePaused(t *testing.T) {
	simulate(t, func(t *testing.T, m *machine) {
		looks := 0
		m.upkeep = func(name string) error {
			if looks++; name == "check" && looks < 10 {
				looks = 10
				return broken(restic.Damaged)
			}
			return nil
		}
		m.on(20 * day)
		m.want(damaged)
		m.start().ResumeCleanup(true)
		m.on(4 * time.Hour)
		m.want(resumed)
	})
}

// The prune waits for a folder that is never finished. The mail about the folder is
// enough, but a prune that then fails by itself is told about.
func TestHeldPruneIsNotOverdue(t *testing.T) {
	simulate(t, func(t *testing.T, m *machine) {
		m.folders[0].Every = day
		m.folders = append(m.folders, config.Folder{Path: folderB, Every: day})
		m.backup = func(_ context.Context, folder string) error {
			if folder == folderB {
				return broken(restic.Interrupted)
			}
			return nil
		}
		pruned := false
		m.upkeep = func(name string) error {
			if name == "prune" {
				pruned = true
				return broken(restic.Unknown)
			}
			return nil
		}
		m.on(29 * day)
		m.want(bStale)
		if pruned {
			t.Error("pruned before the backup was finished")
		}
		m.on(10 * day)
		m.want()
		m.on(2 * day)
		m.want("unused space has not been freed for too long")
	})
}

// The check that finds damage again and again is the reminder.
func TestReminderAboutDamage(t *testing.T) {
	simulate(t, func(t *testing.T, m *machine) {
		m.upkeep = func(name string) error {
			if name == "check" || name == "trial" {
				return broken(restic.Damaged)
			}
			return nil
		}
		m.on(20 * day)
		m.want(damaged, "the backups have not been checked for too long")
	})
}

func TestThreeDaysOffline(t *testing.T) {
	simulate(t, func(t *testing.T, m *machine) {
		m.folders = []config.Folder{{Path: folderA, Every: 4 * time.Hour}, {Path: folderB, Every: day},
			{Path: "/c", Every: 12 * time.Hour}, {Path: "/weekly", Every: 7 * day}}
		m.on(day)
		m.backup = func(context.Context, string) error { return broken(restic.Offline) }
		m.upkeep = func(string) error { return broken(restic.Offline) }
		m.on(4 * day)
		if len(m.mails) != 1 {
			t.Errorf("%d mails: %q", len(m.mails), m.mails)
		}
		m.mails = nil
		m.backup = func(context.Context, string) error { return nil }
		m.upkeep = func(string) error { return nil }
		m.on(day)
		if len(m.mails) != 1 || !strings.Contains(m.mails[0].subject, solved) || len(m.state.Problems) != 0 {
			t.Errorf("mails %q, left %+v", m.mails, m.state.Problems)
		}

		// Only one folder never gets through.
		m.mails = nil
		m.backup = func(_ context.Context, folder string) error {
			if folder == folderA {
				return broken(restic.Offline)
			}
			return nil
		}
		m.on(6 * day)
		m.want(aStale)
	})
}

// A mail about something that must be fixed holds back the others for a while only.
// It may have been fixed long ago without a backup that shows it.
func TestFixedButNoBackup(t *testing.T) {
	for name, tc := range map[string]struct {
		kind       restic.Kind
		first      string
		everyNight bool // the computer is shut down
	}{
		"login, stopped every evening": {restic.AuthRejected, loginRejected, true},
		"full, stopped every evening":  {restic.TargetFull, storageFull, true},
		"login, never ends":            {restic.AuthRejected, loginRejected, false},
	} {
		t.Run(name, func(t *testing.T) {
			simulate(t, func(t *testing.T, m *machine) {
				m.backup = func(context.Context, string) error { return broken(tc.kind) }
				m.on(day)
				m.want(tc.first)
				m.backup = func(ctx context.Context, _ string) error { return takes(ctx, 100*day) }
				if !tc.everyNight {
					m.on(30 * day)
				} else {
					for range 30 {
						m.on(8 * time.Hour)
						time.Sleep(16 * time.Hour)
					}
				}
				if len(m.mails) == 0 || !strings.Contains(m.mails[0].body, "is running now") {
					t.Errorf("mails %q", m.mails)
				}
				m.want(aStale)
			})
		})
	}
}

func TestOneReminder(t *testing.T) {
	for kind, title := range map[restic.Kind]string{
		restic.AuthRejected: loginRejected, restic.NoRepository: "the backups are gone from the backup storage",
	} {
		t.Run(kind.String(), func(t *testing.T) {
			simulate(t, func(t *testing.T, m *machine) {
				m.folders = append(m.folders, config.Folder{Path: folderB, Every: day})
				m.on(13 * time.Hour)
				m.backup = func(context.Context, string) error { return broken(kind) }
				m.upkeep = func(string) error { return broken(kind) }
				m.on(30 * day)
				m.want(title, "2 folders have not been backed up for too long")
			})
		})
	}
}

// The next folder can run for weeks after the one that showed that the login works.
func TestSolvedDuringNextBackup(t *testing.T) {
	simulate(t, func(t *testing.T, m *machine) {
		m.folders = append(m.folders, config.Folder{Path: folderB, Every: 4 * time.Hour})
		m.backup = func(context.Context, string) error { return broken(restic.AuthRejected) }
		m.on(2 * time.Hour)
		m.want(loginRejected)
		time.Sleep(2 * time.Hour) // so that both are tried in the first pass
		fixed := time.Now()
		m.backup = func(ctx context.Context, folder string) error {
			if folder == folderB {
				return takes(ctx, 100*day)
			}
			return nil
		}
		m.on(30 * day)
		if len(m.mails) == 2 {
			if wait := m.sentAt[1].Sub(fixed); wait > 2*time.Minute {
				t.Errorf("solved %v after the first success", wait)
			}
			if body := m.mails[1].body; strings.Contains(body, "login") || strings.Contains(body, "it failed") {
				t.Errorf("the login is still the reason in %q", body)
			}
		}
		m.want(solved+loginRejected, bStale, aStale) // it has to wait for the other one
	})
}

func TestFullTargetDoesNotHideUpkeep(t *testing.T) {
	simulate(t, func(t *testing.T, m *machine) {
		m.folders = append(m.folders, config.Folder{Path: folderB, Every: day})
		m.backup = func(_ context.Context, folder string) error {
			if folder == folderA {
				return broken(restic.TargetFull)
			}
			return nil
		}
		m.upkeep = func(name string) error {
			if name == "prune" {
				return broken(restic.Locked)
			}
			return nil
		}
		m.on(60 * day)
		m.want(storageFull, aStale, "unused space has not been freed for too long")
	})
}

// One folder always finds the target full. That says nothing for ever about another
// one, which worked and then is never completed.
func TestMailAboutOtherFolderHoldsBackForAWhile(t *testing.T) {
	for name, everyNight := range map[string]bool{"stopped every evening": true, "never ends": false} {
		t.Run(name, func(t *testing.T) {
			simulate(t, func(t *testing.T, m *machine) {
				m.folders = append(m.folders, config.Folder{Path: folderB, Every: day})
				works := true
				m.backup = func(ctx context.Context, folder string) error {
					switch {
					case folder == folderA:
						return broken(restic.TargetFull)
					case works:
						return nil
					}
					return takes(ctx, 100*day)
				}
				m.on(10 * day)
				m.want(storageFull, aStale)
				works = false
				if !everyNight {
					m.on(30 * day)
				} else {
					for range 30 {
						m.on(8 * time.Hour)
						time.Sleep(16 * time.Hour)
					}
				}
				if len(m.mails) == 0 || !strings.Contains(m.mails[0].subject, bStale) {
					t.Errorf("mails %q", m.mails)
				}
				for _, mail := range m.mails[min(1, len(m.mails)):] { // the upkeep has to wait for B
					if strings.Contains(mail.subject, "the folder") {
						t.Errorf("another mail %q", mail.subject)
					}
				}
			})
		})
	}
}

func TestLongOutage(t *testing.T) {
	simulate(t, func(t *testing.T, m *machine) {
		m.folders = []config.Folder{{Path: folderA, Every: 4 * time.Hour}, {Path: folderB, Every: day},
			{Path: "/c", Every: 12 * time.Hour}, {Path: "/weekly", Every: 7 * day}}
		m.on(23 * time.Hour)
		m.backup = func(context.Context, string) error { return broken(restic.Offline) }
		m.upkeep = func(string) error { return broken(restic.Offline) }
		m.on(5 * day)
		m.want(bStale)
		m.on(15 * day)
		// Those that were held back share one. The last one is overdue much later.
		m.want("2 folders have not been backed up for too long", `the folder "/weekly" has not been backed up for too long`)
	})
}

// A first backup that waits is not silent.
func TestFirstBackupWaitsForAccess(t *testing.T) {
	const title = "the first backup waits for Full Disk Access"
	simulate(t, func(t *testing.T, m *machine) {
		refused := true
		m.access = func() (string, bool) { return "/Users/me/Library/Mail", refused }
		m.backup = func(context.Context, string) error {
			if refused {
				t.Error("a backup was made")
			}
			return nil
		}
		m.on(10 * time.Minute)
		m.want()
		m.on(10 * time.Minute)
		if len(m.mails) == 1 && !strings.Contains(m.mails[0].body, `"rootcellar backup"`) {
			t.Errorf("no way on in\n%s", m.mails[0].body)
		}
		m.want(title)
		refused = false
		m.on(5 * time.Minute)
		m.want("solved: " + title)
	})
}

// The mail about Full Disk Access does not wait for a backup that takes days, and does not
// hide that a folder is not backed up.
func TestFullDiskAccess(t *testing.T) {
	const title = "macOS does not let Rootcellar read all files"
	simulate(t, func(t *testing.T, m *machine) {
		m.state.WithoutAccess = true
		refused, backups := true, 0
		m.access = func() (string, bool) { return "/Users/me/Library/Mail", refused }
		m.backup = func(ctx context.Context, _ string) error {
			backups++
			if backups > 1 {
				return nil
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(2 * day):
				return nil
			}
		}
		m.on(10 * time.Minute)
		m.want()
		m.on(10 * time.Minute)
		if len(m.mails) == 1 {
			body := m.mails[0].body
			for _, text := range []string{"Everything that Rootcellar can read is still backed up", "Mail, Messages and Safari",
				"Documents and Desktop", `"rootcellar status --files"`,
				"Full Disk Access, and turn on Rootcellar", `"rootcellar restart"`, "/Users/me/Library/Mail"} {
				if !strings.Contains(body, text) {
					t.Errorf("no %q in\n%s", text, body)
				}
			}
		}
		m.want(title)
		m.on(9 * day)
		m.want()
		if backups < 40 {
			t.Errorf("%d backups", backups)
		}
		refused = false
		m.on(5 * time.Minute)
		m.want("solved: " + title)
		m.on(day)
		m.want()

		refused = true
		m.on(16 * time.Minute)
		m.want(title)
		m.backup = func(context.Context, string) error { return &restic.Error{Kind: restic.Unknown, Message: "no"} }
		m.on(4 * day)
		m.want(`the folder "` + folderA + `" has not been backed up for too long`)
	})
}
