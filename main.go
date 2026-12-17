// SSHYard is a cross-platform SSH client with a native interface: hosts,
// tabs and split panes of terminals drawn by its own VT engine, and SFTP.
package main

import (
	"context"
	"errors"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/Licoy/sshyard/internal/app"
	"github.com/Licoy/sshyard/internal/awake"
	"github.com/Licoy/sshyard/internal/gtkfix"
	"github.com/Licoy/sshyard/internal/keychain"
	"github.com/Licoy/sshyard/internal/launch"
	"github.com/Licoy/sshyard/internal/macfix"
	"github.com/Licoy/sshyard/internal/netwatch"
	"github.com/Licoy/sshyard/internal/portable"
	"github.com/Licoy/sshyard/internal/settings"
	"github.com/Licoy/sshyard/internal/theme"
	"github.com/Licoy/sshyard/internal/updater"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

func themeSource(m theme.Mode) mygo.ThemeSource {
	switch m {
	case theme.Light:
		return mygo.ThemeLight
	case theme.Dark:
		return mygo.ThemeDark
	}
	return mygo.ThemeSystem
}

// platform is the app's hooks into MyGo.
func platform() app.Platform {
	return app.Platform{
		Post:           postUI,
		ResolveStorage: storagePaths,
		InstallStdLog:  true,
		Version:        mygo.App.Version(),
		Storage:        storage,
		CacheDir:       cacheDir,
		Secrets:        keychain.System{},
		Updates:        updater.MygoBackend{},
		SetTheme:       func(m theme.Mode) { mygo.Theme.SetSource(themeSource(m)) },
		SetLocale:      mygo.App.SetLocale,
		OpenPath:       mygo.Shell.OpenPath,
		CopySecret: func(text string) error {
			return mygo.Clipboard.Write(transfer.TextData(text), mygo.ClipboardOptions{Concealed: true})
		},
		PickFile: func(title string, extensions ...string) (string, error) {
			var filters []mygo.FileFilter
			if len(extensions) > 0 {
				filters = []mygo.FileFilter{{Name: title, Extensions: extensions}}
			}
			paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Title: title, Filters: filters, ShowHiddenFiles: true})
			if err != nil || len(paths) == 0 {
				return "", err
			}
			return paths[0], nil
		},
		PickFiles: func(title string, extensions ...string) ([]string, error) {
			var filters []mygo.FileFilter
			if len(extensions) > 0 {
				filters = []mygo.FileFilter{{Name: title, Extensions: extensions}}
			}
			return mygo.Dialog.Open(mygo.OpenDialogOptions{Title: title, Filters: filters, Multiple: true, ShowHiddenFiles: true})
		},
		SaveFile: func(title, path string) (string, error) {
			return mygo.Dialog.Save(mygo.SaveDialogOptions{Title: title, DefaultPath: path, CreateDirectories: true})
		},
		PickFolder: func(title, start string) (string, error) {
			paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Title: title, DefaultPath: start, Directory: true, CreateDirectories: true, ShowHiddenFiles: true})
			if err != nil || len(paths) == 0 {
				return "", err
			}
			return paths[0], nil
		},
		OpenWith:       openWith,
		OpenWindow:     openWindow,
		WatchNetwork:   netwatch.Watch,
		Awake:          awake.System(),
		WatchSleep:     watchSleep,
		OpenAtLogin:    mygo.App.OpenAtLogin,
		SetOpenAtLogin: mygo.App.SetOpenAtLogin,
	}
}

// watchSleep calls fn as the screen locks or the computer goes to sleep.
func watchSleep(fn func()) (stop func()) {
	offLock := mygo.Power.OnLockScreen(fn)
	offSleep := mygo.Power.OnSuspend(fn)
	return func() {
		offLock()
		offSleep()
	}
}

// storage is where the data of this copy may move, nil where it cannot;
// cacheDir is where a portable copy copies the files it opens in other
// apps. setupStorage sets them before the app runs.
var (
	storage  *app.Storage
	cacheDir string
)

// setupStorage keeps the data of a portable copy beside its executable,
// in place of the user's application data, after making the move the
// last launch asked for (portable.Apply).
func setupStorage() {
	if runtime.GOOS != "windows" && runtime.GOOS != "linux" || os.Getenv("SSHYARD_DATA_DIR") != "" {
		return
	}
	exe, err := os.Executable()
	if err == nil {
		exe, err = filepath.EvalSymlinks(exe)
	}
	config, cerr := os.UserConfigDir()
	if err != nil || cerr != nil {
		return
	}
	dir, appData := filepath.Dir(exe), filepath.Join(config, mygo.App.Name())
	// The copy that asked quits as this one starts: wait for its lock.
	moveErr := portable.Apply(dir, appData, 15*time.Second)
	if moveErr != nil {
		log.Printf("sshyard: data move failed: %v", moveErr)
	}
	here := portable.Active(runtime.GOOS, dir)
	if here {
		d := portable.Path(dir)
		mygo.App.SetPath(mygo.PathUserData, d)
		mygo.App.SetPath(mygo.PathCache, filepath.Join(d, "cache"))
		mygo.App.SetPath(mygo.PathLogs, filepath.Join(d, "logs"))
		cacheDir = filepath.Join(d, "cache", "open")
	}
	if !portable.Supported(runtime.GOOS, dir) {
		return
	}
	storage = &app.Storage{Portable: here, PortableDir: portable.Path(dir), AppDataDir: appData, MoveErr: moveErr,
		Move: func() error {
			if err := portable.Request(dir, !here); err != nil {
				return err
			}
			relaunch()
			return nil
		}}
}

func relaunch() { mygo.App.Relaunch(launch.RelaunchFlag) }

func storagePaths() (app.StoragePaths, error) {
	canonical, err := mygo.App.Path(mygo.PathUserData)
	if err != nil {
		return app.StoragePaths{}, err
	}
	dir := os.Getenv("SSHYARD_DATA_DIR")
	var logsDir string
	if dir == "" {
		dir = canonical
		if p, lerr := mygo.App.Path(mygo.PathLogs); lerr == nil && p != "" {
			logsDir = p
		} else {
			logsDir = filepath.Join(canonical, "logs")
		}
	} else {
		logsDir = filepath.Join(dir, "logs")
	}
	return app.StoragePaths{DataDir: dir, LogsDir: logsDir, LockPath: filepath.Join(canonical, "secrets.lock"), Scope: mygo.App.Name()}, nil
}

// updatePlugin is the update window, which checks soon after launch and
// at the interval of the saved settings while their automatic checks are
// on. It reads them before the app runs, so a new interval applies at the
// next launch; the app keeps the automatic checks in step after.
func updatePlugin() mygo.Plugin {
	s := settings.Default()
	if p, err := storagePaths(); err == nil {
		if saved, err := settings.Load(filepath.Join(p.DataDir, "settings.json")); err == nil {
			s = saved
		}
	}
	return updater.Plugin(time.Duration(s.UpdateIntervalHours)*time.Hour, s.CheckUpdates)
}

// windowVibrancy is the material behind the window: the sidebar material
// on macOS only (on Windows a material window loses its menu bar, and
// Linux has none).
func windowVibrancy() mygo.Vibrancy {
	if runtime.GOOS == "darwin" {
		return mygo.VibrancySidebar
	}
	return mygo.VibrancyNone
}

// ownWindowButtons says the app draws the window's buttons in its title
// bar: on Linux and Windows. macOS keeps its traffic lights.
func ownWindowButtons() bool { return runtime.GOOS != "darwin" }

// appMenu is MyGo's default menu bar (macOS) with Close Window on ⇧⌘W:
// ⌘W closes the focused pane, as in Terminal, and the menu would take it
// before the window does. The View menu leaves out the page's items
// (reload and zoom): a window of native UI has no page, so they do
// nothing, yet the menu would take ⌘R (reconnect) and ⌘=, ⌘- and ⌘0 (the
// app's zoom) before the window does.
func appMenu() *mygo.Menu {
	return mygo.NewMenu([]*mygo.MenuItem{
		{Role: mygo.RoleAppMenu},
		{Role: mygo.RoleFileMenu, Submenu: []*mygo.MenuItem{{Role: mygo.RoleClose, Accelerator: "CmdOrCtrl+Shift+W"}}},
		{Role: mygo.RoleEditMenu},
		{Role: mygo.RoleViewMenu, Submenu: []*mygo.MenuItem{{Role: mygo.RoleToggleDevTools}, mygo.Separator(), {Role: mygo.RoleToggleFullScreen}}},
		{Role: mygo.RoleWindowMenu},
	})
}

func commandLineLaunch(args []string, wd string) func(*app.App) {
	request, connect, err := launch.Connect(args)
	if !connect {
		dir := launch.Dir(args, wd)
		return func(a *app.App) { a.SetLaunchDir(dir) }
	}
	if err != nil {
		return (*app.App).SetLaunchConnectError
	}
	return func(a *app.App) {
		if request.IgnoredOptions != 0 {
			log.Printf("sshyard: command-line SSH connection ignored %d unknown PuTTY option(s)", request.IgnoredOptions)
		}
		a.SetLaunchConnect(request, wd)
	}
}

func main() {
	if !mygo.App.RequestSingleInstanceLock() {
		return
	}
	wd, _ := os.Getwd()
	startupLaunch := commandLineLaunch(os.Args[1:], wd)
	// MyGo's updater relaunches with the current arguments by default.
	// The command line belongs to this launch and has now been consumed.
	os.Args = os.Args[:1]
	setupStorage()
	mygo.Use(updatePlugin())
	if runtime.GOOS == "darwin" {
		mygo.App.SetMenu(appMenu())
	}
	var a *app.App
	var d *desktop
	// MyGo delivers both open callbacks on the main thread. Hold requests
	// that arrive before there is an App to receive them.
	var earlyLaunches []func(*app.App)
	submitLaunch := func(action func(*app.App)) {
		if a == nil {
			earlyLaunches = append(earlyLaunches, action)
			return
		}
		if d != nil {
			d.show()
		}
		action(a)
	}
	mygo.App.WhenReady(func() {
		// Linux: size the window buttons' bar to its buttons, and keep text
		// in its color with cairo before 1.17.8 (see gtkfix).
		gtkfix.Apply()
		gtkfix.TextColor()
		// Startup failures are presented with safe, localized diagnostics in the UI.
		p := platform()
		p.SetTrayIcon = func(style string) error { return d.setTrayIcon(style) }
		p.SetRememberLayout = changeRememberLayout
		p.Notify = showNotification
		p.Relaunch = relaunch
		p.MainWindowBackground = func() bool {
			return d != nil && (!mygo.App.IsActive() || !d.window.IsFocused() || !d.window.IsVisible() || d.window.IsMinimized())
		}
		p.ActivateMainWindow = func() {
			d.show()
			d.window.Focus()
		}
		p.MainWindowPosition = func() (x, y int) {
			mygo.RunOnMain(func() { x, y = d.window.Position() })
			return x, y
		}
		a, _ = app.New(p)
		startupLaunch(a)
		startupLaunch = nil
		for _, action := range earlyLaunches {
			action(a)
		}
		earlyLaunches = nil
		installWindowStates(a)
		mygo.App.OnQuit(a.Close)
		prepareWindowState("main")
		opts := mygo.WindowOptions{
			Title:           "SSHYard",
			Width:           1200,
			Height:          760,
			MinWidth:        820,
			MinHeight:       520,
			StateKey:        "main",
			BackgroundColor: "light-dark(#EDEDF0,#28282A)",
			// Native UI only: no web view anywhere in SSHYard.
			Content: ui.View(a.View),
		}
		applyWorkspaceChrome(&opts, windowFrameless())
		// Started at login: in the tray, unless the window was asked for.
		atLogin := mygo.App.WasOpenedAtLogin()
		opts.Hidden = atLogin && !a.Settings().LoginShowWindow
		w := mygo.NewWindow(opts)
		rememberWindow(w, "main")
		// macOS: right clicks over the title bar reach the tabs (see macfix),
		// once the window has made MyGo's view class.
		macfix.TitleBarClicks()
		d = newDesktop(a, w)
		d.startInTray(atLogin)
		a.Start()
		go updater.CleanLeftovers()
		mygo.App.OnDidResignActive(a.NotifyPendingApprovals)
		w.OnBlur(a.NotifyPendingApprovals)
		w.OnHide(a.NotifyPendingApprovals)
		w.OnMinimize(func() {
			a.SetMinimized(true)
			a.NotifyPendingApprovals()
		})
		w.OnRestore(func() { a.SetMinimized(false) })
		if ownWindowButtons() {
			// Off the frame that clicked them: closing the window there
			// would take it down under the view.
			a.SetWindow(app.WindowControls{
				Minimize:   func() { go w.Minimize() },
				Maximize:   func() { go w.Maximize() },
				Unmaximize: func() { go w.Unmaximize() },
				Close:      func() { go w.Close() },
			})
			a.SetMaximized(w.IsMaximized())
			w.OnMaximize(func() { a.SetMaximized(true) })
			w.OnUnmaximize(func() { a.SetMaximized(false) })
		}
	})
	mygo.App.OnOpenFile(func(dir string) {
		submitLaunch(func(a *app.App) { a.SetLaunchDir(dir) })
	})
	mygo.App.OnSecondInstance(func(args []string, wd string) {
		submitLaunch(commandLineLaunch(args, wd))
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}

func showNotification(ctx context.Context, note app.Notification) (func(), error) {
	n := mygo.NewNotification(mygo.NotificationOptions{ID: note.ID, Title: note.Title, Body: note.Body})
	if note.OnClick != nil {
		n.OnClick(note.OnClick)
	}
	if err := n.ShowContext(ctx); err != nil {
		// Remove the request from the native authorization queue, too.
		if ctx.Err() != nil {
			n.Close()
		}
		if errors.Is(err, mygo.ErrNotificationsDenied) {
			return nil, app.ErrNotificationsDenied
		}
		return nil, err
	}
	return n.Close, nil
}
