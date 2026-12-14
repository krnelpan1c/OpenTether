//go:build windows

package tray

import (
	"context"
	"runtime"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32                      = windows.NewLazySystemDLL("user32.dll")
	shell32                     = windows.NewLazySystemDLL("shell32.dll")
	kernel32                    = windows.NewLazySystemDLL("kernel32.dll")
	procRegisterClassExW        = user32.NewProc("RegisterClassExW")
	procCreateWindowExW         = user32.NewProc("CreateWindowExW")
	procDestroyWindow           = user32.NewProc("DestroyWindow")
	procDefWindowProcW          = user32.NewProc("DefWindowProcW")
	procGetMessageW             = user32.NewProc("GetMessageW")
	procTranslateMessage        = user32.NewProc("TranslateMessage")
	procDispatchMessageW        = user32.NewProc("DispatchMessageW")
	procPostMessageW            = user32.NewProc("PostMessageW")
	procPostQuitMessage         = user32.NewProc("PostQuitMessage")
	procRegisterWindowMessageW  = user32.NewProc("RegisterWindowMessageW")
	procCreatePopupMenu         = user32.NewProc("CreatePopupMenu")
	procAppendMenuW             = user32.NewProc("AppendMenuW")
	procDestroyMenu             = user32.NewProc("DestroyMenu")
	procSetMenuDefaultItem      = user32.NewProc("SetMenuDefaultItem")
	procTrackPopupMenu          = user32.NewProc("TrackPopupMenu")
	procGetCursorPos            = user32.NewProc("GetCursorPos")
	procSetForegroundWindow     = user32.NewProc("SetForegroundWindow")
	procCreateIconFromResEx     = user32.NewProc("CreateIconFromResourceEx")
	procDestroyIcon             = user32.NewProc("DestroyIcon")
	procShellNotifyIconW        = shell32.NewProc("Shell_NotifyIconW")
	procGetModuleHandleW        = kernel32.NewProc("GetModuleHandleW")
)

const (
	wmDestroy       = 0x0002
	wmCommand       = 0x0111
	wmNull          = 0x0000
	wmLButtonUp     = 0x0202
	wmLButtonDblClk = 0x0203
	wmRButtonUp     = 0x0205
	wmContextMenu   = 0x007B
	wmApp           = 0x8000
	wmTrayCallback  = wmApp + 1
	wmTrayUpdate    = wmApp + 2
	wmTrayQuit      = wmApp + 3

	nimAdd    = 0x00000000
	nimModify = 0x00000001
	nimDelete = 0x00000002

	nifMessage = 0x00000001
	nifIcon    = 0x00000002
	nifTip     = 0x00000004

	mfString    = 0x00000000
	mfSeparator = 0x00000800

	tpmRightButton = 0x0002
	tpmBottomAlign = 0x0020
	tpmReturnCmd   = 0x0100

	menuIDManage = 1001
	menuIDQuit   = 1002
)

type wndClassExW struct {
	cbSize        uint32
	style         uint32
	lpfnWndProc   uintptr
	cbClsExtra    int32
	cbWndExtra    int32
	hInstance     uintptr
	hIcon         uintptr
	hCursor       uintptr
	hbrBackground uintptr
	lpszMenuName  *uint16
	lpszClassName *uint16
	hIconSm       uintptr
}

type point struct{ x, y int32 }

type msg struct {
	hwnd    uintptr
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      point
}

type notifyIconDataW struct {
	cbSize           uint32
	hWnd             uintptr
	uID              uint32
	uFlags           uint32
	uCallbackMessage uint32
	hIcon            uintptr
	szTip            [128]uint16
	dwState          uint32
	dwStateMask      uint32
	szInfo           [256]uint16
	uVersion         uint32
	szInfoTitle      [64]uint16
	dwInfoFlags      uint32
	guidItem         windows.GUID
	hBalloonIcon     uintptr
}

var (
	winTraysMu sync.Mutex
	winTrays   = map[uintptr]*winTray{}
)

type winTray struct {
	cb Callbacks

	mu      sync.Mutex
	hwnd    uintptr
	state   State
	tooltip string
	stopped bool

	taskbarCreated uint32
	icons          map[State]uintptr
	added          bool
}

func newPlatformTray(cb Callbacks) platformTray {
	return &winTray{
		cb:      cb,
		state:   StateIdle,
		tooltip: "OpenTether",
		icons:   map[State]uintptr{},
	}
}

func (t *winTray) setState(state State, tooltip string) {
	t.mu.Lock()
	t.state = state
	t.tooltip = tooltip
	hwnd := t.hwnd
	t.mu.Unlock()
	if hwnd != 0 {
		_, _, _ = procPostMessageW.Call(hwnd, wmTrayUpdate, 0, 0)
	}
}

func (t *winTray) quit() {
	t.mu.Lock()
	t.stopped = true
	hwnd := t.hwnd
	t.mu.Unlock()
	if hwnd != 0 {
		_, _, _ = procPostMessageW.Call(hwnd, wmTrayQuit, 0, 0)
	}
}

func (t *winTray) run(ctx context.Context) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	hInst, _, _ := procGetModuleHandleW.Call(0)
	className, _ := windows.UTF16PtrFromString("OpenTetherTrayWindowClass")
	tbMsg, _ := windows.UTF16PtrFromString("TaskbarCreated")
	r, _, _ := procRegisterWindowMessageW.Call(uintptr(unsafe.Pointer(tbMsg)))
	t.taskbarCreated = uint32(r)

	wc := wndClassExW{
		cbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		lpfnWndProc:   syscall.NewCallback(winTrayWndProc),
		hInstance:     hInst,
		lpszClassName: className,
	}
	_, _, _ = procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))

	hwnd, _, err := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(className)),
		0, 0, 0, 0, 0, 0, 0, hInst, 0,
	)
	if hwnd == 0 {
		return err
	}

	winTraysMu.Lock()
	winTrays[hwnd] = t
	winTraysMu.Unlock()

	t.mu.Lock()
	t.hwnd = hwnd
	alreadyStopped := t.stopped
	t.mu.Unlock()

	defer func() {
		t.removeIcon()
		for _, h := range t.icons {
			if h != 0 {
				_, _, _ = procDestroyIcon.Call(h)
			}
		}
		winTraysMu.Lock()
		delete(winTrays, hwnd)
		winTraysMu.Unlock()
		t.mu.Lock()
		t.hwnd = 0
		t.mu.Unlock()
		_, _, _ = procDestroyWindow.Call(hwnd)
	}()

	if alreadyStopped {
		return nil
	}

	for _, st := range []State{StateIdle, StateConnecting, StateConnected, StateError} {
		t.icons[st] = createIconFromPNG(renderIconPNG(st, false))
	}
	t.addOrModifyIcon(nimAdd)

	stopCtx := context.AfterFunc(ctx, t.quit)
	defer stopCtx()

	var m msg
	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(ret) <= 0 {
			return nil
		}
		_, _, _ = procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		_, _, _ = procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
}

func (t *winTray) addOrModifyIcon(op uint32) {
	t.mu.Lock()
	state, tip, hwnd := t.state, t.tooltip, t.hwnd
	t.mu.Unlock()
	if hwnd == 0 {
		return
	}
	var nid notifyIconDataW
	nid.cbSize = uint32(unsafe.Sizeof(nid))
	nid.hWnd = hwnd
	nid.uID = 1
	nid.uFlags = nifMessage | nifIcon | nifTip
	nid.uCallbackMessage = wmTrayCallback
	nid.hIcon = t.icons[state]
	copyUTF16(nid.szTip[:], tip)
	r, _, _ := procShellNotifyIconW.Call(uintptr(op), uintptr(unsafe.Pointer(&nid)))
	if r != 0 && op == nimAdd {
		t.added = true
	}
}

func (t *winTray) removeIcon() {
	if !t.added || t.hwnd == 0 {
		return
	}
	var nid notifyIconDataW
	nid.cbSize = uint32(unsafe.Sizeof(nid))
	nid.hWnd = t.hwnd
	nid.uID = 1
	_, _, _ = procShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&nid)))
	t.added = false
}

func (t *winTray) showMenu() {
	menu, _, _ := procCreatePopupMenu.Call()
	if menu == 0 {
		return
	}
	defer procDestroyMenu.Call(menu)

	manageLbl, _ := windows.UTF16PtrFromString("Manage Connection")
	quitLbl, _ := windows.UTF16PtrFromString("Quit OpenTether")
	_, _, _ = procAppendMenuW.Call(menu, mfString, menuIDManage, uintptr(unsafe.Pointer(manageLbl)))
	_, _, _ = procAppendMenuW.Call(menu, mfSeparator, 0, 0)
	_, _, _ = procAppendMenuW.Call(menu, mfString, menuIDQuit, uintptr(unsafe.Pointer(quitLbl)))
	_, _, _ = procSetMenuDefaultItem.Call(menu, menuIDManage, 0)

	var pt point
	_, _, _ = procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	_, _, _ = procSetForegroundWindow.Call(t.hwnd)
	cmd, _, _ := procTrackPopupMenu.Call(
		menu,
		tpmRightButton|tpmBottomAlign|tpmReturnCmd,
		uintptr(pt.x), uintptr(pt.y),
		0, t.hwnd, 0,
	)
	_, _, _ = procPostMessageW.Call(t.hwnd, wmNull, 0, 0)

	switch cmd {
	case menuIDManage:
		if t.cb.OnManage != nil {
			go t.cb.OnManage()
		}
	case menuIDQuit:
		if t.cb.OnQuit != nil {
			go t.cb.OnQuit()
		}
	}
}

func winTrayWndProc(hwnd uintptr, message uint32, wParam, lParam uintptr) uintptr {
	winTraysMu.Lock()
	t := winTrays[hwnd]
	winTraysMu.Unlock()

	if t != nil {
		if t.taskbarCreated != 0 && message == t.taskbarCreated {
			t.addOrModifyIcon(nimAdd)
			return 0
		}
		switch message {
		case wmTrayCallback:
			switch uint32(lParam & 0xFFFF) {
			case wmLButtonUp, wmLButtonDblClk:
				if t.cb.OnManage != nil {
					go t.cb.OnManage()
				}
			case wmRButtonUp, wmContextMenu:
				t.showMenu()
			}
			return 0
		case wmTrayUpdate:
			if t.added {
				t.addOrModifyIcon(nimModify)
			} else {
				t.addOrModifyIcon(nimAdd)
			}
			return 0
		case wmTrayQuit:
			_, _, _ = procPostQuitMessage.Call(0)
			return 0
		case wmDestroy:
			_, _, _ = procPostQuitMessage.Call(0)
			return 0
		case wmCommand:
			return 0
		}
	}
	ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(message), wParam, lParam)
	return ret
}

func createIconFromPNG(data []byte) uintptr {
	if len(data) == 0 {
		return 0
	}
	h, _, _ := procCreateIconFromResEx.Call(
		uintptr(unsafe.Pointer(&data[0])),
		uintptr(len(data)),
		1,          // fIcon = TRUE
		0x00030000, // dwVer
		0, 0, 0,
	)
	return h
}

func copyUTF16(dst []uint16, s string) {
	u, err := windows.UTF16FromString(s)
	if err != nil {
		return
	}
	if len(u) > len(dst) {
		u = append(u[:len(dst)-1], 0)
	}
	copy(dst, u)
}
