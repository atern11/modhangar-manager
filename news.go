package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"modhangar-manager/core"
)

// What the program says outside its window: beside the clock and in Windows' notices.
var outside = map[string]map[string]string{
	"es": {
		"one": "Nueva versión de {n}", "many": "{n} con versión nueva", "ver": "Ya está la {v}.", "had": " Tienes la {o}.", "see": "Pulsa para ver qué cambia.", "list": "Pulsa para verlos.", "window": "Pulsa para actualizarla.",
		"app": "Nueva versión de Modhangar Manager", "none": "Todo al día", "noneText": "No hay versiones nuevas de tus mods.",
		"fail": "No se ha podido mirar", "failText": "Comprueba la conexión y vuelve a probar.",
		"tray": "La app sigue abierta aquí", "trayText": "Está junto al reloj, en la flechita. Pulsa el icono para volver a verla.",
		"open": "Abrir", "look": "Buscar versiones nuevas", "quit": "Salir",
	},
	"en": {
		"one": "New version of {n}", "many": "{n} with a new version", "ver": "{v} is out.", "had": " You have {o}.", "see": "Click to see what’s new.", "list": "Click to see them.", "window": "Click to update it.",
		"app": "New version of Modhangar Manager", "none": "All up to date", "noneText": "There are no new versions of your mods.",
		"fail": "Couldn’t check", "failText": "Check your connection and try again.",
		"tray": "The app is still open here", "trayText": "It’s next to the clock, under the arrow. Click the icon to see it again.",
		"open": "Open", "look": "Look for new versions", "quit": "Quit",
	},
}

func (a *App) say(key string, with ...string) string {
	lang := "en"
	if a.eng != nil && a.eng.Config().Lang != "en" {
		lang = "es"
	}
	return strings.NewReplacer(with...).Replace(outside[lang][key])
}

// told is what the player has already been told, so that each new version is announced once.
type told struct {
	App  string            `json:"app"`
	Mods map[string]string `json:"mods"` // page on Modhangar: version
	Tray bool              `json:"tray"` // where the window goes when it is minimised
}

func (a *App) toldFile() string { return filepath.Join(a.dir, "news.json") }

func (a *App) readTold() told {
	var n told
	if b, err := os.ReadFile(a.toldFile()); err == nil {
		json.Unmarshal(b, &n)
	}
	if n.Mods == nil {
		n.Mods = map[string]string{}
	}
	return n
}

func (a *App) writeTold(n told) {
	b, err := json.Marshal(n)
	if err != nil {
		return
	}
	tmp := a.toldFile() + ".new"
	if os.WriteFile(tmp, b, 0o644) == nil {
		os.Rename(tmp, a.toldFile())
	}
}

type fresh struct{ id, name, now, had, page string }

func edition(p *core.Entry) string {
	if p.Version != "" {
		return p.Version
	}
	return p.Released
}

// outdated is every mod of the player with a newer version on Modhangar.
func (a *App) outdated() ([]fresh, error) {
	mods, err := a.eng.Library()
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	cat := a.cat
	a.mu.Unlock()
	var l []fresh
	seen := map[string]bool{}
	add := func(m core.Meta, p *core.Entry) {
		if p != nil && !seen[p.ID] && core.UpdateState(m, p) == "new" {
			seen[p.ID] = true
			page := p.Page.En
			if a.eng.Config().Lang != "en" {
				page = p.Page.Es
			}
			l = append(l, fresh{p.ID, p.Name, p.Version, m.Version, page})
		}
	}
	have := map[string]bool{}
	for _, m := range mods {
		p, _ := pageOf(cat, m)
		if p != nil {
			have[p.ID] = true
		}
		add(m.Meta, p)
	}
	// The mods with their own installer that have no switch are not in the library.
	for _, s := range a.eng.Setups() {
		if s.Files > 0 && s.Catalog != "" && !have[s.Catalog] {
			add(core.Meta{Version: s.Version}, cat.Get(s.Catalog))
		}
	}
	return l, nil
}

// News looks for new versions of the mods and of the program, and tells Windows about those not told yet. When the player has
// asked for it, it answers always, also with those already told. false when it could not look.
func (a *App) News(asked bool) bool {
	if a.eng == nil || !a.eng.Config().Ready {
		return true
	}
	a.newsMu.Lock()
	defer a.newsMu.Unlock()
	if asked && a.host.Muted() {
		defer a.host.Show() // the answer is in the window, then
	}
	c := a.eng.Config()
	failed := a.RefreshCatalog()
	up, _ := a.CheckUpdate() // while nothing is published there is nothing to say
	a.host.Emit("news", nil)
	if c.NoNotices && !asked {
		return true
	}
	mods, err := a.outdated()
	if err != nil {
		failed = err
	}
	if failed != nil {
		if asked {
			a.notify(a.say("fail"), a.say("failText"), "")
		}
		return false
	}
	n := a.readTold()
	var l []fresh
	for _, m := range mods {
		if p := a.entry(m.id); p != nil && (asked || n.Mods[m.id] != edition(p)) {
			l = append(l, m)
			n.Mods[m.id] = edition(p)
		}
	}
	app := up != nil && (asked || n.App != up.Version)
	if app {
		n.App = up.Version
	}
	if len(l) == 0 && !app {
		if asked {
			a.notify(a.say("none"), a.say("noneText"), "")
		}
		return true
	}
	title, text := a.notice(l, up, app)
	// A single mod: its page on Modhangar, where it says what the version brings. Anything else is seen in the window.
	target := ""
	if len(l) == 1 && !app && strings.HasPrefix(l[0].page, "https://") {
		target = l[0].page + fromApp + "#versions"
	}
	if a.notify(title, text, target) == nil {
		a.writeTold(n)
	}
	return true
}

// fromApp lets the website count who comes from here. It says nothing about who it is.
const fromApp = "?from=manager"

// notify gives Windows a notice that opens target when it is clicked; the window, without one.
func (a *App) notify(title, text, target string) error {
	a.mu.Lock()
	a.target = target
	a.mu.Unlock()
	return a.host.Notify(title, text)
}

// NoticeClicked opens what the last notice was about.
func (a *App) NoticeClicked() {
	a.mu.Lock()
	target := a.target
	a.mu.Unlock()
	if target == "" {
		a.host.Show()
		return
	}
	a.OpenURL(target)
}

// notice puts everything new in one notice: Windows would show several one after another.
func (a *App) notice(l []fresh, up *core.Update, app bool) (title, text string) {
	if app {
		text = a.say("ver", "{v}", up.Version) + a.say("had", "{o}", appVersion)
		if len(l) == 0 {
			return a.say("app"), text + " " + a.say("window")
		}
	}
	names := make([]string, len(l))
	for i, m := range l {
		names[i] = m.name
	}
	if app {
		return a.say("app"), text + " " + a.say("many", "{n}", list(names)) + "."
	}
	if len(l) > 1 {
		title := strconv.Itoa(len(l)) + " mods"
		return a.say("many", "{n}", title), list(names) + ". " + a.say("list")
	}
	if m := l[0]; m.now != "" {
		text = a.say("ver", "{v}", m.now)
		if m.had != "" {
			text += a.say("had", "{o}", m.had)
		}
		text += " "
	}
	return a.say("one", "{n}", l[0].name), text + a.say("see")
}

// list names a few, and counts the rest: a notice has little room.
func list(names []string) string {
	const most = 4
	if len(names) <= most {
		return strings.Join(names, ", ")
	}
	return strings.Join(names[:most], ", ") + " (+" + strconv.Itoa(len(names)-most) + ")"
}

// fits cuts a text to the room Windows gives it, counted as Windows does.
func fits(s string, room int) []uint16 {
	u := utf16.Encode([]rune(s))
	if len(u) < room {
		return u
	}
	u = u[:room-2]
	if utf16.IsSurrogate(rune(u[len(u)-1])) && u[len(u)-1] < 0xDC00 {
		u = u[:len(u)-1]
	}
	return append(u, '…')
}

// watchNews looks once shortly after opening, and then every hour, with the window open or put away.
func (a *App) watchNews() {
	time.Sleep(20 * time.Second)
	for {
		wait := time.Hour
		if !a.News(false) {
			wait = 5 * time.Minute // right after signing in there may be no connection yet
		}
		time.Sleep(wait)
	}
}

// trayHint says, only the first time, where the window has gone.
func (a *App) trayHint() {
	a.newsMu.Lock()
	defer a.newsMu.Unlock()
	if n := a.readTold(); !n.Tray && a.notify(a.say("tray"), a.say("trayText"), "") == nil {
		n.Tray = true
		a.writeTold(n)
	}
}
