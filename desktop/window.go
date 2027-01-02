// SPDX-License-Identifier: MPL-2.0

package main

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
	"github.com/wailsapp/wails/v3/pkg/services/dock"

	"github.com/tn8or/rootcellar/desktop/internal/bridge"
	"github.com/tn8or/rootcellar/desktop/internal/first"
	"github.com/tn8or/rootcellar/desktop/internal/folders"
	"github.com/tn8or/rootcellar/desktop/internal/getback"
	"github.com/tn8or/rootcellar/desktop/internal/notices"
	"github.com/tn8or/rootcellar/desktop/internal/quit"
	"github.com/tn8or/rootcellar/desktop/internal/status"
	"github.com/tn8or/rootcellar/desktop/ui"
	"github.com/tn8or/rootcellar/internal/cli"
)

// showAnyway is how long the window waits for its page before it is shown without.
const showAnyway = 5 * time.Second

// shell is the window, the tray icon and the notifications.
type shell struct {
	app    *application.App
	window *application.WebviewWindow
	page   *ui.Page
	dock   *dock.DockService
	tray   *application.SystemTray
	line   *application.MenuItem // the first one in the menu of the tray icon
	notes  *notifier
	test   *selfTest // or nil

	hidden   bool          // at the start
	started  chan struct{} // closed when all of the above is there
	wentBack atomic.Int32  // how often the window went back to its page

	moving sync.Mutex // while the window is shown or hidden
	first  sync.Once  // the first time that it is shown
	fitted sync.Once  // to the screen

	quitting sync.Mutex // locked for good when the person has asked

	telling sync.Mutex
	watch   status.Watch
	told    struct { // what the tray icon shows
		level status.Level
		line  string
	}

	engine     *cli.App
	acting     sync.Mutex   // while it does something for the person
	restarting atomic.Bool  // the background job
	asked      atomic.Int64 // how often the page or the tray icon has asked how the backups are
	looker     status.Looker
	gate       quit.Gate  // which each way to quit goes through
	flow       first.Flow // the pages for the first start
	folders    folders.Pages
	getback    getback.Pages
}

// website is what the link at the bottom opens. The page cannot name another address.
const website = "https://rootcellar.dk"

// newShell makes the app. With hidden, the window is not shown before the person asks for it.
func newShell(test *selfTest, hidden bool) *shell {
	s := &shell{test: test, hidden: hidden, started: make(chan struct{}), dock: dock.New(), notes: newNotifier(), engine: newEngine()}
	s.flow = s.newFlow()
	funcs := map[string]bridge.Func{
		"about":     bridge.Call(s.about),
		"licences":  bridge.Call(func(context.Context, struct{}) (string, error) { return notices.Text, nil }),
		"website":   bridge.Call(func(context.Context, struct{}) (any, error) { return nil, openPage(website) }),
		"ready":     bridge.Call(s.ready),
		"overview":  bridge.Call(s.overview),
		"history":   bridge.Call(s.history),
		"historyOf": bridge.Call(s.historyOf),
		"backUpNow": bridge.Call(s.backUpNow),
		"start":     bridge.Call(s.start),
		"restart":   bridge.Call(s.restart),
	}
	maps.Copy(funcs, s.flow.Funcs())
	s.folders = folders.Pages{Engine: s.engine, Work: &s.acting, Quiet: &s.restarting, Choose: s.chooseWhat, Tell: s.notes.send}
	maps.Copy(funcs, s.folders.Funcs())
	s.getback = getback.Pages{Engine: s.engine, Work: &s.acting, Choose: s.choosePlace, Open: openFolder, Ended: s.restoreEnded}
	maps.Copy(funcs, s.getback.Funcs())
	s.page = ui.New(bridge.New(funcs))
	s.looker = status.Looker{Look: s.look, Unknown: func() { s.setStatus(status.Status{}) }}
	s.gate = quit.Gate{Work: &s.acting, Soon: quitSoon, Limit: quitLimit, Tell: func() { s.tell("Quit Rootcellar", waitText, func() {}) }, Quit: func() { s.app.Quit() }}
	if runtime.GOOS == "darwin" { // where the Dock and a logout ask too, and wait for an answer
		s.gate.Hold = func() bool {
			if quit.Question(s.getback.Busy(), s.folders.Unsaved()) == "" {
				return false
			}
			go s.quit()
			return true
		}
	}
	options := application.Options{
		Name:        "Rootcellar",
		Description: "Encrypted backups of your folders",
		Logger:      slog.Default(),
		Services:    []application.Service{application.NewService(s.notes)},
		Assets: application.AssetOptions{
			Handler: s.page,
			// In front of what Wails offers a page: windows, files, the clipboard and more.
			Middleware: func(http.Handler) http.Handler { return s.page },
		},
		ErrorHandler: s.failed,
		ShouldQuit: func() bool { // also when it is the system that wants it
			if s.gate.Held() {
				return false
			}
			s.flow.Cancel() // what can be stopped without harm does not keep it
			return s.gate.End(quitTotal, s.getback.Stop)
		},
		Mac: application.MacOptions{ActivationPolicy: application.ActivationPolicyAccessory},
		Windows: application.WindowsOptions{
			WndClass:                      "Rootcellar", // see findOtherApp
			DisableQuitOnLastWindowClosed: true,
			WebviewUserDataPath:           s.webFolder(),
			// WebView2 finds no other computer, whatever the page or Edge itself asks for. A
			// proxy would find them for it.
			AdditionalBrowserArgs: []string{`--host-resolver-rules="MAP * ~NOTFOUND"`, "--no-proxy-server", "--disable-background-networking", "--disable-pinch"},
		},
	}
	if test == nil {
		if !hidden { // as nobody has asked for that one
			makeWay(number, findOtherApp(), askBeforeStart)
		}
		options.SingleInstance = &application.SingleInstanceOptions{
			UniqueID:               "dk.rootcellar.app",
			OnSecondInstanceLaunch: func(application.SecondInstanceData) { go s.openWhenStarted() },
		}
		letOtherInstanceComeForward()
	}
	s.app = application.New(options) // ends the program if another instance runs
	s.notes.clicked(func() { go s.openWhenStarted() })

	if runtime.GOOS == "darwin" {
		s.app.Menu.Set(s.macMenu())
	}
	s.window = s.app.Window.NewWithOptions(windowOptions())
	s.window.RegisterHook(events.Common.WindowClosing, func(e *application.WindowEvent) {
		e.Cancel()
		s.hide()
	})
	goBack := func(*application.WindowEvent) {
		if s.page.Left() {
			slog.Warn("the window loaded something else than its page, and goes back")
			s.wentBack.Add(1)
			s.window.SetURL("/")
		}
	}
	s.window.OnWindowEvent(events.Windows.WebViewNavigationCompleted, goBack)
	s.window.OnWindowEvent(events.Mac.WebViewDidFinishNavigation, goBack)
	if !stayOnOwnPage() {
		slog.Error("the window may open other pages, as Wails has changed")
	}
	s.app.Event.OnApplicationEvent(events.Mac.ApplicationShouldHandleReopen, func(*application.ApplicationEvent) { s.open() })
	s.app.Event.OnApplicationEvent(events.Common.ThemeChanged, func(*application.ApplicationEvent) { s.paint() })
	s.app.Event.OnApplicationEvent(events.Common.ApplicationStarted, func(*application.ApplicationEvent) {
		close(s.started)
		if test != nil {
			test.run(s)
			return
		}
		if !hidden {
			time.AfterFunc(showAnyway, s.openFirst)
		}
		go s.looker.Run(context.Background(), time.Tick(status.Tick))
		go s.renew()
		if runtime.GOOS == "darwin" {
			// The person may have given the access in System Settings, where macOS offers to
			// quit this program and to open it again.
			go s.flow.Access(false)
		}
	})
	s.makeTray()
	return s
}

// The size that the window has at first, in points, with its title bar. Two folders and a
// backup that runs can be seen in it without scrolling.
const windowWidth, windowHeight = 920, 800

// windowAir is how much of the screen stays free beside the window, and above and below it.
const windowAir = 40

// fitting returns the size for the window on a screen with this room, without the taskbar,
// the Dock and the menu bar. A screen of 1080 pixels has only 672 points for a window on
// Windows if it shows everything at 150 %.
func fitting(room application.Rect) (width, height int) {
	if room.IsEmpty() { // not known
		return windowWidth, windowHeight
	}
	return min(windowWidth, room.Width-windowAir), min(windowHeight, room.Height-windowAir)
}

// fit makes the window smaller before it is first shown, if the screen is too small for it.
func (s *shell) fit() {
	screen, err := s.window.GetScreen()
	if err != nil || screen == nil {
		screen = s.app.Screen.GetPrimary()
	}
	if screen == nil {
		return
	}
	if width, height := fitting(screen.WorkArea); width < windowWidth || height < windowHeight {
		s.window.SetSize(width, height)
		s.window.Center()
	}
}

func windowOptions() application.WebviewWindowOptions {
	options := application.WebviewWindowOptions{
		Name: "main", Title: "Rootcellar", URL: "/",
		Width: windowWidth, Height: windowHeight, MinWidth: 560, MinHeight: 420,
		Hidden:                     true, // until the page is ready, so that it does not flash
		DefaultContextMenuDisabled: true,
		Permissions:                map[application.PermissionType]application.Permission{},
		Windows: application.WindowsWindow{Permissions: map[application.CoreWebView2PermissionKind]application.CoreWebView2PermissionState{
			application.CoreWebView2PermissionKindUnknownPermission: application.CoreWebView2PermissionStateDeny,
			application.CoreWebView2PermissionKindOtherSensors:      application.CoreWebView2PermissionStateDeny,
		}},
	}
	// On Windows, Wails allows all of them if none is named.
	for _, p := range []application.PermissionType{
		application.PermissionMicrophone, application.PermissionCamera, application.PermissionGeolocation,
		application.PermissionNotifications, application.PermissionClipboardRead,
	} {
		options.Permissions[p] = application.PermissionDeny
	}
	options.Mac.WebviewPreferences.TabFocusesLinks.Set(true) // and buttons, for the keyboard
	return options
}

// macMenu is the menu bar. The one of Wails has Reload and a link to Wails.
func (s *shell) macMenu() *application.Menu {
	menu := application.NewMenu()
	own := menu.AddSubmenu("Rootcellar")
	own.AddRole(application.About)
	own.AddSeparator()
	own.AddRole(application.Hide)
	own.AddRole(application.HideOthers)
	own.AddRole(application.UnHide)
	own.AddSeparator()
	own.Add("Quit Rootcellar").SetAccelerator("CmdOrCtrl+q").OnClick(func(*application.Context) { s.quit() })
	menu.AddRole(application.FileMenu)
	menu.AddRole(application.EditMenu)
	menu.AddRole(application.WindowMenu)
	return menu
}

// webFolder is where WebView2 keeps its files. The self-test has its own, as two programs
// can only share one if they agree on everything.
func (s *shell) webFolder() string {
	if runtime.GOOS != "windows" {
		return ""
	}
	if s.test != nil {
		dir, err := os.MkdirTemp("", "rootcellar-self-test-")
		if err == nil {
			return dir
		}
	}
	dir, err := ownFolder()
	if err != nil {
		return "" // Wails has a folder for that
	}
	return filepath.Join(dir, "WebView2")
}

// open shows the window in front. On a Mac, the program has an icon in the Dock while the
// window is open.
func (s *shell) open() {
	s.moving.Lock()
	defer s.moving.Unlock()
	s.dock.ShowAppIcon()
	s.paint()
	s.fitted.Do(s.fit)
	s.window.Show()
	s.window.UnMinimise()
	s.window.Focus()
	s.flow.Away(false)
}

// openWhenStarted is for what can come from outside while the app still starts.
func (s *shell) openWhenStarted() {
	<-s.started
	s.open()
}

func (s *shell) openFirst() { s.first.Do(s.open) }

func (s *shell) hide() {
	s.moving.Lock()
	defer s.moving.Unlock()
	s.window.Hide()
	s.flow.Away(true)
	s.dock.HideAppIcon()
}

// paint gives the window the colour of its page, which is seen before the page is there and
// while the window is made larger. style.css has the same as --window.
func (s *shell) paint() {
	colour := application.NewRGB(0xfb, 0xf2, 0xde)
	if s.app.Env.IsDarkMode() {
		colour = application.NewRGB(0x21, 0x0c, 0x1a)
	}
	s.window.SetBackgroundColour(colour)
}

type about struct {
	Version string `json:"version"`
	System  string `json:"system"`
	Setup   bool   `json:"setup"` // the last pages of the setup were not seen yet
}

func (s *shell) about(context.Context, struct{}) (about, error) {
	return about{Version: version(), System: runtime.GOOS, Setup: s.flow.Unfinished()}, nil
}

type ready struct {
	Version string // that it shows
	Guarded bool   // the Content-Security-Policy works
}

// ready is called by the page when it can be seen.
func (s *shell) ready(_ context.Context, page ready) (any, error) {
	if s.test != nil {
		s.test.pageReady(page)
	}
	s.folders.Fresh()
	if !s.hidden {
		go s.openFirst() // the page may not wait for its own window
	}
	return nil, nil
}

// failed gets the errors of Wails. After a fatal one, Wails ends the program.
func (s *shell) failed(err error) {
	slog.Error("wails", "error", err)
	if fatal := (*application.FatalError)(nil); errors.As(err, &fatal) {
		if s.test != nil {
			s.test.end(err.Error())
		}
		tellBeforeStart("Rootcellar had to close its window. Your backups do not need it. Open it again, and if this happens again, restart the computer.\n\n" + err.Error())
	}
}
