package main

import (
	"context"
	"embed"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"modhangar-manager/core"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/windows"
	"github.com/wailsapp/wails/v2/pkg/runtime"
	win "golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

//go:embed all:frontend
var assets embed.FS

// trayFlag opens the program beside the clock, without its window.
const trayFlag = "--tray"

type window struct {
	ctx     context.Context
	tray    *tray
	leaving atomic.Bool // it is closing for good, not going beside the clock
}

func (w *window) leave() {
	w.leaving.Store(true)
	runtime.Quit(w.ctx)
}

func (w *window) Notify(title, text string) error {
	if w.Muted() {
		return errors.New("muted")
	}
	return w.tray.notify(title, text)
}

const noticeKey = `Software\Microsoft\Windows\CurrentVersion\PushNotifications`

// Muted says whether Windows has every notification switched off: it takes them without a word, and shows nothing.
func (w *window) Muted() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, noticeKey, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	v, _, err := k.GetIntegerValue("ToastEnabled")
	return err == nil && v == 0
}

func (w *window) NoticeSettings() error { return shell("open", "ms-settings:notifications", "", "") }

func (w *window) Show() {
	bringBack()
	w.Emit("notice", nil)
}

func (w *window) AtLogin(on bool) error {
	// A copy with its own data folder is a test: it leaves no trace in Windows.
	if os.Getenv("MODHANGAR_MANAGER_DATA") != "" {
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	return atLogin(exe, on)
}

func (w *window) Emit(name string, data any) {
	if w.ctx != nil {
		runtime.EventsEmit(w.ctx, name, data)
	}
}
func (w *window) OpenURL(u string) { runtime.BrowserOpenURL(w.ctx, u) }

func shell(verb, file, args, dir string) error {
	v, _ := win.UTF16PtrFromString(verb)
	f, err := win.UTF16PtrFromString(file)
	if err != nil {
		return err
	}
	a, _ := win.UTF16PtrFromString(args)
	var d *uint16
	if dir != "" {
		d, _ = win.UTF16PtrFromString(dir)
	}
	return win.ShellExecute(0, v, f, a, d, win.SW_SHOWNORMAL)
}

func (w *window) Start(exe, args, dir string) error { return shell("open", exe, args, dir) }

func (w *window) OpenPath(p string) error { return shell("explore", p, "", "") }

func (w *window) PickFiles(title string) ([]string, error) {
	return runtime.OpenMultipleFilesDialog(w.ctx, runtime.OpenDialogOptions{Title: title, Filters: []runtime.FileFilter{{DisplayName: "zip, 7z, rar, exe", Pattern: "*.zip;*.7z;*.rar;*.ozp;*.exe;*.msi"}}})
}

func (w *window) PickFolder(title, start string) (string, error) {
	if st, err := os.Stat(start); err != nil || !st.IsDir() {
		start = ""
	}
	return runtime.OpenDirectoryDialog(w.ctx, runtime.OpenDialogOptions{Title: title, DefaultDirectory: start, CanCreateDirectories: true})
}

// RestartAsAdmin opens the program again with permission to write in Program Files, and closes this one.
func (w *window) RestartAsAdmin() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if err := shell("runas", exe, "--wait", ""); err != nil {
		return err
	}
	w.leave()
	return nil
}

// Reopen starts the program again, which waits for this copy to close, and closes this one.
func (w *window) Reopen(exe string) error {
	args := "--wait"
	if isAway() {
		args += " " + trayFlag
	}
	if err := shell("open", exe, args, filepath.Dir(exe)); err != nil {
		return err
	}
	w.leave()
	return nil
}

func dataDir() string {
	if d := os.Getenv("MODHANGAR_MANAGER_DATA"); d != "" {
		return d
	}
	d, err := os.UserConfigDir()
	if err != nil {
		d = "."
	}
	return filepath.Join(d, "Modhangar Manager")
}

const linkKey = `Software\Classes\modhangar`

// Links registers the program, for this Windows user only, as what opens modhangar:// addresses; or takes that away.
func (w *window) Links(on bool) error {
	// A copy with its own data folder is a test: the real one keeps the links.
	if os.Getenv("MODHANGAR_MANAGER_DATA") != "" {
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := `"` + exe + `" "%1"`
	if !on {
		k, err := registry.OpenKey(registry.CURRENT_USER, linkKey+`\shell\open\command`, registry.QUERY_VALUE)
		if err != nil {
			return nil
		}
		now, _, _ := k.GetStringValue("")
		k.Close()
		if !strings.EqualFold(now, cmd) {
			return nil
		}
		for _, p := range []string{`\shell\open\command`, `\shell\open`, `\shell`, ``} {
			if err := registry.DeleteKey(registry.CURRENT_USER, linkKey+p); err != nil {
				return err
			}
		}
		return nil
	}
	for _, v := range [][3]string{{``, ``, `URL:Modhangar Manager`}, {``, `URL Protocol`, ``}, {`\shell\open\command`, ``, cmd}} {
		k, _, err := registry.CreateKey(registry.CURRENT_USER, linkKey+v[0], registry.SET_VALUE)
		if err != nil {
			return err
		}
		err = k.SetStringValue(v[1], v[2])
		k.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

// linkFile is how a second copy, opened by the website, hands its link to the one already running.
func linkFile(dir string) string { return filepath.Join(dir, "link.txt") }

// showLink only asks the running copy to show its window. That copy does it itself: from outside, by its title, it could be
// taken for a folder or for another copy.
const showLink = "show"

// letOthersShow passes on the right to come to the front, which Windows gives to the program just opened.
func letOthersShow() {
	win.NewLazySystemDLL("user32.dll").NewProc("AllowSetForegroundWindow").Call(0xFFFFFFFF)
}

// keepCrash makes a crash leave its details in the data folder: a program with a window has nowhere else to print them.
func keepCrash(dir string) {
	if f, err := os.OpenFile(filepath.Join(dir, "crash.txt"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
		debug.SetCrashOutput(f, debug.CrashOptions{})
		f.Close()
	}
}

func leaveLink(dir, link string) {
	tmp := linkFile(dir) + ".new"
	if os.WriteFile(tmp, []byte(link), 0o644) == nil {
		os.Rename(tmp, linkFile(dir))
	}
}

func watchLinks(dir string, arrive func(string)) {
	for ; ; time.Sleep(600 * time.Millisecond) {
		b, err := os.ReadFile(linkFile(dir))
		if err == nil && os.Remove(linkFile(dir)) == nil {
			arrive(string(b))
		}
	}
}

func main() {
	dir := dataDir()
	os.MkdirAll(dir, 0o755)
	keepCrash(dir)
	link := len(os.Args) > 1 && strings.HasPrefix(strings.ToLower(os.Args[1]), "modhangar:")
	if link {
		letOthersShow()
		leaveLink(dir, os.Args[1])
	}
	// One at a time: two copies of the program would write the same list of mods.
	release := onlyOne(dir, slices.Contains(os.Args, "--wait"))
	if release == nil {
		if !link && !slices.Contains(os.Args, trayFlag) {
			letOthersShow()
			leaveLink(dir, showLink)
		}
		return
	}
	defer release()
	if exe, err := os.Executable(); err == nil {
		go core.CleanUpdate(exe)
	}
	w := &window{}
	app := NewApp(w, dir)
	if app.eng != nil && app.eng.Config().Ready {
		w.Links(!app.eng.Config().NoLinks)
		if app.eng.Config().AtLogin {
			w.AtLogin(true) // the .exe may have moved
		}
	}
	set := func(is func(core.Config) bool) bool { return app.eng != nil && is(app.eng.Config()) }
	w.tray = &tray{
		open: func(notice bool) {
			if notice {
				app.NoticeClicked()
			} else {
				bringBack()
			}
		},
		look: func() { app.News(true) },
		quit: w.leave,
		keep: func() bool { return set(func(c core.Config) bool { return !c.NoTray }) },
		away: app.trayHint,
		say:  app.say,
	}
	front, _ := fs.Sub(assets, "frontend")
	err := wails.Run(&options.App{
		Title:            windowTitle,
		Width:            1280,
		Height:           820,
		MinWidth:         900,
		MinHeight:        600,
		BackgroundColour: &options.RGBA{R: 11, G: 17, B: 24, A: 255},
		AssetServer:      &assetserver.Options{Assets: front},
		StartHidden:      slices.Contains(os.Args, trayFlag),
		OnStartup: func(ctx context.Context) {
			w.ctx = ctx
			go w.tray.run()
			go watchLinks(dir, func(link string) {
				bringBack()
				app.Arrive(link) // it passes over showLink
			})
			go app.watchNews()
		},
		OnBeforeClose: func(context.Context) bool {
			if w.leaving.Load() || !set(func(c core.Config) bool { return c.CloseTray }) {
				return false
			}
			putAway()
			go app.trayHint()
			return true
		},
		DragAndDrop: &options.DragAndDrop{EnableFileDrop: true, DisableWebViewDrop: true},
		Windows: &windows.Options{
			Theme:               windows.Dark,
			WebviewUserDataPath: filepath.Join(dir, "webview"),
			CustomTheme:         &windows.ThemeSettings{DarkModeTitleBar: windows.RGB(11, 17, 24), DarkModeTitleBarInactive: windows.RGB(11, 17, 24), DarkModeTitleText: windows.RGB(183, 194, 206), DarkModeBorder: windows.RGB(49, 64, 82)},
		},
		Bind: []interface{}{app},
	})
	w.tray.remove()
	if err != nil {
		os.WriteFile(filepath.Join(dir, "error.txt"), []byte(err.Error()), 0o644)
	}
}

// onlyOne holds a lock file open while the program runs. It gives nothing if another copy has it.
func onlyOne(dir string, wait bool) func() {
	p, _ := win.UTF16PtrFromString(filepath.Join(dir, "running.lock"))
	for i := 0; ; i++ {
		h, err := win.CreateFile(p, win.GENERIC_WRITE, 0, nil, win.OPEN_ALWAYS, win.FILE_ATTRIBUTE_NORMAL, 0)
		if err == nil {
			return func() { win.CloseHandle(h) }
		}
		if !wait || i > 40 {
			return nil
		}
		win.SleepEx(250, false)
	}
}
