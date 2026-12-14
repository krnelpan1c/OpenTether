//go:build darwin

package tray

import (
	"context"
	"fmt"
	"runtime"
	"structs"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

type nsSize struct {
	_      structs.HostLayout
	Width  float64
	Height float64
}

var (
	macTrayMu     sync.Mutex
	activeMacTray *macTray
)

type macTray struct {
	cb Callbacks

	mu         sync.Mutex
	state      State
	tooltip    string
	app        objc.ID
	statusItem objc.ID
	target     objc.ID
	stopped    bool
}

func newPlatformTray(cb Callbacks) platformTray {
	return &macTray{
		cb:      cb,
		state:   StateIdle,
		tooltip: "OpenTether",
	}
}

func (t *macTray) setState(state State, tooltip string) {
	t.mu.Lock()
	t.state = state
	t.tooltip = tooltip
	target := t.target
	t.mu.Unlock()
	if target != 0 {
		target.Send(
			objc.RegisterName("performSelectorOnMainThread:withObject:waitUntilDone:"),
			objc.RegisterName("refreshState:"),
			objc.ID(0),
			false,
		)
	}
}

func (t *macTray) quit() {
	t.mu.Lock()
	t.stopped = true
	target := t.target
	t.mu.Unlock()
	if target != 0 {
		target.Send(
			objc.RegisterName("performSelectorOnMainThread:withObject:waitUntilDone:"),
			objc.RegisterName("stopApp:"),
			objc.ID(0),
			false,
		)
	}
}

func (t *macTray) run(ctx context.Context) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	if _, err := purego.Dlopen("/System/Library/Frameworks/Foundation.framework/Foundation", purego.RTLD_NOW|purego.RTLD_GLOBAL); err != nil {
		return fmt.Errorf("load Foundation: %w", err)
	}
	if _, err := purego.Dlopen("/System/Library/Frameworks/AppKit.framework/AppKit", purego.RTLD_NOW|purego.RTLD_GLOBAL); err != nil {
		return fmt.Errorf("load AppKit: %w", err)
	}

	macTrayMu.Lock()
	activeMacTray = t
	macTrayMu.Unlock()
	defer func() {
		macTrayMu.Lock()
		if activeMacTray == t {
			activeMacTray = nil
		}
		macTrayMu.Unlock()
	}()

	pool := objc.ID(objc.GetClass("NSAutoreleasePool")).Send(objc.RegisterName("new"))
	defer pool.Send(objc.RegisterName("drain"))

	nsApp := objc.ID(objc.GetClass("NSApplication")).Send(objc.RegisterName("sharedApplication"))
	// NSApplicationActivationPolicyAccessory = 1 (menu bar app without Dock clutter).
	nsApp.Send(objc.RegisterName("setActivationPolicy:"), int64(1))

	targetCls := registerMacTrayTargetClass()
	target := objc.ID(targetCls).Send(objc.RegisterName("new"))

	statusBar := objc.ID(objc.GetClass("NSStatusBar")).Send(objc.RegisterName("systemStatusBar"))
	// NSVariableStatusItemLength = -1.0
	statusItem := objc.Send[objc.ID](statusBar, objc.RegisterName("statusItemWithLength:"), float64(-1.0))

	menu := objc.ID(objc.GetClass("NSMenu")).Send(objc.RegisterName("new"))
	addMenuItem(menu, "Manage Connection", "manage:", target)
	sep := objc.ID(objc.GetClass("NSMenuItem")).Send(objc.RegisterName("separatorItem"))
	menu.Send(objc.RegisterName("addItem:"), sep)
	addMenuItem(menu, "Quit OpenTether", "quit:", target)
	statusItem.Send(objc.RegisterName("setMenu:"), menu)

	t.mu.Lock()
	t.app = nsApp
	t.statusItem = statusItem
	t.target = target
	alreadyStopped := t.stopped
	t.mu.Unlock()

	if alreadyStopped {
		return nil
	}

	t.applyVisualsOnMainThread()

	stopCtx := context.AfterFunc(ctx, t.quit)
	defer stopCtx()

	nsApp.Send(objc.RegisterName("run"))
	return nil
}

func (t *macTray) applyVisualsOnMainThread() {
	t.mu.Lock()
	state, tooltip, item := t.state, t.tooltip, t.statusItem
	t.mu.Unlock()
	if item == 0 {
		return
	}
	btn := item.Send(objc.RegisterName("button"))
	if btn == 0 {
		return
	}
	pngData := renderIconPNG(state, true)
	if len(pngData) > 0 {
		data := objc.ID(objc.GetClass("NSData")).Send(
			objc.RegisterName("dataWithBytes:length:"),
			unsafe.Pointer(&pngData[0]),
			uint64(len(pngData)),
		)
		img := objc.ID(objc.GetClass("NSImage")).Send(objc.RegisterName("alloc")).
			Send(objc.RegisterName("initWithData:"), data)
		if img != 0 {
			objc.Send[objc.ID](img, objc.RegisterName("setSize:"), nsSize{Width: 18, Height: 18})
			img.Send(objc.RegisterName("setTemplate:"), true)
			btn.Send(objc.RegisterName("setImage:"), img)
		}
	}
	btn.Send(objc.RegisterName("setToolTip:"), nsString(tooltip))
}

var (
	macTargetOnce sync.Once
	macTargetCls  objc.Class
)

func registerMacTrayTargetClass() objc.Class {
	macTargetOnce.Do(func() {
		cls, err := objc.RegisterClass(
			"OpenTetherTrayTarget",
			objc.GetClass("NSObject"),
			nil,
			nil,
			[]objc.MethodDef{
				{
					Cmd: objc.RegisterName("manage:"),
					Fn: func(_ objc.ID, _ objc.SEL, _ objc.ID) {
						macTrayMu.Lock()
						tr := activeMacTray
						macTrayMu.Unlock()
						if tr != nil && tr.cb.OnManage != nil {
							go tr.cb.OnManage()
						}
					},
				},
				{
					Cmd: objc.RegisterName("quit:"),
					Fn: func(_ objc.ID, _ objc.SEL, _ objc.ID) {
						macTrayMu.Lock()
						tr := activeMacTray
						macTrayMu.Unlock()
						if tr != nil && tr.cb.OnQuit != nil {
							go tr.cb.OnQuit()
						}
					},
				},
				{
					Cmd: objc.RegisterName("refreshState:"),
					Fn: func(_ objc.ID, _ objc.SEL, _ objc.ID) {
						macTrayMu.Lock()
						tr := activeMacTray
						macTrayMu.Unlock()
						if tr != nil {
							tr.applyVisualsOnMainThread()
						}
					},
				},
				{
					Cmd: objc.RegisterName("stopApp:"),
					Fn: func(_ objc.ID, _ objc.SEL, _ objc.ID) {
						macTrayMu.Lock()
						tr := activeMacTray
						macTrayMu.Unlock()
						if tr != nil && tr.app != 0 {
							tr.app.Send(objc.RegisterName("terminate:"), objc.ID(0))
						}
					},
				},
			},
		)
		if err == nil {
			macTargetCls = cls
		} else {
			macTargetCls = objc.GetClass("OpenTetherTrayTarget")
		}
	})
	return macTargetCls
}

func addMenuItem(menu objc.ID, title, action string, target objc.ID) {
	item := objc.ID(objc.GetClass("NSMenuItem")).Send(objc.RegisterName("alloc")).Send(
		objc.RegisterName("initWithTitle:action:keyEquivalent:"),
		nsString(title),
		objc.RegisterName(action),
		nsString(""),
	)
	item.Send(objc.RegisterName("setTarget:"), target)
	menu.Send(objc.RegisterName("addItem:"), item)
}

func nsString(s string) objc.ID {
	return objc.ID(objc.GetClass("NSString")).Send(objc.RegisterName("stringWithUTF8String:"), s)
}
