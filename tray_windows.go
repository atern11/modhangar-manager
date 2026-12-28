package main

import (
	"errors"
	goruntime "runtime"
	"sync"
	"unsafe"

	win "golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const windowTitle = "Modhangar Manager"

var (
	user32  = win.NewLazySystemDLL("user32.dll")
	shell32 = win.NewLazySystemDLL("shell32.dll")

	findWindowEx     = user32.NewProc("FindWindowExW")
	showWindow       = user32.NewProc("ShowWindow")
	setForeground    = user32.NewProc("SetForegroundWindow")
	isWindowVisible  = user32.NewProc("IsWindowVisible")
	isIconic         = user32.NewProc("IsIconic")
	defWindowProc    = user32.NewProc("DefWindowProcW")
	postMessage      = user32.NewProc("PostMessageW")
	notifyIcon       = shell32.NewProc("Shell_NotifyIconW")
	loadImage        = user32.NewProc("LoadImageW")
	getSystemMetrics = user32.NewProc("GetSystemMetrics")
)

const (
	swHide, swShow, swRestore = 0, 5, 9

	nimAdd, nimModify, nimDelete, nimSetVersion = 0, 1, 2, 4
	nifMessage, nifIcon, nifTip, nifInfo        = 1, 2, 4, 16
	nifShowTip                                  = 128
	niifUser, niifLargeIcon                     = 4, 32

	wmNull, wmContextMenu, wmApp           = 0, 0x7B, 0x8000
	ninSelect, ninKeySelect, ninNoticeUsed = 0x400, 0x401, 0x405

	trayMsg = wmApp + 1
)

type notifyData struct {
	size        uint32
	hwnd        uintptr
	id          uint32
	flags       uint32
	callback    uint32
	icon        uintptr
	tip         [128]uint16
	state       uint32
	stateMask   uint32
	info        [256]uint16
	version     uint32
	title       [64]uint16
	infoFlags   uint32
	guid        win.GUID
	balloonIcon uintptr
}

type wndClass struct {
	size, style                                  uint32
	proc                                         uintptr
	clsExtra, wndExtra                           int32
	instance, icon, cursor, background, menuName uintptr
	className                                    *uint16
	iconSm                                       uintptr
}

type point struct{ x, y int32 }

type message struct {
	hwnd    uintptr
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      point
	private uint32
}

// tray is the icon beside the clock. It lives in a thread of its own, with a window nobody sees that receives its clicks.
type tray struct {
	open    func(notice bool) // the icon or a notice has been clicked
	look    func()
	quit    func()
	keep    func() bool // whether minimising puts the window away
	away    func()      // it has been put away
	say     func(key string, with ...string) string
	mu      sync.Mutex
	hwnd    uintptr
	started uint32 // the message Windows sends when the taskbar is made again
}

var theTray *tray

// ours is the program's window: another copy, or a folder with the same name, may have the same title.
func ours() uintptr {
	t, _ := win.UTF16PtrFromString(windowTitle)
	for h := uintptr(0); ; {
		h, _, _ = findWindowEx.Call(0, h, 0, ptr(t))
		if h == 0 {
			return 0
		}
		var pid uint32
		win.GetWindowThreadProcessId(win.HWND(h), &pid)
		if pid == win.GetCurrentProcessId() {
			return h
		}
	}
}

func putAway() {
	if h := ours(); h != 0 {
		showWindow.Call(h, swHide)
	}
}

func isAway() bool {
	h := ours()
	if h == 0 {
		return false
	}
	v, _, _ := isWindowVisible.Call(h)
	return v == 0
}

func bringBack() {
	h := ours()
	if h == 0 {
		return
	}
	if small, _, _ := isIconic.Call(h); small != 0 {
		showWindow.Call(h, swRestore)
	} else {
		showWindow.Call(h, swShow)
	}
	setForeground.Call(h)
}

// programIcon is the icon inside the .exe, where Wails puts it, at the size Windows uses there.
func programIcon(widthMetric uintptr) uintptr {
	var self win.Handle
	win.GetModuleHandleEx(win.GET_MODULE_HANDLE_EX_FLAG_UNCHANGED_REFCOUNT, nil, &self)
	w, _, _ := getSystemMetrics.Call(widthMetric)
	i, _, _ := loadImage.Call(uintptr(self), 3, 1, w, w, 0)
	return i
}

func (t *tray) data(flags uint32) *notifyData {
	d := &notifyData{hwnd: t.hwnd, id: 1, flags: flags}
	d.size = uint32(unsafe.Sizeof(*d))
	return d
}

func (t *tray) send(what uintptr, d *notifyData) bool {
	ok, _, _ := notifyIcon.Call(what, uintptr(unsafe.Pointer(d)))
	return ok != 0
}

func (t *tray) add() {
	d := t.data(nifMessage | nifIcon | nifTip | nifShowTip)
	d.callback, d.icon = trayMsg, programIcon(49)
	copy(d.tip[:127], win.StringToUTF16(windowTitle))
	if t.send(nimAdd, d) {
		d.version = 4
		t.send(nimSetVersion, d)
	}
}

func (t *tray) remove() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.hwnd != 0 {
		t.send(nimDelete, t.data(0))
	}
}

func (t *tray) notify(title, text string) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.hwnd == 0 {
		return errors.New("no-tray")
	}
	d := t.data(nifInfo)
	copy(d.title[:63], fits(title, 64))
	copy(d.info[:255], fits(text, 256))
	d.infoFlags, d.balloonIcon = niifUser|niifLargeIcon, programIcon(11)
	if !t.send(nimModify, d) {
		return errors.New("no-notice")
	}
	return nil
}

func (t *tray) menu(x, y int16) {
	create, add, track, destroy := user32.NewProc("CreatePopupMenu"), user32.NewProc("AppendMenuW"), user32.NewProc("TrackPopupMenu"), user32.NewProc("DestroyMenu")
	m, _, _ := create.Call()
	if m == 0 {
		return
	}
	defer destroy.Call(m)
	for i, k := range []string{"open", "look", "", "quit"} {
		if k == "" {
			add.Call(m, 0x800, 0, 0) // a line between them
			continue
		}
		s, _ := win.UTF16PtrFromString(t.say(k))
		add.Call(m, 0, uintptr(i+1), ptr(s))
	}
	// Without this the menu stays open when something else is clicked.
	setForeground.Call(t.hwnd)
	chosen, _, _ := track.Call(m, 0x100|0x2, uintptr(x), uintptr(y), 0, t.hwnd, 0)
	postMessage.Call(t.hwnd, wmNull, 0, 0)
	switch chosen {
	case 1:
		t.open(false)
	case 2:
		go t.look()
	case 4:
		go t.quit()
	}
}

func trayProc(hwnd, msg, wParam, lParam uintptr) uintptr {
	t := theTray
	switch uint32(msg) {
	case trayMsg:
		switch uint32(lParam & 0xFFFF) {
		case ninSelect, ninKeySelect:
			t.open(false)
		case ninNoticeUsed:
			t.open(true)
		case wmContextMenu:
			t.menu(int16(wParam&0xFFFF), int16(wParam>>16&0xFFFF))
		}
		return 0
	case t.started:
		if t.started != 0 {
			t.add()
			return 0
		}
	}
	r, _, _ := defWindowProc.Call(hwnd, msg, wParam, lParam)
	return r
}

// minimised is called by Windows when a window of this program has been minimised.
func minimised(_, _, hwnd, _, _, _, _ uintptr) uintptr {
	if hwnd != 0 && hwnd == ours() && theTray.keep() {
		showWindow.Call(hwnd, swHide)
		go theTray.away()
	}
	return 0
}

// run puts the icon there and attends to it until the program ends.
func (t *tray) run() {
	goruntime.LockOSThread()
	theTray = t
	name, _ := win.UTF16PtrFromString("ModhangarManagerTray")
	var self win.Handle
	win.GetModuleHandleEx(win.GET_MODULE_HANDLE_EX_FLAG_UNCHANGED_REFCOUNT, nil, &self)
	c := wndClass{proc: win.NewCallback(trayProc), instance: uintptr(self), className: name}
	c.size = uint32(unsafe.Sizeof(c))
	user32.NewProc("RegisterClassExW").Call(uintptr(unsafe.Pointer(&c)))
	made, _ := win.UTF16PtrFromString("TaskbarCreated")
	id, _, _ := user32.NewProc("RegisterWindowMessageW").Call(ptr(made))
	t.started = uint32(id)
	h, _, _ := user32.NewProc("CreateWindowExW").Call(0x80, ptr(name), 0, 0, 0, 0, 0, 0, 0, 0, uintptr(self), 0)
	if h == 0 {
		return
	}
	t.mu.Lock()
	t.hwnd = h
	t.add()
	t.mu.Unlock()
	const minimizeStart = 0x16
	user32.NewProc("SetWinEventHook").Call(minimizeStart, minimizeStart, 0, win.NewCallback(minimised), uintptr(win.GetCurrentProcessId()), 0, 0)
	get, translate, dispatch := user32.NewProc("GetMessageW"), user32.NewProc("TranslateMessage"), user32.NewProc("DispatchMessageW")
	var m message
	for {
		r, _, _ := get.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			return
		}
		translate.Call(uintptr(unsafe.Pointer(&m)))
		dispatch.Call(uintptr(unsafe.Pointer(&m)))
	}
}

const loginKey = `Software\Microsoft\Windows\CurrentVersion\Run`

// atLogin makes Windows open the program, put away, when this user signs in; or stops it.
func atLogin(exe string, on bool) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, loginKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	if on {
		return k.SetStringValue(windowTitle, `"`+exe+`" `+trayFlag)
	}
	if err := k.DeleteValue(windowTitle); err != nil && !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	return nil
}
