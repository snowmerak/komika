package main

import (
	"embed"
	"log"
	"os"
	"runtime"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

//go:embed all:frontend/dist
var assets embed.FS

//go:embed build/appicon.png
var appIconPNG []byte

func main() {
	allowSecondInstanceForeground()

	comicService, err := NewComicService()
	if err != nil {
		log.Fatal(err)
	}

	windowCtrl := &windowLifecycleController{}

	app := application.New(application.Options{
		Name:             "Komika",
		Description:      "Cross-platform manga viewer",
		Icon:             appIconPNG,
		FileAssociations: associatedFileExts,
		Services: []application.Service{
			application.NewService(comicService),
		},
		Assets: application.AssetOptions{
			Handler:    application.AssetFileServerFS(assets),
			Middleware: mediaMiddleware(comicService),
		},
		Mac: application.MacOptions{
			ApplicationShouldTerminateAfterLastWindowClosed: false,
		},
		Linux: application.LinuxOptions{
			DisableQuitOnLastWindowClosed: true,
			ProgramName:                   "komika",
		},
		Windows: application.WindowsOptions{
			DisableQuitOnLastWindowClosed: true,
		},
		SingleInstance: &application.SingleInstanceOptions{
			UniqueID: "com.komika.app",
			OnSecondInstanceLaunch: func(data application.SecondInstanceData) {
				if p := firstAssociatedPath(data.Args, data.WorkingDir); p != "" {
					requestOpenPath(p)
				}
				windowCtrl.Activate()
			},
		},
	})

	quitApp := func() {
		windowCtrl.BeginQuit()
		app.Quit()
	}

	app.Event.OnApplicationEvent(events.Common.ApplicationOpenedWithFile, func(e *application.ApplicationEvent) {
		requestOpenPath(e.Context().Filename())
		windowCtrl.Activate()
	})
	app.Event.OnApplicationEvent(events.Mac.ApplicationShouldHandleReopen, func(_ *application.ApplicationEvent) {
		windowCtrl.Activate()
	})

	win := app.Window.NewWithOptions(application.WebviewWindowOptions{
		Title:          "Komika",
		StartState:     application.WindowStateMaximised,
		MinWidth:       800,
		MinHeight:      600,
		EnableFileDrop: true,
		Mac: application.MacWindow{
			InvisibleTitleBarHeight: 50,
			Backdrop:                application.MacBackdropTranslucent,
			TitleBar:                application.MacTitleBarHiddenInset,
		},
		BackgroundColour: application.NewRGB(26, 29, 33),
		URL:              "/",
	})
	mainWindow = win
	windowCtrl.Attach(win, func() {
		raiseWindowPlatform(win)
	})
	win.RegisterHook(events.Common.WindowClosing, func(event *application.WindowEvent) {
		windowCtrl.HandleWindowClosing(event.Cancel)
	})

	trayMenu := app.NewMenu()
	trayMenu.Add("Show Komika").OnClick(func(_ *application.Context) {
		windowCtrl.Activate()
	})
	trayMenu.AddSeparator()
	trayMenu.Add("Quit Komika").OnClick(func(_ *application.Context) {
		quitApp()
	})

	tray := app.SystemTray.New()
	tray.SetTooltip("Komika")
	tray.SetIcon(buildTrayIconPNG(appIconPNG, 64))
	tray.SetMenu(trayMenu)
	if runtime.GOOS != "darwin" {
		tray.OnClick(func() {
			windowCtrl.Activate()
		})
		tray.OnDoubleClick(func() {
			windowCtrl.Activate()
		})
	}

	win.OnWindowEvent(events.Common.WindowFilesDropped, func(event *application.WindowEvent) {
		files := event.Context().DroppedFiles()
		details := event.Context().DropTargetDetails()
		application.Get().Event.Emit("files-dropped", map[string]any{
			"files":   files,
			"details": details,
		})
	})

	// Fallback for platforms where argv open does not emit ApplicationOpenedWithFile.
	if p := firstAssociatedPath(os.Args, ""); p != "" {
		requestOpenPath(p)
	}

	_, _ = comicService.resumePersistedBatchTranslation()

	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}
