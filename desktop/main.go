// Package desktop is the R3V desktop app: a tray app that runs a team watch
// for each project and a window to commit versions, get updates and manage
// branches. cmd/r3v-desktop runs it, and so can a build with extensions
// (see github.com/nonlabhq/r3v/ext).
package desktop

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"github.com/nonlabhq/r3v/internal/applog"
	"github.com/nonlabhq/r3v/internal/teams"
	"github.com/nonlabhq/r3v/internal/version"
	"log"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
	"github.com/wailsapp/wails/v3/pkg/services/notifications"
)

//go:embed all:frontend/dist
var assets embed.FS

// Run starts the app and returns when it quits (extensions register what
// they add first).
func Run() {
	if err := applog.Setup(logDir()); err != nil {
		log.Printf("log file: %v", err)
	}
	log.Printf("%s %s (%s) starting", version.Name(), version.Full(), version.Channel)
	svc := NewApp()
	ns := notifications.New()

	var window *application.WebviewWindow
	// In the tray, the window lets go of its page: the webview's memory
	// (hundreds of MB with a big project open) goes with it. Shown again,
	// the page comes back as it was (resume.svelte.ts), the project it shows
	// read meanwhile (Prefetch).
	var asleep atomic.Bool
	asleep.Store(slices.Contains(os.Args[1:], backgroundFlag))
	sleep := func() {
		window.Hide()
		if !asleep.Swap(true) {
			window.SetURL(blankURL)
		}
	}
	showWindow := func() {
		if window != nil {
			if asleep.Swap(false) {
				svc.prefetch()
				window.SetURL(windowURL())
			}
			window.Show()
			window.Restore()
			window.Focus()
		}
	}

	app := application.New(application.Options{
		Name:        "R3V",
		Description: "Version control and collaboration for Ableton Live projects",
		Services: []application.Service{
			application.NewService(svc),
			application.NewService(ns),
		},
		Assets: application.AssetOptions{
			Handler:    application.AssetFileServerFS(assets),
			Middleware: svc.fileServer, // audio previews of project files
		},
		SingleInstance: &application.SingleInstanceOptions{
			UniqueID: instanceID(),
			// R3V started again while it runs: shown (with the r3v:// link it
			// was given, if any: links.go).
			OnSecondInstanceLaunch: func(d application.SecondInstanceData) {
				svc.handLinks(d.Args)
				showWindow()
			},
		},
		Windows: application.WindowsOptions{},
	})

	svc.emit = func(name string, data any) { app.Event.Emit(name, data) }
	svc.notify = func(title, body string) {
		if err := ns.SendNotification(notifications.NotificationOptions{ID: title, Title: title, Body: body}); err != nil {
			log.Printf("notification: %v", err)
		}
	}
	svc.openURL = func(url string) error { return app.Browser.OpenURL(url) }
	svc.quit = func() { app.Quit() }
	go svc.updateInBackground()
	svc.pickDir = func(title string) (string, error) {
		// Browser (server-mode) testing has no native dialogs.
		if dir := os.Getenv("R3V_DEV_PICK_DIR"); dir != "" {
			return dir, nil
		}
		return app.Dialog.OpenFile().
			CanChooseDirectories(true).
			CanChooseFiles(false).
			CanCreateDirectories(true).
			SetTitle(title).
			PromptForSingleSelection()
	}
	svc.pickFile = func(title string) (string, error) {
		if path := os.Getenv("R3V_DEV_PICK_FILE"); path != "" {
			return path, nil
		}
		return app.Dialog.OpenFile().
			CanChooseFiles(true).
			AddFilter("Programs (*.exe)", "*.exe").
			SetTitle(title).
			PromptForSingleSelection()
	}

	window = app.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:             "main",
		Title:            version.Name(),
		Width:            1180,
		Height:           760,
		MinWidth:         900,
		MinHeight:        560,
		BackgroundColour: application.NewRGB(24, 25, 29),
		// No Windows title bar: the app draws its own, with the open projects
		// as tabs and the window's buttons (it drags the window too). On a
		// Mac the system draws its three buttons at the top left, over the
		// page, which keeps that corner clear for them (macChrome).
		Frameless: !macChrome,
		Mac:       application.MacWindow{TitleBar: application.MacTitleBarHidden},
		URL:       startURL(asleep.Load()),
		// Started by Windows at sign-in: stay in the tray.
		Hidden: slices.Contains(os.Args[1:], backgroundFlag),
		// Files dropped from Explorer on the Files tab (data-file-drop-target).
		EnableFileDrop: true,
	})
	window.OnWindowEvent(events.Common.WindowFilesDropped, func(e *application.WindowEvent) {
		svc.emit("files-dropped", droppedFiles(e.Context().DroppedFiles(), e.Context().DropTargetDetails()))
	})
	// Closing the window keeps R3V running in the tray (the team watches keep
	// watching); Quit is in the tray menu.
	window.RegisterHook(events.Common.WindowClosing, func(e *application.WindowEvent) {
		sleep()
		e.Cancel()
	})

	// Full screen, a Mac hides the window's buttons: the page closes the
	// room it keeps for them.
	for ev, on := range map[events.WindowEventType]bool{events.Common.WindowFullscreen: true, events.Common.WindowUnFullscreen: false} {
		window.OnWindowEvent(ev, func(*application.WindowEvent) { svc.emit("fullscreen", on) })
	}

	// Started from an r3v:// link: the page opens it once it's up (TakeLink).
	svc.handLinks(os.Args[1:])

	// From the tray (or minimised) the team watches look for new versions less often.
	svc.setHidden(slices.Contains(os.Args[1:], backgroundFlag))
	for ev, hidden := range map[events.WindowEventType]bool{
		events.Common.WindowHide: true, events.Common.WindowMinimise: true,
		events.Common.WindowShow: false, events.Common.WindowRestore: false,
	} {
		window.OnWindowEvent(ev, func(*application.WindowEvent) { svc.setHidden(hidden) })
	}

	menu := app.NewMenu()
	menu.Add("Open R3V").OnClick(func(*application.Context) { showWindow() })
	menu.Add("Save memory report").OnClick(func(*application.Context) {
		if err := svc.showMemoryReport(); err != nil {
			log.Printf("memory report: %v", err)
		}
	})
	menu.AddSeparator()
	menu.Add("Quit").OnClick(func(*application.Context) {
		svc.beforeQuit() // a downloaded update installs as R3V quits
		app.Quit()
	})

	// macOS: clicking the Dock icon shows the window again after it was closed.
	app.Event.OnApplicationEvent(events.Mac.ApplicationShouldHandleReopen, func(*application.ApplicationEvent) { showWindow() })

	tray := app.SystemTray.New()
	tray.SetIcon(trayIcon)
	tray.SetTooltip(version.Name())
	tray.SetMenu(menu)
	tray.OnClick(showWindow)

	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}

// blankURL is the page of a window in the tray: none.
const blankURL = "about:blank"

// startURL: started in the tray, the window has no page until it's shown.
func startURL(inTray bool) string {
	if inTray {
		return blankURL
	}
	return windowURL()
}

// macChrome: the window has the Mac's own buttons (close, minimise, zoom).
const macChrome = runtime.GOOS == "darwin"

// windowURL is the page the window opens: it is told when the Mac draws
// the window's buttons, so it draws none and leaves their corner clear.
func windowURL() string {
	if macChrome {
		return "/?chrome=mac"
	}
	return "/"
}

// FilesDrop is files dropped on a folder of a project (the drop target's
// data-root and data-dir); the page copies them in (CopyIntoProject).
type FilesDrop struct {
	Files []string `json:"files"`
	Root  string   `json:"root"`
	Dir   string   `json:"dir"`
}

func droppedFiles(files []string, target *application.DropTargetDetails) FilesDrop {
	out := FilesDrop{Files: files}
	if out.Files == nil {
		out.Files = []string{}
	}
	if target != nil {
		out.Root, out.Dir = target.Attributes["data-root"], target.Attributes["data-dir"]
	}
	return out
}

// instanceID makes a second launch open the running app's window; a build
// with extensions has its own, so it runs next to the public app. So does a
// run with its own settings folder (R3V_CONFIG_DIR: tests, the demo), which
// would otherwise hand itself over to the user's running app.
func instanceID() string {
	id := "com.nonlabhq.r3v"
	if version.Edition != "" {
		id += "." + strings.ToLower(strings.ReplaceAll(version.Edition, " ", "-"))
	}
	if os.Getenv("R3V_CONFIG_DIR") != "" {
		h := sha256.Sum256([]byte(teams.Dir()))
		id += "." + hex.EncodeToString(h[:6])
	}
	return id
}
