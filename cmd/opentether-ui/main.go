// Command opentether-ui runs the lightweight desktop UI and native system tray
// for OpenTether. It stays unprivileged and spawns `opentether _worker` with
// OS elevation only when connecting the virtual network adapter.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/krnelpan1c/OpenTether/desktop/config"
	"github.com/krnelpan1c/OpenTether/desktop/tray"
	"github.com/krnelpan1c/OpenTether/desktop/ui"
	"github.com/krnelpan1c/OpenTether/desktop/window"
)

var version = "dev"

func main() {
	noWindow := flag.Bool("no-window", false, "start minimized to the system tray without opening the window")
	noTray := flag.Bool("no-tray", false, "run without a system tray icon (keep running until Ctrl+C)")
	showVer := flag.Bool("version", false, "print version and exit")
	flag.Parse()

	if *showVer {
		fmt.Println("opentether-ui", version)
		return
	}

	lockPath, _ := window.InstanceLockPath()
	if lockPath != "" && window.TryWakeExisting(lockPath) {
		return
	}

	cfgPath, err := config.DefaultPath()
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
	store, err := config.Open(cfgPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var srv *ui.Server
	var tr *tray.Tray
	var ctrl *ui.Controller

	openUI := func() {
		if srv != nil {
			_ = window.Open(srv.LaunchURL())
		}
	}
	quitApp := func() {
		if ctrl != nil {
			ctrl.Disconnect()
		}
		stop()
		if tr != nil {
			tr.Quit()
		}
	}

	ctrl = ui.NewController(ui.ControllerConfig{
		Store:   store,
		Version: version,
		OnTray: func(st ui.ConnState, tooltip string) {
			if tr == nil {
				return
			}
			tr.SetState(mapTrayState(st), tooltip)
		},
		OnOpen: openUI,
		OnQuit: quitApp,
	})

	srv, err = ui.NewServer(ctrl)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
	defer func() {
		sctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = srv.Close(sctx)
		cancel()
	}()

	if lockPath != "" {
		if cleanup, err := window.RegisterInstance(lockPath, srv.Addr(), srv.AuthToken()); err == nil {
			defer cleanup()
		}
	}

	if !*noWindow {
		go openUI()
	}

	if *noTray {
		fmt.Printf("OpenTether UI listening at %s\n", srv.LaunchURL())
		<-ctx.Done()
		ctrl.Disconnect()
		return
	}

	tr = tray.New(tray.Callbacks{
		OnManage: openUI,
		OnQuit:   quitApp,
	})
	tr.SetState(tray.StateIdle, "OpenTether — Disconnected")
	if err := tr.Run(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "tray error:", err)
	}
	ctrl.Disconnect()
}

func mapTrayState(st ui.ConnState) tray.State {
	switch st {
	case ui.StateConnected:
		return tray.StateConnected
	case ui.StateConnecting, ui.StateElevating:
		return tray.StateConnecting
	case ui.StateError:
		return tray.StateError
	default:
		return tray.StateIdle
	}
}
