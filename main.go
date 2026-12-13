package main

import (
	"embed"
	iofs "io/fs"
	"log"

	"compile-sidecar/internal/fs"
	"compile-sidecar/internal/wailsapp"
	"github.com/wailsapp/wails/v3/pkg/application"
)

//go:embed all:dist-wails
var assets embed.FS

func main() {
	distFS, err := iofs.Sub(assets, "dist-wails")
	if err != nil {
		log.Fatalf("failed to open embedded dist-wails assets: %v", err)
	}

	fsHandler, err := fs.NewHandler("")
	if err != nil {
		log.Fatalf("failed to initialize fs handler: %v", err)
	}

	var app *application.App
	var mainWindow *application.WebviewWindow

	fsSvc := wailsapp.NewFSService(fsHandler, func() *application.App { return app })
	sandboxSvc := wailsapp.NewSandboxService(fsHandler)
	winSvc := wailsapp.NewWindowService(
		func() *application.App { return app },
		func() *application.WebviewWindow { return mainWindow },
	)

	app = application.New(application.Options{
		Name:        "comπle Editor",
		Description: "A hardened AI-powered code editor",
		Services: []application.Service{
			application.NewService(fsSvc),
			application.NewService(sandboxSvc),
			application.NewService(winSvc),
		},
		Assets: application.AssetOptions{
			Handler: application.AssetFileServerFS(distFS),
		},
	})

	mainWindow = app.Window.NewWithOptions(application.WebviewWindowOptions{
		Title:            "comπle Editor",
		Width:            1400,
		Height:           900,
		MinWidth:         900,
		MinHeight:        600,
		Frameless:        true, // [M4 ADDED] hides the native OS titlebar so only your custom header shows
		BackgroundColour: application.NewRGB(17, 17, 17),
		URL:              "/",
	})

	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}
