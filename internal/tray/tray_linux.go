//go:build linux

package tray

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"os"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/godbus/dbus/v5"
	"github.com/godbus/dbus/v5/introspect"
	"github.com/godbus/dbus/v5/prop"
)

const (
	sniPath         = dbus.ObjectPath("/StatusNotifierItem")
	sniIface        = "org.kde.StatusNotifierItem"
	sniWatcherDest  = "org.kde.StatusNotifierWatcher"
	sniWatcherPath  = dbus.ObjectPath("/StatusNotifierWatcher")
	sniWatcherIface = "org.kde.StatusNotifierWatcher"

	dbusMenuPath  = dbus.ObjectPath("/MenuBar")
	dbusMenuIface = "com.canonical.dbusmenu"
)

type sniPixmap struct {
	Width  int32
	Height int32
	Data   []byte
}

type sniToolTip struct {
	IconName   string
	IconPixmap []sniPixmap
	Title      string
	Body       string
}

type dbusMenuLayoutNode struct {
	ID       int32
	Props    map[string]dbus.Variant
	Children []dbus.Variant
}

type dbusMenuItemProps struct {
	ID    int32
	Props map[string]dbus.Variant
}

// Manager implements a pure-Go Freedesktop StatusNotifierItem + com.canonical.dbusmenu
// system tray icon and desktop notification client over session D-Bus.
type Manager struct {
	conn     *dbus.Conn
	busName  string
	cb       Callbacks
	props    *prop.Properties
	mu       sync.Mutex
	tooltip  string
	revision uint32
	lastSnap Snapshot
	closed   atomic.Bool
}

type sniObject struct {
	m *Manager
}

func (s *sniObject) Activate(_, _ int32) *dbus.Error {
	if s.m.cb.OnShow != nil {
		go s.m.cb.OnShow()
	}
	return nil
}

func (s *sniObject) SecondaryActivate(_, _ int32) *dbus.Error {
	if s.m.cb.OnShow != nil {
		go s.m.cb.OnShow()
	}
	return nil
}

func (s *sniObject) ContextMenu(_, _ int32) *dbus.Error {
	return nil
}

func (s *sniObject) Scroll(_ int32, _ string) *dbus.Error {
	return nil
}

type dbusMenuObject struct {
	m *Manager
}

func (d *dbusMenuObject) GetLayout(parentID int32, recursionDepth int32, _ []string) (uint32, dbusMenuLayoutNode, *dbus.Error) {
	rev, root := d.m.buildDBusMenuTree(recursionDepth)
	if parentID == 0 {
		return rev, root, nil
	}
	if found, ok := findMenuSubtree(root, parentID); ok {
		return rev, found, nil
	}
	return rev, dbusMenuLayoutNode{ID: parentID, Props: map[string]dbus.Variant{}, Children: []dbus.Variant{}}, nil
}

func (d *dbusMenuObject) GetGroupProperties(ids []int32, _ []string) ([]dbusMenuItemProps, *dbus.Error) {
	_, root := d.m.buildDBusMenuTree(-1)
	idSet := make(map[int32]bool, len(ids))
	for _, id := range ids {
		idSet[id] = true
	}
	var out []dbusMenuItemProps
	collectMenuProps(root, idSet, &out)
	if out == nil {
		out = []dbusMenuItemProps{}
	}
	return out, nil
}

func (d *dbusMenuObject) GetProperty(id int32, name string) (dbus.Variant, *dbus.Error) {
	_, root := d.m.buildDBusMenuTree(-1)
	if node, ok := findMenuSubtree(root, id); ok {
		if v, exists := node.Props[name]; exists {
			return v, nil
		}
	}
	return dbus.MakeVariant(""), nil
}

func (d *dbusMenuObject) Event(id int32, eventID string, _ dbus.Variant, _ uint32) *dbus.Error {
	if strings.EqualFold(eventID, "clicked") {
		d.m.dispatchCommand(int(id))
	}
	return nil
}

func (d *dbusMenuObject) EventGroup(events []struct {
	ID        int32
	EventID   string
	Data      dbus.Variant
	Timestamp uint32
}) ([]int32, *dbus.Error) {
	for _, ev := range events {
		if strings.EqualFold(ev.EventID, "clicked") {
			d.m.dispatchCommand(int(ev.ID))
		}
	}
	return []int32{}, nil
}

func (d *dbusMenuObject) AboutToShow(id int32) (bool, *dbus.Error) {
	if id == 0 {
		d.m.mu.Lock()
		d.m.revision++
		rev := d.m.revision
		d.m.mu.Unlock()
		_ = d.m.conn.Emit(dbusMenuPath, dbusMenuIface+".LayoutUpdated", rev, int32(0))
		return true, nil
	}
	return false, nil
}

func (d *dbusMenuObject) AboutToShowGroup(ids []int32) ([]int32, []int32, *dbus.Error) {
	for _, id := range ids {
		if id == 0 {
			d.m.mu.Lock()
			d.m.revision++
			rev := d.m.revision
			d.m.mu.Unlock()
			_ = d.m.conn.Emit(dbusMenuPath, dbusMenuIface+".LayoutUpdated", rev, int32(0))
			return []int32{0}, []int32{}, nil
		}
	}
	return []int32{}, []int32{}, nil
}

// Start connects to the desktop session D-Bus and registers a StatusNotifierItem
// tray icon if a StatusNotifierWatcher host (KDE Plasma, XFCE, MATE, Cinnamon, or
// GNOME AppIndicator) is active. When no tray watcher exists on the desktop,
// Start returns an error so closing the main window exits cleanly instead of
// hiding into an invisible tray.
func Start(iconPNG []byte, tooltip string, cb Callbacks) (*Manager, error) {
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return nil, fmt.Errorf("connect session D-Bus: %w", err)
	}
	var hasWatcher bool
	err = conn.BusObject().Call("org.freedesktop.DBus.NameHasOwner", 0, sniWatcherDest).Store(&hasWatcher)
	if err != nil || !hasWatcher {
		_ = conn.Close()
		if err != nil {
			return nil, fmt.Errorf("query StatusNotifierWatcher: %w", err)
		}
		return nil, errors.New("desktop session has no org.kde.StatusNotifierWatcher tray host")
	}

	if tooltip == "" {
		tooltip = "Lemon-UNR"
	}
	pixmaps := buildSNIPixmaps(iconPNG)

	m := &Manager{
		conn:     conn,
		busName:  fmt.Sprintf("org.kde.StatusNotifierItem-%d-1", os.Getpid()),
		cb:       cb,
		tooltip:  tooltip,
		revision: 1,
	}

	propsSpec := prop.Map{
		sniIface: {
			"Category":   {Value: "ApplicationStatus", Writable: false, Emit: prop.EmitTrue},
			"Id":         {Value: "lemon-unr", Writable: false, Emit: prop.EmitTrue},
			"Title":      {Value: "Lemon-UNR", Writable: false, Emit: prop.EmitTrue},
			"Status":     {Value: "Active", Writable: false, Emit: prop.EmitTrue},
			"WindowId":   {Value: uint32(0), Writable: false, Emit: prop.EmitFalse},
			"IconName":   {Value: "", Writable: false, Emit: prop.EmitTrue},
			"IconPixmap": {Value: pixmaps, Writable: false, Emit: prop.EmitTrue},
			"ToolTip": {
				Value:    sniToolTip{IconPixmap: pixmaps, Title: tooltip},
				Writable: false,
				Emit:     prop.EmitTrue,
			},
			"ItemIsMenu": {Value: false, Writable: false, Emit: prop.EmitTrue},
			"Menu":       {Value: dbusMenuPath, Writable: false, Emit: prop.EmitTrue},
		},
	}
	sniProps, err := prop.Export(conn, sniPath, propsSpec)
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("export StatusNotifierItem properties: %w", err)
	}
	m.props = sniProps

	menuPropsSpec := prop.Map{
		dbusMenuIface: {
			"Version":       {Value: uint32(3), Writable: false, Emit: prop.EmitFalse},
			"TextDirection": {Value: "ltr", Writable: false, Emit: prop.EmitFalse},
			"Status":        {Value: "normal", Writable: false, Emit: prop.EmitFalse},
			"IconThemePath": {Value: []string{}, Writable: false, Emit: prop.EmitFalse},
		},
	}
	if _, err := prop.Export(conn, dbusMenuPath, menuPropsSpec); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("export dbusmenu properties: %w", err)
	}

	sniObj := &sniObject{m: m}
	if err := conn.Export(sniObj, sniPath, sniIface); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("export StatusNotifierItem: %w", err)
	}
	_ = conn.Export(introspect.NewIntrospectable(&introspect.Node{
		Name: string(sniPath),
		Interfaces: []introspect.Interface{
			introspect.IntrospectData,
			prop.IntrospectData,
			{Name: sniIface, Methods: introspect.Methods(sniObj), Properties: sniProps.Introspection(sniIface)},
		},
	}), sniPath, "org.freedesktop.DBus.Introspectable")

	menuObj := &dbusMenuObject{m: m}
	if err := conn.Export(menuObj, dbusMenuPath, dbusMenuIface); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("export dbusmenu: %w", err)
	}
	_ = conn.Export(introspect.NewIntrospectable(&introspect.Node{
		Name: string(dbusMenuPath),
		Interfaces: []introspect.Interface{
			introspect.IntrospectData,
			prop.IntrospectData,
			{Name: dbusMenuIface, Methods: introspect.Methods(menuObj)},
		},
	}), dbusMenuPath, "org.freedesktop.DBus.Introspectable")

	reply, err := conn.RequestName(m.busName, dbus.NameFlagDoNotQueue)
	if err != nil || reply != dbus.RequestNameReplyPrimaryOwner {
		// Fall back to registering via unique connection name if the bus name is taken.
		m.busName = conn.Names()[0]
	}

	watcher := conn.Object(sniWatcherDest, sniWatcherPath)
	if call := watcher.Call(sniWatcherIface+".RegisterStatusNotifierItem", 0, m.busName); call.Err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("register StatusNotifierItem: %w", call.Err)
	}

	return m, nil
}

func (m *Manager) UpdateTooltip(tooltip string) {
	if m == nil || m.closed.Load() {
		return
	}
	if tooltip == "" {
		tooltip = "Lemon-UNR"
	}
	m.mu.Lock()
	changed := m.tooltip != tooltip
	m.tooltip = tooltip
	m.mu.Unlock()
	if !changed || m.props == nil {
		return
	}
	m.props.SetMust(sniIface, "ToolTip", sniToolTip{Title: tooltip})
	_ = m.conn.Emit(sniPath, sniIface+".NewToolTip")
}

func (m *Manager) Notify(title, body string, isError bool) {
	if m == nil || m.closed.Load() || m.conn == nil {
		return
	}
	urgency := byte(1)
	if isError {
		urgency = 2
	}
	hints := map[string]dbus.Variant{
		"urgency": dbus.MakeVariant(urgency),
	}
	obj := m.conn.Object("org.freedesktop.Notifications", "/org/freedesktop/Notifications")
	_ = obj.Call(
		"org.freedesktop.Notifications.Notify",
		0,
		"Lemon-UNR",
		uint32(0),
		"lemon-unr",
		title,
		body,
		[]string{},
		hints,
		int32(5000),
	).Err
}

func (m *Manager) Close() {
	if m == nil || !m.closed.CompareAndSwap(false, true) {
		return
	}
	if m.conn != nil {
		_ = m.conn.Close()
	}
}

func (m *Manager) dispatchCommand(id int) {
	switch id {
	case cmdShow:
		if m.cb.OnShow != nil {
			go m.cb.OnShow()
		}
		return
	case cmdNewVM:
		if m.cb.OnNewVM != nil {
			go m.cb.OnNewVM()
		}
		return
	case cmdQuit:
		if m.cb.OnQuit != nil {
			go m.cb.OnQuit()
		}
		return
	}
	vmIdx, act, ok := decodeVMCmd(id)
	if !ok || m.cb.OnVMAction == nil {
		return
	}
	m.mu.Lock()
	var vmName string
	if vmIdx >= 0 && vmIdx < len(m.lastSnap.VMs) {
		vmName = m.lastSnap.VMs[vmIdx].Name
	}
	m.mu.Unlock()
	if vmName == "" && m.cb.GetSnapshot != nil {
		snap := m.cb.GetSnapshot()
		if vmIdx >= 0 && vmIdx < len(snap.VMs) {
			vmName = snap.VMs[vmIdx].Name
		}
	}
	if vmName != "" {
		go m.cb.OnVMAction(vmName, act)
	}
}

func (m *Manager) buildDBusMenuTree(depth int32) (uint32, dbusMenuLayoutNode) {
	var snap Snapshot
	if m.cb.GetSnapshot != nil {
		snap = m.cb.GetSnapshot()
	}
	entries := buildMenu(snap)

	m.mu.Lock()
	m.lastSnap = snap
	rev := m.revision
	m.mu.Unlock()

	nextSyntheticID := int32(9000)
	var convert func(list []menuEntry, remDepth int32) []dbus.Variant
	convert = func(list []menuEntry, remDepth int32) []dbus.Variant {
		out := make([]dbus.Variant, 0, len(list))
		for _, e := range list {
			id := int32(e.ID)
			if id <= 0 {
				id = nextSyntheticID
				nextSyntheticID++
			}
			props := map[string]dbus.Variant{
				"visible": dbus.MakeVariant(true),
			}
			if e.Separator {
				props["type"] = dbus.MakeVariant("separator")
			} else {
				label := strings.ReplaceAll(e.Label, "_", "__")
				label = strings.ReplaceAll(label, "\t", "  —  ")
				if prefix := dotUnicodePrefix(e.Dot); prefix != "" {
					label = prefix + label
				}
				props["label"] = dbus.MakeVariant(label)
				props["enabled"] = dbus.MakeVariant(!e.Disabled)
			}
			var children []dbus.Variant
			if len(e.Sub) > 0 {
				props["children-display"] = dbus.MakeVariant("submenu")
				if remDepth != 0 {
					nextDepth := remDepth - 1
					if remDepth < 0 {
						nextDepth = -1
					}
					children = convert(e.Sub, nextDepth)
				}
			}
			if children == nil {
				children = []dbus.Variant{}
			}
			out = append(out, dbus.MakeVariant(dbusMenuLayoutNode{
				ID:       id,
				Props:    props,
				Children: children,
			}))
		}
		return out
	}

	rootChildren := []dbus.Variant{}
	if depth != 0 {
		nextDepth := depth - 1
		if depth < 0 {
			nextDepth = -1
		}
		rootChildren = convert(entries, nextDepth)
	}
	root := dbusMenuLayoutNode{
		ID: 0,
		Props: map[string]dbus.Variant{
			"children-display": dbus.MakeVariant("submenu"),
		},
		Children: rootChildren,
	}
	return rev, root
}

func dotUnicodePrefix(k dotKind) string {
	switch k {
	case dotRunning:
		return "● "
	case dotSuspended:
		return "⏸ "
	case dotBusy:
		return "◐ "
	case dotBroken:
		return "⚠ "
	case dotStopped:
		return "○ "
	default:
		return ""
	}
}

func findMenuSubtree(node dbusMenuLayoutNode, wantID int32) (dbusMenuLayoutNode, bool) {
	if node.ID == wantID {
		return node, true
	}
	for _, cv := range node.Children {
		if child, ok := cv.Value().(dbusMenuLayoutNode); ok {
			if found, fok := findMenuSubtree(child, wantID); fok {
				return found, true
			}
		}
	}
	return dbusMenuLayoutNode{}, false
}

func collectMenuProps(node dbusMenuLayoutNode, want map[int32]bool, out *[]dbusMenuItemProps) {
	if len(want) == 0 || want[node.ID] {
		*out = append(*out, dbusMenuItemProps{ID: node.ID, Props: node.Props})
	}
	for _, cv := range node.Children {
		if child, ok := cv.Value().(dbusMenuLayoutNode); ok {
			collectMenuProps(child, want, out)
		}
	}
}

// buildSNIPixmaps converts PNG bytes into ARGB32 network-byte-order pixmaps
// required by org.kde.StatusNotifierItem.
func buildSNIPixmaps(iconPNG []byte) []sniPixmap {
	var out []sniPixmap
	for _, sz := range []int{32, 24} {
		scaled, err := resizePNGIcon(iconPNG, sz)
		if err != nil || len(scaled) == 0 {
			continue
		}
		img, err := png.Decode(bytes.NewReader(scaled))
		if err != nil {
			continue
		}
		b := img.Bounds()
		w, h := b.Dx(), b.Dy()
		nrgba := image.NewNRGBA(image.Rect(0, 0, w, h))
		draw.Draw(nrgba, nrgba.Bounds(), img, b.Min, draw.Src)
		argb := make([]byte, w*h*4)
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				soff := y*nrgba.Stride + x*4
				doff := (y*w + x) * 4
				argb[doff+0] = nrgba.Pix[soff+3] // A
				argb[doff+1] = nrgba.Pix[soff+0] // R
				argb[doff+2] = nrgba.Pix[soff+1] // G
				argb[doff+3] = nrgba.Pix[soff+2] // B
			}
		}
		out = append(out, sniPixmap{Width: int32(w), Height: int32(h), Data: argb})
	}
	return out
}
