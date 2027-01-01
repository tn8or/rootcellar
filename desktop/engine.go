// SPDX-License-Identifier: MPL-2.0

package main

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"time"

	"github.com/tn8or/rootcellar/desktop/internal/bridge"
	"github.com/tn8or/rootcellar/desktop/internal/status"
	"github.com/tn8or/rootcellar/internal/alert"
	"github.com/tn8or/rootcellar/internal/bundle"
	"github.com/tn8or/rootcellar/internal/cli"
	"github.com/tn8or/rootcellar/internal/config"
	"github.com/tn8or/rootcellar/internal/secrets"
	"github.com/tn8or/rootcellar/internal/service"
)

// lookEvery is how often the tray icon looks at the backups by itself. While the window can
// be seen, its page asks far more often, and the tray icon shows that too.
const lookEvery = 30 * time.Second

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
		Service: service.New(),
	}, "")
}

func (s *shell) overview(ctx context.Context, _ struct{}) (cli.Overview, error) {
	s.asked.Add(1)
	o, err := s.engine.Overview(ctx)
	if err != nil {
		if ctx.Err() == nil { // or only the page went away
			s.setStatus(status.Status{})
		}
		return o, shown(err)
	}
	s.looked.Store(time.Now().UnixNano())
	s.setStatus(status.Status{Level: status.Level(o.Level), Headline: o.Headline, Causes: o.Causes})
	return o, nil
}

// look keeps the tray icon right while nobody has the window open.
func (s *shell) look() {
	for {
		if time.Since(time.Unix(0, s.looked.Load())) >= lookEvery-time.Second {
			if _, err := s.overview(context.Background(), struct{}{}); err != nil {
				slog.Warn("the state of the backups is not known", "error", err)
			}
		}
		time.Sleep(lookEvery)
	}
}

// act does one thing at a time for the person. It is finished also if the page goes away, as
// what was stopped must be started again.
func (s *shell) act(ctx context.Context, do func(context.Context) error) (any, error) {
	s.acting.Lock()
	defer s.acting.Unlock()
	if err := do(context.WithoutCancel(ctx)); err != nil {
		return nil, shown(err)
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
		if err := s.engine.Stop(ctx); err != nil {
			return err
		}
		return s.engine.Start(ctx)
	})
}

// shown is err for the page.
func shown(err error) error {
	e := cli.Explain(err)
	return &bridge.Error{Code: e.Code, Text: e.Text, Do: e.Do}
}

// backUpFromTray is for the menu, which cannot show why it failed.
func (s *shell) backUpFromTray() {
	if _, err := s.backUpNow(context.Background(), struct{ Folder string }{}); err != nil {
		slog.Warn("no backup was asked for", "error", err)
		s.open() // where the state is, with what to do
	}
}
