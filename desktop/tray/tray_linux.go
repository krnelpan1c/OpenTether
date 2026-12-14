//go:build linux

package tray

import (
	"context"
	"fmt"
	"os"
	"sync"

	"github.com/godbus/dbus/v5"
	"github.com/godbus/dbus/v5/introspect"
	"github.com/godbus/dbus/v5/prop"
)

const (
	sniPath      = dbus.ObjectPath("/StatusNotifierItem")
	menuPath     = dbus.ObjectPath("/MenuBar")
	sniIface     = "org.kde.StatusNotifierItem"
	menuIface    = "com.canonical.dbusmenu"
	watcherDest  = "org.kde.StatusNotifierWatcher"
	watcherPath  = dbus.ObjectPath("/StatusNotifierWatcher")
	watcherIface = "org.kde.StatusNotifierWatcher"
)

type sniPixmap struct {
	Width  int32
	Height int32
	Pixels []byte
}

type sniTooltip struct {
	IconName    string
	IconPixmap  []sniPixmap
	Title       string
	Description string
}

type dbusMenuItem struct {
	ID       int32
	Props    map[string]dbus.Variant
	Children []dbus.Variant
}

type linuxTray struct {
	cb Callbacks

	mu      sync.Mutex
	conn    *dbus.Conn
	props   *prop.Properties
	state   State
	tooltip string
	quitCh  chan struct{}
	once    sync.Once
}

func newPlatformTray(cb Callbacks) platformTray {
	return &linuxTray{
		cb:      cb,
		state:   StateIdle,
		tooltip: "OpenTether",
		quitCh:  make(chan struct{}),
	}
}

func (t *linuxTray) quit() {
	t.once.Do(func() { close(t.quitCh) })
}

func (t *linuxTray) setState(state State, tooltip string) {
	t.mu.Lock()
	t.state = state
	t.tooltip = tooltip
	conn := t.conn
	p := t.props
	t.mu.Unlock()

	if conn == nil || p == nil {
		return
	}
	w, h, px := renderIconARGB32(state)
	p.SetMust(sniIface, "IconPixmap", []sniPixmap{{Width: w, Height: h, Pixels: px}})
	p.SetMust(sniIface, "ToolTip", sniTooltip{Title: "OpenTether", Description: tooltip})
	_ = conn.Emit(sniPath, sniIface+".NewIcon")
	_ = conn.Emit(sniPath, sniIface+".NewToolTip")
}

func (t *linuxTray) run(ctx context.Context) error {
	conn, err := dbus.SessionBus()
	if err != nil {
		// Headless or no D-Bus session: keep running cleanly until quit.
		return t.waitUntilStop(ctx)
	}
	defer conn.Close()

	busName := fmt.Sprintf("org.kde.StatusNotifierItem-%d-1", os.Getpid())
	if _, err := conn.RequestName(busName, dbus.NameFlagDoNotQueue); err != nil {
		return t.waitUntilStop(ctx)
	}

	item := &sniObject{t: t}
	menu := &dbusMenuObject{t: t}

	if err := conn.Export(item, sniPath, sniIface); err != nil {
		return t.waitUntilStop(ctx)
	}
	if err := conn.Export(menu, menuPath, menuIface); err != nil {
		return t.waitUntilStop(ctx)
	}

	w, h, px := renderIconARGB32(t.state)
	propsSpec := prop.Map{
		sniIface: {
			"Category":   {Value: "ApplicationStatus"},
			"Id":         {Value: "opentether"},
			"Title":      {Value: "OpenTether"},
			"Status":     {Value: "Active"},
			"IconName":   {Value: ""},
			"IconPixmap": {Value: []sniPixmap{{Width: w, Height: h, Pixels: px}}},
			"ToolTip":    {Value: sniTooltip{Title: "OpenTether", Description: t.tooltip}},
			"Menu":       {Value: menuPath},
			"ItemIsMenu": {Value: false},
		},
	}
	p, err := prop.Export(conn, sniPath, propsSpec)
	if err != nil {
		return t.waitUntilStop(ctx)
	}
	_, _ = prop.Export(conn, menuPath, prop.Map{
		menuIface: {
			"Version":       {Value: uint32(3)},
			"TextDirection": {Value: "ltr"},
			"Status":        {Value: "normal"},
		},
	})

	_ = conn.Export(introspect.NewIntrospectable(&introspect.Node{
		Name: string(sniPath),
		Interfaces: []introspect.Interface{
			introspect.IntrospectData,
			prop.IntrospectData,
			{Name: sniIface, Methods: introspect.Methods(item)},
		},
	}), sniPath, "org.freedesktop.DBus.Introspectable")
	_ = conn.Export(introspect.NewIntrospectable(&introspect.Node{
		Name: string(menuPath),
		Interfaces: []introspect.Interface{
			introspect.IntrospectData,
			prop.IntrospectData,
			{Name: menuIface, Methods: introspect.Methods(menu)},
		},
	}), menuPath, "org.freedesktop.DBus.Introspectable")

	t.mu.Lock()
	t.conn = conn
	t.props = p
	t.mu.Unlock()

	// Best-effort registration with StatusNotifierWatcher (KDE/GNOME/Waybar/XFCE).
	watcher := conn.Object(watcherDest, watcherPath)
	_ = watcher.Call(watcherIface+".RegisterStatusNotifierItem", 0, busName).Err

	return t.waitUntilStop(ctx)
}

func (t *linuxTray) waitUntilStop(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return nil
	case <-t.quitCh:
		return nil
	}
}

type sniObject struct{ t *linuxTray }

func (o *sniObject) Activate(_, _ int32) *dbus.Error {
	if o.t.cb.OnManage != nil {
		go o.t.cb.OnManage()
	}
	return nil
}

func (o *sniObject) SecondaryActivate(_, _ int32) *dbus.Error { return nil }
func (o *sniObject) ContextMenu(_, _ int32) *dbus.Error       { return nil }
func (o *sniObject) Scroll(_ int32, _ string) *dbus.Error     { return nil }

type dbusMenuObject struct{ t *linuxTray }

func (m *dbusMenuObject) GetLayout(parentID, recursionDepth int32, propertyNames []string) (uint32, dbusMenuItem, *dbus.Error) {
	items := []dbus.Variant{
		dbus.MakeVariant(dbusMenuItem{
			ID: 1,
			Props: map[string]dbus.Variant{
				"label":   dbus.MakeVariant("Manage Connection"),
				"enabled": dbus.MakeVariant(true),
				"visible": dbus.MakeVariant(true),
			},
		}),
		dbus.MakeVariant(dbusMenuItem{
			ID: 2,
			Props: map[string]dbus.Variant{
				"type":    dbus.MakeVariant("separator"),
				"visible": dbus.MakeVariant(true),
			},
		}),
		dbus.MakeVariant(dbusMenuItem{
			ID: 3,
			Props: map[string]dbus.Variant{
				"label":   dbus.MakeVariant("Quit OpenTether"),
				"enabled": dbus.MakeVariant(true),
				"visible": dbus.MakeVariant(true),
			},
		}),
	}
	root := dbusMenuItem{
		ID:       0,
		Props:    map[string]dbus.Variant{"children-display": dbus.MakeVariant("submenu")},
		Children: items,
	}
	return 1, root, nil
}

func (m *dbusMenuObject) GetGroupProperties(ids []int32, _ []string) ([]struct {
	ID    int32
	Props map[string]dbus.Variant
}, *dbus.Error) {
	return nil, nil
}

func (m *dbusMenuObject) Event(id int32, eventID string, _ dbus.Variant, _ uint32) *dbus.Error {
	if eventID != "clicked" {
		return nil
	}
	switch id {
	case 1:
		if m.t.cb.OnManage != nil {
			go m.t.cb.OnManage()
		}
	case 3:
		if m.t.cb.OnQuit != nil {
			go m.t.cb.OnQuit()
		}
	}
	return nil
}

func (m *dbusMenuObject) AboutToShow(_ int32) (bool, *dbus.Error) { return false, nil }
