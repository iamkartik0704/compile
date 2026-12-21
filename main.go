package main

import (
	"embed"
	iofs "io/fs"
	"log"
	"net/url"

	"compile-sidecar/internal/dist"
	"compile-sidecar/internal/fs"
	"compile-sidecar/internal/keyring"
	"compile-sidecar/internal/wailsapp"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

//go:embed all:dist-wails
var assets embed.FS

func main() {
	dist.RegisterProtocolHandler()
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

	keyringStore, err := keyring.NewStore()
	if err != nil {
		log.Fatalf("failed to initialize keyring store: %v", err)
	}
	keyringSvc := wailsapp.NewKeyringService(keyringStore)

	fsSvc := wailsapp.NewFSService(fsHandler, func() *application.App { return app })
	sandboxSvc := wailsapp.NewSandboxService(fsHandler)
	aiSvc := wailsapp.NewAIService(keyringStore, func() *application.App { return app }, fsHandler.WorkspaceDir)
	ciReplaySvc := wailsapp.NewCIReplayService(fsHandler.WorkspaceDir, func() *application.App { return app })
	// lspSvc := wailsapp.NewLSPService(func() *application.App { return app })
	lspSvc := wailsapp.NewLSPService(keyringStore.ConfigDir(), func() *application.App { return app })
	toolsSvc := wailsapp.NewToolsService(keyringStore.ConfigDir(), func() *application.App { return app })
	winSvc := wailsapp.NewWindowService(
		func() *application.App { return app },
		func() *application.WebviewWindow { return mainWindow },
	)
	watcherSvc := wailsapp.NewWatcherService(func() *application.App { return app })
	gitSvc := wailsapp.NewGitService(fsHandler)
	ptySvc := wailsapp.NewPTYService(fsHandler, func() *application.App { return app })
	distSvc := wailsapp.NewDistributionService(keyringStore.ConfigDir(), func() *application.App { return app })
	dapSvc := wailsapp.NewDAPService(keyringStore.ConfigDir(), func() *application.App { return app })

	forwardAuthCallback := func(rawURL string) bool {
		u, err := url.Parse(rawURL)
		if err != nil || u.Scheme != "comiple" || u.Host != "auth-callback" ||
			u.User != nil || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
			return false
		}
		if codes := u.Query()["code"]; len(codes) != 1 || codes[0] == "" {
			return false
		}
		app.Event.Emit("auth-callback", rawURL)
		return true
	}

	app = application.New(application.Options{
		// Name:        "comπle Editor",
		Name:        "com\u03c0le Editor",
		Description: "A hardened AI-powered code editor",
		Services: []application.Service{
			application.NewService(fsSvc),
			application.NewService(sandboxSvc),
			application.NewService(winSvc),
			application.NewService(watcherSvc),
			application.NewService(gitSvc),
			application.NewService(distSvc),
			application.NewService(ptySvc),
			application.NewService(dapSvc),
			application.NewService(aiSvc),
			application.NewService(ciReplaySvc),
			application.NewService(lspSvc),
			application.NewService(toolsSvc),
			application.NewService(keyringSvc),
		},
		Assets: application.AssetOptions{
			Handler: application.AssetFileServerFS(distFS),
		},
		SingleInstance: &application.SingleInstanceOptions{
			UniqueID: "com.compile.editor",
			OnSecondInstanceLaunch: func(data application.SecondInstanceData) {
				if mainWindow != nil {
					mainWindow.UnMinimise()
					mainWindow.Focus()
				}
				for _, arg := range data.Args {
					if app != nil && forwardAuthCallback(arg) {
						break
					}
				}
			},
		},
	})

	app.Event.OnApplicationEvent(events.Common.ApplicationLaunchedWithUrl, func(event *application.ApplicationEvent) {
		forwardAuthCallback(event.Context().URL())
	})

	mainWindow = app.Window.NewWithOptions(application.WebviewWindowOptions{
		Title:            "com\u03c0le Editor",
		Width:            1180,
		Height:           720,
		MinWidth:         800,
		MinHeight:        540,
		Frameless:        true,
		BackgroundColour: application.NewRGB(17, 17, 17),
		URL:              "/",
	})
	mainWindow.Center()
	mainWindow.Maximise()

	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}
