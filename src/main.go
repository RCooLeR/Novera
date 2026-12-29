// Novera — a local-first AI workbench (Wails v3 + React/TS).
//
// main wires the Go services to the webview window. Business logic lives in the
// internal/* packages; the structs registered here are the surface the frontend
// calls through generated TypeScript bindings.
package main

import (
	"embed"
	"errors"
	"fmt"
	"log"
	"os"
	"slices"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	"novera/internal/agent"
	"novera/internal/artifacts"
	"novera/internal/bigfile"
	"novera/internal/bigfile/document"
	"novera/internal/db"
	"novera/internal/gitsvc"
	"novera/internal/jobs"
	"novera/internal/llm"
	"novera/internal/secret"
	"novera/internal/settings"
	"novera/internal/terminal"
	"novera/internal/watcher"
	"novera/internal/workspace"
)

// Wails embeds everything under frontend/dist into the binary, so the shipped
// app is a single self-contained executable (no external web assets).
//
//go:embed all:frontend/dist
var assets embed.FS

// watcherSelfWriteNotifier adapts the watcher's package-only producer function
// to Workspace's internal notification interface. This adapter is not a Wails
// service, so Suppress cannot leak into the renderer bridge.
type watcherSelfWriteNotifier struct{ service *watcher.Service }

func (n watcherSelfWriteNotifier) Suppress(abs string) { watcher.Suppress(n.service, abs) }
func (n watcherSelfWriteNotifier) FinishWrite(abs, revision string) {
	watcher.FinishWrite(n.service, abs, revision)
}
func (n watcherSelfWriteNotifier) ReleaseWatches(abs string) func() {
	return watcher.ReleaseWatches(n.service, abs)
}

func main() {
	defer func() {
		if recover() != nil {
			reportHostFailure("panic")
			os.Exit(1)
		}
	}()
	if err := run(); err != nil {
		// Log and exit non-zero without an abrupt log.Fatal mid-stack, so any
		// deferred cleanup in run() can complete.
		reportHostFailure(hostFailureKind(err))
		os.Exit(1)
	}
}

func run() error {
	ws := workspace.New()
	secrets := secret.New()
	set := settings.New(secrets)
	settings.WireIndexCache(set, document.SetPersistentIndexCache)
	git := gitsvc.New(ws)
	dbsvc := db.New(secrets)
	jobsvc := jobs.New()
	artsvc := artifacts.New(ws)
	shell := &Shell{}
	files := bigfile.NewFileService()
	term := terminal.New(ws)
	// Wire the watcher so the workspace's own atomic saves aren't reported back
	// to the UI as external changes.
	fsWatcher := watcher.New(ws)
	workspace.WireSelfWriteNotifier(ws, watcherSelfWriteNotifier{service: fsWatcher})
	// Let long data-tool ops surface as tracked jobs and register their outputs
	// as artifacts (with lineage back to the source file).
	workspace.WireJobsAndArtifacts(ws, jobsvc, artsvc)

	// mainWindow is assigned just below; the single-instance callback closes over
	// it to focus the already-running window when a second launch is attempted.
	var mainWindow *application.WebviewWindow

	app := application.New(application.Options{
		Name:        "Novera",
		Description: "Local-first AI workbench",
		ErrorHandler: func(err error) {
			var fatal *application.FatalError
			if errors.As(err, &fatal) {
				// Wails forwards unhandled event-loop panics here before exiting.
				reportHostFailure(hostFailureKind(err))
				return
			}
			log.Print("Novera encountered a desktop runtime error")
		},
		Windows: application.WindowsOptions{
			WndProcInterceptor: func(_ uintptr, message uint32, _, _ uintptr) (uintptr, bool) {
				return shell.queryEndSession(message, func() bool {
					return workspace.HasRecoveryDrafts(ws) || len(bigfile.UnsavedEditPaths(files)) > 0
				})
			},
		},
		ShouldQuit: func() bool {
			authorized, request := shell.requestNativeClose()
			if request != nil && mainWindow != nil {
				mainWindow.EmitEvent("app:close-requested", request)
			}
			return authorized
		},
		// Only one Novera may run at a time — a second launch refocuses the first
		// instead of opening a duplicate window with its own service state.
		SingleInstance: &application.SingleInstanceOptions{
			UniqueID: "com.novera.workbench",
			OnSecondInstanceLaunch: func(application.SecondInstanceData) {
				if mainWindow != nil {
					mainWindow.UnMinimise()
					mainWindow.Show()
					mainWindow.Focus()
				}
			},
		},
		Services: []application.Service{
			application.NewService(ws),
			application.NewService(workspace.NewDraftRecovery(ws)),
			application.NewService(files),
			application.NewService(git),
			application.NewService(term),
			application.NewService(fsWatcher),
			application.NewService(llm.New(set, secrets)),
			application.NewService(agent.New(set, secrets, ws, git, dbsvc, jobsvc, artsvc)),
			application.NewService(dbsvc),
			application.NewService(jobsvc),
			application.NewService(artsvc),
			application.NewService(set),
			application.NewService(&SecretService{settings: set}),
			application.NewService(shell),
		},
		Assets: application.AssetOptions{
			Handler: application.AssetFileServerFS(assets),
		},
		// On Windows (the primary target) and Linux the app already terminates
		// when its last window closes; this makes macOS match that close-to-quit
		// behavior so the lifecycle is consistent across platforms.
		Mac: application.MacOptions{
			ApplicationShouldTerminateAfterLastWindowClosed: true,
		},
	})
	terminal.RegisterRendererAttachment(app, term)

	// Wails sets the native frame theme at window creation. Pass only the
	// validated preference to the first page so it needn't wait for the bridge.
	preference := set.Load().Theme
	frame := application.SystemDefault
	switch preference {
	case "dark":
		frame = application.Dark
	case "light":
		frame = application.Light
	}
	background := application.NewRGB(243, 245, 248)
	if frame == application.Dark || (frame == application.SystemDefault && app.Env.IsDarkMode()) {
		background = application.NewRGB(12, 16, 22)
	}

	win := app.Window.NewWithOptions(application.WebviewWindowOptions{ //nolint:staticcheck // assigned to mainWindow below
		Name:             "main",
		Title:            "Novera",
		Width:            1280,
		Height:           820,
		MinWidth:         900,
		MinHeight:        600,
		BackgroundColour: background,
		DevToolsEnabled:  devToolsEnabled,
		URL:              "/?theme=" + preference,
		Windows:          application.WindowsWindow{Theme: frame},
	})
	mainWindow = win
	registerWorkspaceTrust(app, win, ws)
	app.Event.On("app:frame-theme", func(event *application.CustomEvent) {
		if event == nil || event.Sender != "main" {
			return
		}
		dark, ok := frameTheme(event.Data)
		if !ok {
			return
		}
		application.InvokeAsync(func() {
			if handle := win.NativeWindow(); handle != nil {
				setNativeFrameTheme(uintptr(handle), dark)
			}
		})
	})
	shell.nativeClose.showRecovery = func(nonce string) {
		dialog := app.Dialog.Question().AttachToWindow(win).
			SetTitle("Novera is not responding").
			SetMessage("Novera could not check for unsaved work. Quitting may lose edits and stop running tasks. Quit anyway?")
		// The Windows MessageBox fallback uses these captions for Yes/No.
		dialog.AddButton("No").SetAsDefault().SetAsCancel().OnClick(func() {
			shell.nativeClose.finishRecovery(nonce, false)
		})
		dialog.AddButton("Yes").OnClick(func() {
			if shell.nativeClose.finishRecovery(nonce, true) {
				app.Quit()
			}
		})
		dialog.Show()
	}

	// Renderer decisions arrive as window-scoped events, so only the main
	// renderer can answer its nonce. A current dirty answer stays closed; a
	// matching clean answer briefly authorizes this immediate Quit replay.
	app.Event.On("app:close-decision", func(event *application.CustomEvent) {
		if event == nil || event.Sender != "main" {
			return
		}
		nonce, hasUnsavedResources, ok := parseNativeCloseDecision(event.Data)
		if !ok {
			return
		}
		// A reloaded renderer may have no tabs for edits still held by Go.
		// A clean renderer response alone must never discard those sessions.
		if !hasUnsavedResources {
			staged := bigfile.UnsavedEditPaths(files)
			if len(staged) > 0 && shell.nativeClose.holdForStagedReview(nonce) {
				showStagedReview(app, win, shell, files, nonce, staged)
				return
			}
		}
		switch shell.resolveNativeClose(nonce, hasUnsavedResources) {
		case nativeCloseAuthorized:
			app.Quit()
		case nativeCloseBlocked:
			win.EmitEvent("app:close-blocked")
		}
	})

	// Native title-bar/window-manager close requests do not reliably honour a
	// WebView beforeunload handler on every platform. Always cancel the first
	// native request and ask the renderer to inspect its live store. This cannot
	// be bypassed by a delayed SetUnsavedResources call. An unresponsive
	// renderer needs a separate native decision.
	win.RegisterHook(events.Common.WindowClosing, func(event *application.WindowEvent) {
		authorized, request := shell.requestNativeClose()
		if authorized {
			return
		}
		event.Cancel()
		if request != nil {
			win.EmitEvent("app:close-requested", request)
		}
	})

	// app.Run blocks until the app quits; returning the error lets main log it
	// and exit non-zero without an abrupt log.Fatal.
	return app.Run()
}

func showStagedReview(app *application.App, win *application.WebviewWindow, shell *Shell, files *bigfile.FileService, nonce string, staged []string) {
	gate := &shell.nativeClose
	timer := time.AfterFunc(2*time.Minute, func() { gate.finishRecovery(nonce, false) })
	dialog := app.Dialog.Question().AttachToWindow(win).
		SetTitle("Unsaved large-file edits").
		SetMessage(stagedReviewMessage(staged))
	dialog.AddButton("No").SetAsDefault().SetAsCancel().OnClick(func() {
		timer.Stop()
		gate.finishRecovery(nonce, false)
	})
	dialog.AddButton("Yes").OnClick(func() {
		timer.Stop()
		unchanged := slices.Equal(staged, bigfile.UnsavedEditPaths(files))
		if gate.finishRecovery(nonce, unchanged) {
			app.Quit()
		}
	})
	dialog.Show()
}

// Only a native button callback can grant workspace trust.
func registerWorkspaceTrust(app *application.App, win *application.WebviewWindow, ws *workspace.Service) {
	var review workspaceTrustReview
	app.Event.On("app:request-workspace-trust", func(event *application.CustomEvent) {
		if event == nil || event.Sender != "main" {
			return
		}
		request, ok := parseTrustRequest(event.Data)
		if !ok {
			return
		}
		finish := review.begin(ws, request, func(result trustResult) {
			win.EmitEvent("app:workspace-trust-result", result)
		})
		if finish == nil {
			return
		}
		// A dismissed system dialog may not invoke a button callback.
		timer := time.AfterFunc(2*time.Minute, func() { finish(false) })
		dialog := app.Dialog.Question().AttachToWindow(win).
			SetTitle("Trust this folder?").
			SetMessage(fmt.Sprintf("Trust this folder until you close or reopen it?\n\n%s\n\nGit and the terminal can run programs. Agent can read project files and send content to your model provider. Only continue if you trust the source of this folder.", request.Root))
		dialog.AddButton("No").SetAsDefault().SetAsCancel().OnClick(func() {
			timer.Stop()
			finish(false)
		})
		dialog.AddButton("Yes").OnClick(func() {
			timer.Stop()
			finish(true)
		})
		dialog.Show()
	})
}
