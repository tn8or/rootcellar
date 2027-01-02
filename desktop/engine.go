// SPDX-License-Identifier: MPL-2.0

package main

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"time"

	"github.com/tn8or/rootcellar/desktop/internal/first"
	"github.com/tn8or/rootcellar/desktop/internal/status"
	"github.com/tn8or/rootcellar/internal/alert"
	"github.com/tn8or/rootcellar/internal/awake"
	"github.com/tn8or/rootcellar/internal/bundle"
	"github.com/tn8or/rootcellar/internal/cli"
	"github.com/tn8or/rootcellar/internal/config"
	"github.com/tn8or/rootcellar/internal/photos"
	"github.com/tn8or/rootcellar/internal/secrets"
	"github.com/tn8or/rootcellar/internal/service"
)

// newEngine returns what does the work, with the same parts as the command rootcellar.
func newEngine() *cli.App {
	return cli.NewApp(cli.Program{
		In: strings.NewReader(""), Out: io.Discard, Err: io.Discard, Version: version(),
		Secrets: func(dir string, inFolder bool) secrets.Store {
			if inFolder {
				return secrets.InFolder(dir)
			}
			return secrets.Default(dir)
		},
		Restic: bundle.Ensure,
		Mail: func(cfg config.Alert, password func() (string, error)) alert.Mailer {
			return alert.SMTP{Cfg: cfg, Password: password}
		},
		KeepAwake: func(failed func(error)) func(bool) { // while files are restored
			k := awake.New()
			k.Failed = failed
			return k.Set
		},
		// It opens no library here, but a setup that has one is refused without this.
		Photos:     photos.Opener(),
		Cloud:      photos.CloudOpener(), // only to tell what it does
		Service:    service.New(),
		WithWindow: withCommand,
	}, "")
}

func (s *shell) overview(ctx context.Context, _ struct{}) (cli.Overview, error) {
	s.asked.Add(1)
	began := time.Now() // what it says is not newer
	o, err := s.engine.Overview(ctx)
	if err != nil {
		if ctx.Err() == nil { // or only the page went away
			s.setStatus(status.Status{})
		}
		return o, first.Shown(err)
	}
	s.looker.Looked(began)
	var causes []status.Cause
	for _, c := range o.Causes {
		causes = append(causes, status.Cause(c))
	}
	s.setStatus(status.Status{Level: status.Level(o.Level), Headline: o.Headline, Causes: causes})
	return o, nil
}

func (s *shell) history(ctx context.Context, _ struct{}) (cli.Runs, error) {
	runs, err := s.engine.History(ctx)
	if err != nil {
		return runs, first.Shown(err)
	}
	return runs, nil
}

func (s *shell) historyOf(ctx context.Context, args struct {
	ID     int
	Folder string
}) (cli.RunDetails, error) {
	details, err := s.engine.HistoryOf(ctx, args.ID, args.Folder)
	if err != nil {
		return details, first.Shown(err)
	}
	return details, nil
}

// look keeps the tray icon right while nobody has the window open. While it can be seen, its
// page asks far more often, and the tray icon shows that too.
func (s *shell) look() {
	if _, err := s.overview(context.Background(), struct{}{}); err != nil {
		slog.Warn("the state of the backups is not known", "error", err)
	}
}

// act does one thing at a time for the person. It is finished also if the page goes away, as
// what was stopped must be started again. The app does not end before that; see shell.gate.
func (s *shell) act(ctx context.Context, do func(context.Context) error) (any, error) {
	s.acting.Lock()
	defer s.acting.Unlock()
	if err := do(context.WithoutCancel(ctx)); err != nil {
		return nil, first.Shown(err)
	}
	return nil, nil
}

func (s *shell) backUpNow(ctx context.Context, args struct{ Folder string }) (any, error) {
	return s.act(ctx, func(ctx context.Context) error { return s.engine.BackUpNow(ctx, args.Folder) })
}

func (s *shell) start(ctx context.Context, _ struct{}) (any, error) {
	return s.act(ctx, s.engine.Start)
}

// restart makes the background job read the configuration again. That it stops for a moment
// is no news for the person.
func (s *shell) restart(ctx context.Context, _ struct{}) (any, error) {
	return s.act(ctx, func(ctx context.Context) error {
		s.restarting.Store(true)
		defer s.restarting.Store(false)
		return s.engine.Restart(ctx)
	})
}

// backUpFromTray is for the menu, which cannot show why it failed.
func (s *shell) backUpFromTray() {
	if _, err := s.backUpNow(context.Background(), struct{ Folder string }{}); err != nil {
		slog.Warn("no backup was asked for", "error", err)
		s.open() // where the state is, with what to do
	}
}
