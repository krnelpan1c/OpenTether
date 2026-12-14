// Package tray provides a minimal native system tray / menu bar icon with
// pure-Go (CGO_ENABLED=0) implementations on Windows, Linux, and macOS.
// The menu exposes exactly two actions: "Manage Connection" and "Quit OpenTether".
package tray

import "context"

// State determines the tray icon appearance.
type State int

const (
	StateIdle State = iota
	StateConnecting
	StateConnected
	StateError
)

// Callbacks are invoked when the user interacts with the tray icon or menu.
type Callbacks struct {
	// OnManage is called when the user clicks "Manage Connection" or activates
	// the tray icon.
	OnManage func()
	// OnQuit is called when the user clicks "Quit OpenTether".
	OnQuit func()
}

// Tray represents the platform's native system tray icon.
type Tray struct {
	cb   Callbacks
	impl platformTray
}

// New creates a new Tray ready to be run on the main OS thread.
func New(cb Callbacks) *Tray {
	t := &Tray{cb: cb}
	t.impl = newPlatformTray(cb)
	return t
}

// SetState updates the tray icon and hover tooltip. Safe to call from any
// goroutine.
func (t *Tray) SetState(state State, tooltip string) {
	if tooltip == "" {
		tooltip = "OpenTether"
	}
	t.impl.setState(state, tooltip)
}

// Run blocks on the platform event loop until Quit is called or ctx ends.
// Callers must run this on the main OS goroutine (init/main) for macOS AppKit.
func (t *Tray) Run(ctx context.Context) error {
	return t.impl.run(ctx)
}

// Quit stops the tray event loop. Safe to call from any goroutine.
func (t *Tray) Quit() {
	t.impl.quit()
}

type platformTray interface {
	run(ctx context.Context) error
	setState(state State, tooltip string)
	quit()
}
