package main

import (
	"context"
	_ "embed"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"modhangar-manager/core"
)

//go:embed catalog.json
var builtin []byte

var appVersion = "1.0.0"

// Host is what the window gives the app; the test server has its own.
type Host interface {
	Emit(name string, data any)
	OpenURL(u string)
	OpenPath(p string) error
	PickFiles(title string) ([]string, error)
	PickFolder(title, start string) (string, error)
	RestartAsAdmin() error
	Start(exe, args, dir string) error
	Reopen(exe string) error // closes this program and opens that one
	Links(on bool) error     // whether modhangar:// addresses open this program
	AtLogin(on bool) error   // whether it opens with Windows
	Notify(title, text string) error
	Muted() bool           // Windows has every notification switched off
	NoticeSettings() error // where Windows switches them on
	Show()                 // brings the window back
}

// App is everything the window can ask for.
type App struct {
	host Host
	dir  string
	eng  *core.Engine

	newsMu sync.Mutex // one look for new versions at a time
	mu     sync.Mutex
	cat    *core.Catalog
	stages map[string]stage
	halfIn map[string]string // stages whose mod got in the library but could not be turned on
	cancel context.CancelFunc
	watch  *watching
	start  []string // mods whose switch was cut short the last time
	fatal  string
	update *core.Update
	target string // what the last notice opens; nothing for the window
	link   string // a hangar that came from the website and nobody has looked at yet
}

type stage struct {
	s   *core.Staged
	dir string // folder of the download, when the manager made it
}

func NewApp(h Host, dir string) *App {
	a := &App{host: h, dir: dir, stages: map[string]stage{}, cat: core.LoadCatalog(dir, builtin)}
	e, err := core.Open(dir)
	if err != nil {
		a.fatal = err.Error()
		return a
	}
	a.eng = e
	var last time.Time
	var mu sync.Mutex
	e.SetProgress(func(step, mod string, done float64) {
		mu.Lock()
		defer mu.Unlock()
		if now := time.Now(); now.Sub(last) > 80*time.Millisecond {
			last = now
			h.Emit("progress", map[string]any{"step": step, "mod": mod, "done": done})
		}
	})
	if e.Config().Ready {
		e.CleanTemp()
		names, err := e.Recover()
		a.start = names
		if err != nil {
			a.start = append(a.start, "!"+err.Error())
		}
	}
	return a
}

type modView struct {
	core.Mod
	Update  string      `json:"update"` // new, ok or ""
	Page    *core.Entry `json:"page"`
	Guessed bool        `json:"guessed"`
	Family  bool        `json:"family"` // its page is that of several mods
	Damage  core.Damage `json:"damage"`
	Online  string      `json:"online"` // how it does with a server's file check: fails, maybe or ""
}

type stateView struct {
	Fatal     string             `json:"fatal"`
	Version   string             `json:"version"`
	Config    core.Config        `json:"config"`
	Mods      []modView          `json:"mods"`
	Profiles  []core.ProfileView `json:"profiles"`
	Paused    []string           `json:"paused"`
	Online    []string           `json:"online"`
	Groups    []core.Group       `json:"groups"`
	Loose     []core.Loose       `json:"loose"`
	DCS       string             `json:"dcs"`
	DCSBefore string             `json:"dcsBefore"`
	Running   string             `json:"running"`
	Hunt      *core.HuntView     `json:"hunt"`
	Setups    []core.SetupView   `json:"setups"`
	Recovered []string           `json:"recovered"`
	Catalog   string             `json:"catalog"`
	Rising    []string           `json:"rising"` // mods whose downloads grow this week on Modhangar
	Featured  []string           `json:"featured"`
	Site      string             `json:"site"`
	Muted     bool               `json:"muted"`
}

// pageOf is the page of a mod on Modhangar, if it has one, and whether it has been guessed.
func pageOf(cat *core.Catalog, m core.Mod) (*core.Entry, bool) {
	id, guessed := m.Meta.Catalog, false
	if id == "" {
		id = cat.Match(m.Name, m.IDs)
		guessed = id != ""
	}
	if id == "" || id == "-" {
		return nil, guessed
	}
	return cat.Get(id), guessed
}

// State is everything the window paints.
func (a *App) State() (*stateView, error) {
	v := &stateView{Fatal: a.fatal, Version: appVersion, Mods: []modView{}, Profiles: []core.ProfileView{}, Paused: []string{}, Online: []string{}, Groups: []core.Group{}, Loose: []core.Loose{}, Setups: []core.SetupView{}, Recovered: []string{}, Rising: []string{}, Featured: []string{}, Site: hangarSite}
	if a.eng == nil {
		return v, nil
	}
	v.Config, v.Muted = a.eng.Config(), a.host.Muted()
	a.mu.Lock()
	cat := a.cat
	v.Recovered, a.start = append(v.Recovered, a.start...), nil
	v.Rising = append(v.Rising, core.LoadRising(a.dir, time.Now())...)
	v.Featured = append(v.Featured, cat.Featured...)
	a.mu.Unlock()
	v.Catalog = cat.Updated
	if !v.Config.Ready {
		return v, nil
	}
	mods, err := a.eng.Library()
	if err != nil {
		return nil, err
	}
	unpacked := map[string]bool{}
	for _, m := range mods {
		if m.Meta.File != "" {
			unpacked[strings.ToLower(m.Meta.File)] = true
		}
	}
	damage := a.eng.Check()
	for _, m := range mods {
		if m.Archive && unpacked[strings.ToLower(m.Name)] {
			continue
		}
		x := modView{Mod: m, Damage: damage[m.Name]}
		x.Page, x.Guessed = pageOf(cat, m)
		x.Family = x.Page != nil && x.Page.Family()
		x.Update = core.UpdateState(m.Meta, x.Page)
		x.Online = onlineRisk(x)
		v.Mods = append(v.Mods, x)
	}
	v.Profiles, v.Paused = a.eng.Profiles()
	v.Online, v.Groups = a.eng.Sets()
	v.Loose = a.eng.LooseMods()
	v.DCS, v.DCSBefore = a.eng.DCS()
	v.Running = a.eng.Running()
	v.Hunt = a.eng.Hunt()
	v.Setups = a.eng.Setups()
	return v, nil
}

func (a *App) Detect() core.Found                 { return core.Detect() }
func (a *App) Plan(mod string) (core.Plan, error) { return a.eng.PlanFor(mod) }
func (a *App) Enable(mod string) error            { return a.eng.Enable(mod) }
func (a *App) Disable(mod string) error           { return a.eng.Disable(mod) }
func (a *App) Raise(mod string) error             { return a.eng.Raise(mod) }
func (a *App) Repair(mod string) error            { return a.eng.Repair(mod) }
func (a *App) Delete(mod string) error            { return a.eng.Delete(mod) }
func (a *App) PauseMain() error                   { return a.eng.PauseMain() }
func (a *App) ResumeMain() error                  { return a.eng.ResumeMain() }
func (a *App) ForgetPaused() error                { return a.eng.ForgetPaused() }
func (a *App) OnlineOn(mods []string) error       { return a.eng.OnlineOn(mods) }
func (a *App) ForgetOnline() error                { return a.eng.ForgetOnline() }
func (a *App) DeleteGroup(n string) error         { return a.eng.DeleteGroup(n) }
func (a *App) Space() core.Space                  { return a.eng.Space() }
func (a *App) Clean(ids []string) error           { return a.eng.Clean(ids) }
func (a *App) OvGME() []core.OvSet                { return a.eng.OvGME() }
func (a *App) OnlineOff() ([]string, error)       { return some(a.eng.OnlineOff()) }
func (a *App) SaveGroup(old, name string, mods []string) error {
	return a.eng.SaveGroup(old, name, mods)
}
func (a *App) SetGroup(n string, on bool) ([]string, error) { return some(a.eng.SetGroup(n, on)) }
func (a *App) BringOvGME(dir string, names []string) ([]string, error) {
	return a.eng.BringOvGME(dir, names)
}

// some gives the window an empty list instead of null.
func some(l []string, err error) ([]string, error) { return append([]string{}, l...), err }

// onlineRisk goes by what the mod's page says of the file check. Without that, a mod that changes the game folder may fail it.
func onlineRisk(m modView) string {
	if m.Page != nil && m.Page.Integrity != "" {
		if m.Page.Integrity == "fails" {
			return "fails"
		}
		return ""
	}
	for _, t := range m.Targets {
		if t == core.Main {
			return "maybe"
		}
	}
	return ""
}

func (a *App) AckDCS() error                { return a.eng.AckDCS() }
func (a *App) SaveProfile(n string) error   { return a.eng.SaveProfile(n) }
func (a *App) DeleteProfile(n string) error { return a.eng.DeleteProfile(n) }
func (a *App) ApplyProfile(n string) ([]string, error) {
	m, err := a.eng.ApplyProfile(n)
	if m == nil {
		m = []string{}
	}
	return m, err
}
func (a *App) Adopt(rel string) (string, error) { return a.eng.Adopt(rel) }
func (a *App) LiveryUnits() []string            { return a.eng.LiveryUnits() }

// Skins of the library and of Saved Games. They are asked for apart from State: there can be thousands.
func (a *App) Skins() ([]*core.Skin, error)         { return a.eng.Skins() }
func (a *App) SetSkins(ids []string, on bool) error { return a.eng.SetSkins(ids, on) }
func (a *App) DeleteSkins(ids []string) error       { return a.eng.DeleteSkins(ids) }
func (a *App) OpenSkin(id string) error {
	if p := a.eng.SkinFolder(id); p != "" {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			p = filepath.Dir(p)
		}
		return a.host.OpenPath(p)
	}
	return nil
}
func (a *App) SkinThumb(id string) (string, error)            { return a.eng.SkinThumb(id) }
func (a *App) SkinPictures(id string) ([]core.Picture, error) { return a.eng.SkinPictures(id) }

// ---------- what fails ----------

func (a *App) Sessions() []core.Session                 { return a.eng.Sessions() }
func (a *App) Diagnose(id string) (*core.Report, error) { return a.eng.Diagnose(id) }
func (a *App) HuntStart() error                         { return a.eng.HuntStart() }
func (a *App) HuntRetry() error                         { return a.eng.HuntRetry() }
func (a *App) HuntAnswer(fails bool) error              { return a.eng.HuntAnswer(fails) }
func (a *App) HuntEnd(leaveOut bool) error              { return a.eng.HuntEnd(leaveOut) }

// OpenSaved opens a folder of Saved Games: that of a mod put by hand, or of a script.
func (a *App) OpenSaved(rel string) error {
	if p := a.eng.InSaved(rel); p != "" {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			p = filepath.Dir(p)
		}
		return a.host.OpenPath(p)
	}
	return nil
}

// Fly opens DCS.
func (a *App) Fly() error {
	exe, args, err := a.eng.Launcher()
	if err != nil {
		return err
	}
	return a.host.Start(exe, args, filepath.Dir(exe))
}

// CheckUpdate looks for a newer version of this program. null when there is none.
func (a *App) CheckUpdate() (*core.Update, error) {
	u, err := core.NewVersion(appVersion)
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	a.update = u
	a.mu.Unlock()
	return u, nil
}

// UpdateApp downloads the version found, puts it in the place of this one and opens it. On its own it tries each version
// once: if something kept the old program there, it would close and open for ever.
func (a *App) UpdateApp(alone bool) error {
	a.mu.Lock()
	u := a.update
	a.mu.Unlock()
	if u == nil {
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	tried := filepath.Join(a.dir, "update-tried.txt")
	if b, _ := os.ReadFile(tried); alone && string(b) == u.Version {
		return nil
	}
	if err := os.WriteFile(tried, []byte(u.Version), 0o644); err != nil {
		return err
	}
	p, err := a.cancellable(func(ctx context.Context) (string, error) { return a.eng.FetchUpdate(ctx, u) })
	if err != nil {
		return err
	}
	defer os.RemoveAll(filepath.Dir(p))
	if err := core.SwapProgram(exe, p, u); err != nil {
		return err
	}
	return a.host.Reopen(exe)
}

func (a *App) NoticeSettings() error { return a.host.NoticeSettings() }
func (a *App) RestartAsAdmin() error { return a.host.RestartAsAdmin() }

// Catalog is every mod of Modhangar the manager can show.
func (a *App) Catalog() []core.Entry {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cat.Mods
}

func (a *App) RefreshCatalog() error {
	c, err := core.FetchCatalog(a.dir)
	if err != nil {
		return err
	}
	core.FetchRising(a.dir, time.Now()) // without it, the last list is still good for some days
	a.mu.Lock()
	a.cat = c
	a.mu.Unlock()
	return nil
}

// Link says which page of Modhangar a mod is; "-" for none, "" to guess again.
func (a *App) Link(mod, id string) error {
	return a.eng.SetMeta(mod, func(m *core.Meta) { m.Catalog = id })
}

// MarkCurrent notes that the player already has the latest version.
func (a *App) MarkCurrent(mod string) error {
	st, err := a.State()
	if err != nil {
		return err
	}
	for _, m := range st.Mods {
		if m.Name == mod && m.Page != nil {
			return a.eng.SetMeta(mod, func(x *core.Meta) {
				x.Catalog, x.Version, x.Installed = m.Page.ID, m.Page.Version, time.Now()
			})
		}
	}
	return nil
}

func (a *App) SetConfig(c core.Config) error {
	if c.AtLogin != a.eng.Config().AtLogin {
		if err := a.host.AtLogin(c.AtLogin); err != nil {
			return err
		}
	}
	if err := a.eng.SetConfig(c); err != nil {
		return err
	}
	// The folders are what matters: without this, the link can still be pasted by hand.
	a.host.Links(!c.NoLinks)
	return nil
}

// hangarSite is where «My hangar» and the list of mods are opened: the pages that can hand mods over to this program.
const hangarSite = "https://modhangar.com"

// Browsers and Windows cut longer addresses when a program opens them.
const linkMax = 2000

// SendHangar opens «My hangar» on the website with the mods of the library that have a page there. The page asks before saving.
func (a *App) SendHangar() error {
	s, err := a.State()
	if err != nil {
		return err
	}
	var mods []core.HangarMod
	seen := map[string]bool{}
	for _, x := range s.Setups {
		if x.Files > 0 && a.entry(x.Catalog) != nil && !seen[x.Catalog] {
			seen[x.Catalog] = true
			mods = append(mods, core.HangarMod{ID: x.Catalog})
		}
	}
	for _, m := range s.Mods {
		if m.Page == nil || seen[m.Page.ID] {
			continue
		}
		seen[m.Page.ID] = true
		x := core.HangarMod{ID: m.Page.ID}
		if !m.Family {
			x.Version = m.Meta.Version
		}
		mods = append(mods, x)
	}
	u := hangarSite + "/hangar/#"
	if s.Config.Lang != "en" {
		u = hangarSite + "/es/hangar/#"
	}
	// &a=1 tells the page that it comes from here.
	link := u + core.WriteHangar(mods) + "&a=1"
	if len(link) > linkMax {
		for i := range mods {
			mods[i].Version = ""
		}
		link = u + core.WriteHangar(mods) + "&a=1"
	}
	if len(link) > linkMax {
		return errors.New("hangar-long")
	}
	a.OpenURL(link)
	return nil
}

// ReadHangar gives the mods of a link copied from «My hangar» on the website.
func (a *App) ReadHangar(text string) ([]core.HangarMod, error) {
	l, ok := core.ReadHangar(text)
	if !ok {
		return nil, errors.New("hangar-link")
	}
	return l, nil
}

// Arrive keeps a link the website has opened this program with, until the window asks for it. Nothing is installed by it.
func (a *App) Arrive(link string) {
	if _, ok := core.ReadHangar(link); !ok || !strings.HasPrefix(strings.ToLower(link), "modhangar:") {
		return
	}
	a.mu.Lock()
	a.link = link
	a.mu.Unlock()
	a.host.Emit("hangar", nil)
}

// TakeLink gives that link once.
func (a *App) TakeLink() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	l := a.link
	a.link = ""
	return l
}

func (a *App) OpenURL(u string) {
	if strings.HasPrefix(u, "https://") {
		a.host.OpenURL(u)
	}
}

// OpenFolder opens a mod of the library, or one of the folders of the settings.
func (a *App) OpenFolder(what string) error {
	c := a.eng.Config()
	p := map[string]string{"@saved": c.SavedDir, "@main": c.MainDir, "@libSaved": c.LibSaved, "@libMain": c.LibMain, "@backup": c.BackupDir}[what]
	if p == "" {
		p = a.eng.Folder(what)
	}
	if p == "" {
		return nil
	}
	return a.host.OpenPath(p)
}

func (a *App) PickFiles(title string) ([]string, error) {
	l, err := a.host.PickFiles(title)
	if l == nil {
		l = []string{}
	}
	return l, err
}
func (a *App) PickFolder(title, start string) (string, error) { return a.host.PickFolder(title, start) }

// ---------- installing ----------

func (a *App) entry(id string) *core.Entry {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cat.Get(id)
}

// stageFile unpacks a file. id is the mod it is for certain, if known; came, that it was found in Downloads.
func (a *App) stageFile(file, id string, came bool, version, own string) (*core.Proposal, error) {
	var hint core.Target
	page := a.entry(id)
	if page != nil {
		hint = page.Target()
	}
	s, err := a.eng.Stage(file, hint)
	if err != nil {
		if own != "" {
			os.RemoveAll(own)
		}
		return nil, err
	}
	p := s.Proposal()
	if p.Problem == "installer" && s.Own() {
		s.Drop()
		if own != "" {
			os.RemoveAll(own)
		}
		return nil, errors.New("own-app")
	}
	if version != "" {
		p.Version = version
	}
	mods := a.mods()
	brought := false // the player went for it to the website of its author
	if page == nil {
		installed := map[string][]string{}
		for _, m := range mods {
			if m.Page != nil {
				installed[m.Page.ID] = append(installed[m.Page.ID], m.IDs...)
			}
		}
		a.mu.Lock()
		var awaited []string
		if came && a.watch != nil {
			awaited = append(awaited, a.watch.ids...)
		}
		is, maybe := a.cat.Arrived(awaited, p.Name, p.IDs, installed)
		page = a.cat.Get(is)
		a.mu.Unlock()
		if p.Maybe = maybe; len(maybe) == 0 {
			if brought = a.arrived(is); !brought {
				p.NotIt = awaited
			}
		}
	}
	dress(p, page, mods)
	if brought {
		latest(p, page)
	}
	a.mu.Lock()
	a.stages[p.ID] = stage{s, own}
	a.mu.Unlock()
	return p, nil
}

func (a *App) mods() []modView {
	if st, err := a.State(); err == nil {
		return st.Mods
	}
	return nil
}

// dress gives a proposal its page, and finds what it would update in the library.
func dress(p *core.Proposal, page *core.Entry, mods []modView) {
	p.Existing, p.Patch = "", false
	if page != nil {
		p.Catalog = page.ID
		if !page.Family() {
			p.Name = core.CleanName(page.Name)
		}
		for i := range p.Parts {
			if x := &p.Parts[i]; x.Kind == "root" && !x.Sure {
				x.Target, x.Sure = page.Target(), true
			}
		}
	}
	for _, m := range mods {
		if m.Archive || m.Gone {
			continue
		}
		same := page != nil && m.Page != nil && m.Page.ID == page.ID && (!page.Family() || core.SharesID(m.IDs, p.IDs))
		if strings.EqualFold(m.Name, p.Name) || same {
			p.Existing, p.Patch = m.Name, core.IsPatch(p.File)
			break
		}
	}
}

// StageFile opens a zip, 7z, rar or folder and says where its files would go. Nothing is installed yet.
// came says that it was found in Downloads while some mod was awaited.
func (a *App) StageFile(file string, came bool) (*core.Proposal, error) {
	return a.stageFile(file, "", came, "", "")
}

// ItIs answers a proposal in doubt: it is that mod.
func (a *App) ItIs(stage, id string) (*core.Proposal, error) {
	a.mu.Lock()
	s, ok := a.stages[stage]
	a.mu.Unlock()
	if !ok {
		return nil, errors.New("no-mod|" + stage)
	}
	p := s.s.Proposal()
	p.Maybe = nil
	a.arrived(id)
	dress(p, a.entry(id), a.mods())
	latest(p, a.entry(id))
	return p, nil
}

// latest: a file just brought for a mod is of its last version, unless its name says another. What the mod says inside
// is no good for this: some authors forget to change it. The player sees it and can correct it.
func latest(p *core.Proposal, page *core.Entry) {
	if p.Version == "" && page != nil && page.Version != "" && !page.Family() && !p.Patch {
		p.Version, p.Guess = page.Version, true
	}
}

// StageArchive does the same with a zip that was already in the library, as OvGME keeps them.
func (a *App) StageArchive(mod string) (*core.Proposal, error) {
	p := a.eng.Folder(mod)
	if p == "" {
		return nil, errors.New("no-mod|" + mod)
	}
	return a.stageFile(p, "", false, "", "")
}

func (a *App) takeStage(id string) (stage, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	s, ok := a.stages[id]
	delete(a.stages, id)
	return s, ok
}

func (a *App) DropStage(id string) {
	if s, ok := a.takeStage(id); ok {
		s.s.Drop()
		if s.dir != "" {
			os.RemoveAll(s.dir)
		}
	}
}

type commitAsk struct {
	ID      string      `json:"id"`
	Name    string      `json:"name"`
	Version string      `json:"version"`
	Catalog string      `json:"catalog"`
	Replace string      `json:"replace"`
	Parts   []core.Part `json:"parts"`
}

// CommitStage puts it in the library.
func (a *App) CommitStage(c commitAsk) (string, error) {
	a.mu.Lock()
	s, ok := a.stages[c.ID]
	in := a.halfIn[c.ID]
	a.mu.Unlock()
	if !ok && in != "" {
		return in, a.eng.Enable(in)
	}
	if !ok {
		return "", errors.New("no-mod|" + c.Name)
	}
	name, err := a.eng.Commit(s.s, c.Name, c.Parts, core.Meta{Catalog: c.Catalog, Version: strings.TrimSpace(c.Version), File: filepath.Base(s.s.Proposal().File)}, c.Replace)
	if err == nil || name != "" {
		a.DropStage(c.ID)
	}
	if err != nil && name != "" {
		// It is in the library, but it could not be turned on again: that is all there is left to try.
		a.mu.Lock()
		a.halfIn = map[string]string{c.ID: name}
		a.mu.Unlock()
	}
	return name, err
}

// Files lists what the author has published on GitHub.
func (a *App) Files(id string) (*core.Release, error) {
	e := a.entry(id)
	if e == nil {
		return nil, errors.New("not-direct")
	}
	return core.LatestRelease(e.Download, e.Installer, e.Version)
}

// ---------- mods with their own installer ----------

func (a *App) awaitsProgram() bool {
	for _, id := range a.Waiting() {
		if e := a.entry(id); e != nil && e.Installer {
			return true
		}
	}
	return false
}

// WhichProgram guesses whose installer a program is, by its name.
func (a *App) WhichProgram(file string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cat.Match(strings.TrimSuffix(filepath.Base(file), filepath.Ext(file)), nil)
}

func (a *App) keep(file string, s *core.Staged, id, name, version string) (string, error) {
	if e := a.entry(id); e != nil {
		name = e.Name
	}
	n, err := a.eng.KeepSetup(file, s, id, name, version)
	if err == nil {
		a.arrived(id)
	}
	return n, err
}

// KeepProgram keeps an installer that is already on the computer. id is its mod, or "" if it has no page.
func (a *App) KeepProgram(file, id string) (string, error) {
	return a.keep(file, nil, id, strings.TrimSuffix(filepath.Base(file), filepath.Ext(file)), "")
}

// KeepStage does the same with a download already unpacked.
func (a *App) KeepStage(stage string) (string, error) {
	a.mu.Lock()
	s, ok := a.stages[stage]
	a.mu.Unlock()
	if !ok {
		return "", errors.New("no-mod|" + stage)
	}
	p := s.s.Proposal()
	n, err := a.keep(p.File, s.s, p.Catalog, p.Name, p.Version)
	a.DropStage(stage)
	return n, err
}

// FetchSetup downloads one of the files of Files and keeps it.
func (a *App) FetchSetup(id, version string, f core.Asset) (string, error) {
	file, err := a.download(f)
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(filepath.Dir(file))
	return a.keep(file, nil, id, id, version)
}

// OpenSetup opens the author's program. Windows shows its own warnings, as with any download.
// had says that the mod was already in DCS before the manager knew about it.
func (a *App) OpenSetup(name, exe string, had bool) error {
	var hints []string
	for _, s := range a.eng.Setups() {
		if e := a.entry(s.Catalog); s.Name == name && e != nil {
			for _, r := range e.Requires {
				hints = append(hints, r.Name)
			}
		}
	}
	p, dir, err := a.eng.SetupBegin(name, exe, had, hints)
	if err != nil {
		return err
	}
	if err := a.host.Start(p, "", dir); err != nil {
		a.eng.SetupCancel(name)
		return errors.New("setup-start")
	}
	return nil
}

// GiveSwitch gives its switch to a mod that is already in DCS, if the originals turn up.
func (a *App) GiveSwitch(name string) (core.SetupDone, error) {
	d, err := a.eng.GiveSwitch(name)
	return d, a.noteSwitch(name, d, err)
}

// EndSetup is called when the player is done with the program. installed: the mod is in DCS now.
func (a *App) EndSetup(name string, installed bool) (core.SetupDone, error) {
	d, err := a.eng.SetupEnd(name, installed)
	return d, a.noteSwitch(name, d, err)
}

func (a *App) noteSwitch(name string, d core.SetupDone, err error) error {
	if err != nil || !d.Switch {
		return err
	}
	for _, s := range a.eng.Setups() {
		if s.Name != d.Name {
			continue
		}
		v := s.Version
		// Those programs update themselves, so what they have just put is the latest one.
		if e := a.entry(s.Catalog); e != nil && e.Version != "" && d.Added+d.Changed > 0 {
			v = e.Version
		}
		err = a.eng.SetMeta(d.Name, func(m *core.Meta) { m.Catalog, m.Version, m.Installed = s.Catalog, v, time.Now() })
	}
	return err
}
func (a *App) ForgetSetup(name string) error { return a.eng.SetupForget(name) }
func (a *App) SetupFolder(name string) error {
	if p := a.eng.SetupFolder(name); p != "" {
		return a.host.OpenPath(p)
	}
	return nil
}

// InstallDirect downloads one of those files and stages it.
func (a *App) InstallDirect(id, version string, f core.Asset) (*core.Proposal, error) {
	file, err := a.download(f)
	if err != nil {
		return nil, err
	}
	return a.stageFile(file, id, false, version, filepath.Dir(file))
}

func (a *App) download(f core.Asset) (string, error) {
	return a.cancellable(func(ctx context.Context) (string, error) { return a.eng.Download(ctx, f) })
}

func (a *App) cancellable(do func(context.Context) (string, error)) (string, error) {
	ctx, cancel := context.WithCancel(context.Background())
	a.mu.Lock()
	if a.cancel != nil {
		a.mu.Unlock()
		cancel()
		return "", errors.New("busy")
	}
	a.cancel = cancel
	a.mu.Unlock()
	defer func() {
		cancel()
		a.mu.Lock()
		a.cancel = nil
		a.mu.Unlock()
	}()
	return do(ctx)
}

func (a *App) CancelDownload() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cancel != nil {
		a.cancel()
	}
}

// ---------- downloads made in the browser ----------

type watching struct {
	ids  []string
	last time.Time // when the last one was added
	stop chan struct{}
}

// GoDownload opens the author's page and waits for the file to land in the Downloads folder. Several can be awaited at once.
func (a *App) GoDownload(id string) {
	e := a.entry(id)
	if e == nil {
		return
	}
	a.OpenURL(e.Download)
	dir := a.eng.Config().Downloads
	if dir == "" {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.watch == nil {
		a.watch = &watching{stop: make(chan struct{})}
		go a.wait(a.watch, dir, namesIn(dir))
	}
	a.watch.last = time.Now()
	for _, x := range a.watch.ids {
		if x == id {
			return
		}
	}
	a.watch.ids = append(a.watch.ids, id)
}

func namesIn(dir string) map[string]bool {
	m := map[string]bool{}
	list, _ := os.ReadDir(dir)
	for _, d := range list {
		m[d.Name()] = true
	}
	return m
}

// arrived takes a mod out of the awaited ones, and says whether it was among them.
func (a *App) arrived(id string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.watch == nil {
		return false
	}
	for i, x := range a.watch.ids {
		if x == id {
			a.watch.ids = append(append([]string{}, a.watch.ids[:i]...), a.watch.ids[i+1:]...)
			if len(a.watch.ids) == 0 {
				close(a.watch.stop)
				a.watch = nil
			}
			return true
		}
	}
	return false
}

func (a *App) StopWaiting() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.watch != nil {
		close(a.watch.stop)
		a.watch = nil
	}
}

// Waiting lists the mods whose download is awaited.
func (a *App) Waiting() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.watch == nil {
		return []string{}
	}
	return append([]string{}, a.watch.ids...)
}

func (a *App) wait(w *watching, dir string, before map[string]bool) {
	sizes := map[string]int64{}
	tick := time.NewTicker(1500 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-w.stop:
			return
		case <-tick.C:
		}
		a.mu.Lock()
		over := time.Since(w.last) > 3*time.Hour
		a.mu.Unlock()
		if over {
			a.StopWaiting()
			a.host.Emit("waiting-over", nil)
			return
		}
		list, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, d := range list {
			if before[d.Name()] || d.IsDir() || core.IsOwn(d.Name()) || !(core.IsArchive(d.Name()) || (core.IsProgram(d.Name()) && a.awaitsProgram())) {
				continue
			}
			st, err := d.Info()
			if err != nil || st.Size() == 0 {
				continue
			}
			// Finished when it has stopped growing and nobody else has it open for writing.
			last, ok := sizes[d.Name()]
			sizes[d.Name()] = st.Size()
			if !ok || last != st.Size() || downloading(list, d.Name()) {
				continue
			}
			f, err := os.Open(filepath.Join(dir, d.Name()))
			if err != nil {
				continue
			}
			f.Close()
			before[d.Name()] = true
			a.host.Emit("downloaded", map[string]string{"file": filepath.Join(dir, d.Name())})
		}
	}
}

// downloading: Firefox writes «x.zip» empty and «x.zip.part» beside it.
func downloading(list []os.DirEntry, name string) bool {
	for _, d := range list {
		n := strings.ToLower(d.Name())
		if strings.HasPrefix(n, strings.ToLower(strings.TrimSuffix(name, filepath.Ext(name)))) && (strings.HasSuffix(n, ".part") || strings.HasSuffix(n, ".crdownload")) {
			return true
		}
	}
	return false
}
