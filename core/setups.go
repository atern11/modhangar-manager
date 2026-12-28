package core

import (
	"bytes"
	"encoding/gob"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Setup is a mod that its author's own program or script puts in DCS. The manager keeps that program, opens it when the
// player asks, and compares DCS before and after to know which files are its own. If it also has the originals of what
// that program changed, the mod gets a switch like any other.
type Setup struct {
	Name    string      `json:"name"`
	Catalog string      `json:"catalog,omitempty"`
	Version string      `json:"version,omitempty"` // of what was downloaded; many update themselves later
	Dir     string      `json:"dir"`
	Exe     string      `json:"exe,omitempty"` // the program last opened, inside Dir
	In      string      `json:"in,omitempty"`  // the folder of the installer that put what there is now: an update has another one
	Files   []SetupFile `json:"files"`
	Open    bool        `json:"open,omitempty"` // opened, and the player has not said they are done
	DCS     string      `json:"dcs,omitempty"`  // version of DCS when it was opened

	Seen  bool        `json:"seen,omitempty"`  // it has been opened and closed at least once
	Dirty bool        `json:"dirty,omitempty"` // it was already in DCS, so what is there may not be the original
	Known []SetupFile `json:"known,omitempty"` // files of DCS it has ever changed: a copy is kept before opening it
	// It is also a mod of the library, with its switch: the original of everything it changed is in the backups.
	Switch    bool   `json:"switch,omitempty"`
	SwitchDCS string `json:"switchDcs,omitempty"`
	Kept      string `json:"kept,omitempty"` // version of DCS of the originals in keptDir
	Part      bool   `json:"part,omitempty"` // it has changed more since, without a known original: see Files
}

// SetupFile is a file it has put or changed.
type SetupFile struct {
	Target Target `json:"t"`
	FileRec
	New bool  `json:"n,omitempty"`
	Was int64 `json:"w,omitempty"` // size of the file it changed
}

// SetupView is a setup as the window shows it.
type SetupView struct {
	Name     string   `json:"name"`
	Catalog  string   `json:"catalog"`
	Version  string   `json:"version"`
	Exe      string   `json:"exe"`
	Programs []string `json:"programs"` // what can be opened, the likeliest first
	Open     bool     `json:"open"`
	Seen     bool     `json:"seen"`
	Dirty    bool     `json:"dirty"`
	Switch   bool     `json:"switch"`
	On       bool     `json:"on"`
	Part     bool     `json:"part"`
	Another  bool     `json:"another"` // its installer is of another version than what is in DCS
	Swaps    bool     `json:"swaps"`   // and opening it switches the one before off
	Stale    bool     `json:"stale"`   // DCS has been updated since: its files are for the old one
	Files    int      `json:"files"`
	Main     int      `json:"main"`   // how many of them are in the game folder
	Damage   Damage   `json:"damage"` // what DCS or something else has done to them since
}

// SetupDone is what a program did while it was open.
type SetupDone struct {
	Added   int    `json:"added"`
	Changed int    `json:"changed"`
	Removed int    `json:"removed"` // files of its own that are gone, or are DCS's again
	Name    string `json:"name"`    // as it is called from now on
	Files   int    `json:"files"`
	Missing int    `json:"missing"` // changed files whose original is not known
	Bad     int    `json:"bad"`     // files of DCS that could not be put back
	Unsure  bool   `json:"unsure"`  // taken out, but DCS was never seen without it
	Clash   bool   `json:"clash"`   // it has changed files of another mod that is on
	Switch  bool   `json:"switch"`
	Before  bool   `json:"before"` // the new version is not in, but the one before is still in the library, off
}

var programExt = map[string]bool{".exe": true, ".msi": true, ".bat": true, ".cmd": true}

// IsProgram says whether a download is an installer by itself.
func IsProgram(p string) bool {
	x := strings.ToLower(filepath.Ext(p))
	return x == ".exe" || x == ".msi"
}

var ownName = regexp.MustCompile(`(?i)^modhangar[ _-]?manager\b.*\.(exe|zip|7z|rar)$`)

// IsOwn says whether a file is this very program, as it is downloaded: it is not a mod.
func IsOwn(p string) bool { return ownName.MatchString(filepath.Base(p)) }

func (e *Engine) setup(name string) *Setup {
	for _, s := range e.st.Setups {
		if nameKey(s.Name) == nameKey(name) {
			return s
		}
	}
	return nil
}

func (e *Engine) openSetup() *Setup {
	for _, s := range e.st.Setups {
		if s.Open {
			return s
		}
	}
	return nil
}

func (e *Engine) photoPath() string { return filepath.Join(e.dir, "before-setup.bin") }

// KeepSetup files a download away: a program, an archive with one inside, or what Stage has already unpacked.
// The folder of an earlier download is never touched, because some installers keep there what they need to uninstall.
func (e *Engine) KeepSetup(file string, s *Staged, catalog, name, version string) (string, error) {
	c := e.Config()
	if s == nil && IsOwn(file) {
		return "", fail("own-app")
	}
	name = CleanName(name)
	root := filepath.Join(filepath.Dir(c.LibSaved), "Instaladores")
	if err := os.MkdirAll(root, 0o755); err != nil {
		return "", wrapIO(err)
	}
	base := name
	if version != "" {
		base = CleanName(name + " " + version)
	}
	dir := filepath.Join(root, base)
	for i := 2; exists(dir); i++ {
		dir = filepath.Join(root, base+" ("+strconv.Itoa(i)+")")
	}
	err := func() error {
		switch {
		case s != nil:
			return moveDir(filepath.Join(s.dir, "x"), dir)
		case IsProgram(file):
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return err
			}
			return copyFile(file, filepath.Join(dir, filepath.Base(file)), nil)
		}
		return Unpack(file, dir, func(d float64) { e.prog("read", filepath.Base(file), d) })
	}()
	if err != nil {
		os.RemoveAll(dir)
		return "", wrapIO(err)
	}
	list := programs(dir, name)
	if len(list) == 0 {
		os.RemoveAll(dir)
		return "", fail("setup-none")
	}
	for _, p := range list {
		// They come from the internet: Windows must check them as if the browser had downloaded them.
		markWeb(osPath(dir, p))
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	x := e.setup(name)
	for _, o := range e.st.Setups {
		if catalog != "" && o.Catalog == catalog {
			x = o
		}
	}
	if x == nil {
		x = &Setup{Name: name, Files: []SetupFile{}}
		e.st.Setups = append(e.st.Setups, x)
	}
	if x.In == "" && (x.Switch || len(x.Files) > 0) {
		x.In = x.Dir
	}
	x.Catalog, x.Version, x.Dir, x.Exe = catalog, version, dir, ""
	return x.Name, e.save()
}

// programs lists what can be opened in the folder of a setup, the likeliest first.
func programs(dir, name string) []string {
	type found struct {
		rel   string
		score int
	}
	var list []found
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(dir, p)
		rel = filepath.ToSlash(rel)
		deep := strings.Count(rel, "/")
		if d.IsDir() {
			if deep >= 3 {
				return filepath.SkipDir
			}
			return nil
		}
		low := strings.ToLower(d.Name())
		if !d.Type().IsRegular() || !programExt[filepath.Ext(low)] {
			return nil
		}
		n := found{rel, -2 * deep}
		if strings.Contains(low, "install") || strings.Contains(low, "setup") {
			n.score += 4
		}
		if strings.Contains(low, "unins") {
			n.score -= 5
		}
		if a, b := norm(strings.TrimSuffix(low, filepath.Ext(low))), norm(name); a != "" && (strings.Contains(a, b) || strings.Contains(b, a)) {
			n.score += 3
		}
		list = append(list, n)
		return nil
	})
	sort.SliceStable(list, func(i, j int) bool { return list[i].score > list[j].score })
	out := []string{}
	for i := 0; i < len(list) && i < 12; i++ {
		out = append(out, list[i].rel)
	}
	return out
}

func (e *Engine) Setups() []SetupView {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := []SetupView{}
	for _, s := range e.st.Setups {
		v := SetupView{Name: s.Name, Catalog: s.Catalog, Version: s.Version, Exe: s.Exe, Open: s.Open, Files: len(s.Files), Programs: programs(s.Dir, s.Name),
			Swaps: e.swaps(s), Another: s.another(), Seen: s.Seen, Dirty: s.Dirty, Switch: s.Switch, Part: s.Part, On: s.Switch && e.layerAny(s.Name), Stale: e.stale(s)}
		for _, l := range e.st.Layers {
			if s.Switch && nameKey(l.Mod) == nameKey(s.Name) {
				v.Files += len(l.Files)
				if l.Target == Main {
					v.Main += len(l.Files)
				}
			}
		}
		for _, f := range s.Files {
			if f.Target == Main {
				v.Main++
			}
			if s.Open || !isDir(e.cfg.Dest(f.Target)) {
				continue
			}
			if st := stat(osPath(e.cfg.Dest(f.Target), f.Path)); st == nil {
				v.Damage.Missing++
			} else if f.Target == Main && !same(st, f.FileRec) {
				v.Damage.Changed++
			}
		}
		out = append(out, v)
	}
	return out
}

// photo is the size and the date of every file of DCS that an installer could touch.
type photo map[Target]map[string]FileRec

// dirs are the folders that had something inside.
func (p photo) dirs() map[Target]map[string]bool {
	out := map[Target]map[string]bool{}
	for t, m := range p {
		out[t] = map[string]bool{}
		for k := range m {
			for d := path.Dir(k); d != "." && !out[t][d]; d = path.Dir(d) {
				out[t][d] = true
			}
		}
	}
	return out
}

// What DCS and its updater write on their own is left out.
var photoSkip = map[Target]map[string]bool{Main: {"logs": true, "temp": true}}
var photoOnly = map[string]bool{"mods": true, "scripts": true, "liveries": true, "sounds": true, "kneeboard": true}

func (e *Engine) photograph(name string) (photo, error) {
	out := photo{}
	n := 0
	for _, t := range Targets {
		root := e.cfg.Dest(t)
		if root == "" {
			continue
		}
		m := map[string]FileRec{}
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				if p == root {
					return err
				}
				return nil
			}
			rel, _ := filepath.Rel(root, p)
			rel = filepath.ToSlash(rel)
			if d.IsDir() {
				if low := strings.ToLower(rel); rel != "." && !strings.Contains(rel, "/") && (photoSkip[t][low] || (t == Main && strings.HasPrefix(low, "_")) || (t == Saved && !photoOnly[low])) {
					return filepath.SkipDir
				}
				return nil
			}
			if !d.Type().IsRegular() || (t == Saved && !strings.Contains(rel, "/")) {
				return nil
			}
			if st, err := d.Info(); err == nil {
				m[keyOf(rel)] = FileRec{Path: rel, Size: st.Size(), MTime: st.ModTime().Unix()}
			}
			if n++; n%2000 == 0 {
				e.prog("photo", name, 0)
			}
			return nil
		})
		if err != nil {
			return nil, wrapIO(err)
		}
		out[t] = m
	}
	return out, nil
}

// aircraftOf are the folders in Mods/aircraft that these mods change, for the ones whose page doesn't make it clear.
var aircraftOf = map[string]string{"f-16v-pobit": "f16c", "f-14bu-hmd": "f14", "f-4e-modern-avionics": "f4e", "edward-mosquito": "mosquito", "sls-collar": "mig29"}

// likely lists the files of DCS that the program may change, so that a copy is kept before it does: the aircraft it is
// for, the scripts of the game, and whatever it has changed before. hints are the names of the modules the mod needs.
func (e *Engine) likely(s *Setup, ph photo, hints []string) (sure, maybe []SetupFile) {
	mine := map[string]bool{}
	for _, x := range s.Files {
		mine[string(x.Target)+keyOf(x.Path)] = true
	}
	for _, l := range e.st.Layers {
		if s.Switch && nameKey(l.Mod) == nameKey(s.Name) {
			for _, f := range l.Files {
				mine[string(l.Target)+keyOf(f.Path)] = true
			}
		}
	}
	known := map[string]bool{}
	for _, k := range s.Known {
		known[string(k.Target)+keyOf(k.Path)] = true
	}
	own := aircraftOf[s.Catalog]
	isIts := func(dir string) bool {
		n := norm(dir)
		if len(n) < 3 {
			return false
		}
		if own != "" && strings.HasPrefix(n, own) {
			return true
		}
		for _, h := range hints {
			if strings.HasPrefix(strings.TrimPrefix(norm(h), "dcs"), n) {
				return true
			}
		}
		return false
	}
	its := map[string]bool{}
	for t, m := range ph {
		for k, f := range m {
			id := string(t) + k
			if mine[id] {
				continue
			}
			x := SetupFile{Target: t, FileRec: f}
			if known[id] {
				sure = append(sure, x)
				continue
			}
			if t != Main {
				continue
			}
			p := strings.Split(k, "/")
			if len(p) > 3 && p[0] == "mods" && p[1] == "aircraft" && !leaveOut[p[3]] {
				yes, seen := its[p[2]]
				if !seen {
					yes = isIts(p[2])
					its[p[2]] = yes
				}
				if yes {
					maybe = append(maybe, x)
				}
			} else if p[0] == "coremods" && len(p) > 3 && p[1] == "aircraft" && !leaveOut[p[3]] && isIts(p[2]) {
				maybe = append(maybe, x)
			} else if strings.HasPrefix(k, "bazar/shaders/") || (p[0] == "coremods" || p[0] == "scripts" || p[0] == "config" || p[0] == "missioneditor") && strings.HasSuffix(k, ".lua") {
				maybe = append(maybe, x)
			}
		}
	}
	return
}

var leaveOut = map[string]bool{"liveries": true, "doc": true, "missions": true}

func (e *Engine) copiesDir() string { return filepath.Join(e.cfg.BackupDir, "_antes") }
func (e *Engine) copyOf(t Target, key string) string {
	return osPath(filepath.Join(e.copiesDir(), string(t)), key)
}

// keepOriginals copies those files. Without room for all, only the ones it has changed before.
func (e *Engine) keepOriginals(s *Setup, ph photo, hints []string) error {
	os.RemoveAll(e.copiesDir())
	sure, maybe := e.likely(s, ph, hints)
	sum := func(l []SetupFile) (n int64) {
		for _, f := range l {
			n += f.Size
		}
		return
	}
	list := append(append([]SetupFile{}, sure...), maybe...)
	if free, ok := freeSpace(e.cfg.BackupDir); ok && free < 2*uint64(sum(list))+1<<30 {
		if list = sure; free < 2*uint64(sum(sure))+1<<30 {
			list = nil
		}
	}
	total, did := sum(list), int64(0)
	for _, f := range list {
		if err := copyFile(osPath(e.cfg.Dest(f.Target), f.Path), e.copyOf(f.Target, keyOf(f.Path)), func(n int64) {
			did += n
			e.prog("originals", s.Name, float64(did)/float64(total+1))
		}); err != nil {
			os.RemoveAll(e.copiesDir())
			return wrapIO(err)
		}
	}
	return nil
}

// another: what is in DCS was put by the installer of another version. The one of now knows nothing of those files and
// expects the ones of DCS, so the mod has to be off, just the opposite of when it is the same installer.
func (s *Setup) another() bool {
	return s.In != "" && s.In != s.Dir && (s.Switch || len(s.Files) > 0)
}

// swaps: it is another version, and the one before can be switched off.
func (e *Engine) swaps(s *Setup) bool { return s.another() && s.Switch && !s.Part && !e.stale(s) }

func (e *Engine) stale(s *Setup) bool { return s.Switch && s.SwitchDCS != e.dcsVersion() }

// SetupBegin notes how DCS is, keeps copies of what the program may change, and gives the program to open. had says that
// the mod was already in DCS when the manager first heard of it. Until SetupEnd nothing else can change the mods.
func (e *Engine) SetupBegin(name, exe string, had bool, hints []string) (program, dir string, err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.hunting(); err != nil {
		return "", "", err
	}
	if err := e.checkFree(); err != nil {
		return "", "", err
	}
	s := e.setup(name)
	if s == nil {
		return "", "", fail("no-mod", name)
	}
	ok := false
	for _, p := range programs(s.Dir, s.Name) {
		ok = ok || p == exe
	}
	if !ok {
		return "", "", fail("setup-none")
	}
	if e.swaps(s) {
		if err := e.disable(s.Name); err != nil {
			return "", "", err
		}
	} else if s.Switch && !e.layerAny(s.Name) && !e.stale(s) {
		// Its program expects to find its files.
		return "", "", fail("setup-off", s.Name)
	}
	if (had && !s.Seen) || (!s.Switch && len(s.Files) > 0 && s.DCS != e.dcsVersion()) || (e.stale(s) && e.layerAny(s.Name)) {
		s.Dirty = true
	}
	ph, err := e.photograph(s.Name)
	if err != nil {
		return "", "", err
	}
	f, err := os.Create(e.photoPath())
	if err != nil {
		return "", "", wrapIO(err)
	}
	err = gob.NewEncoder(f).Encode(ph)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", "", wrapIO(err)
	}
	if err := e.keepOriginals(s, ph, hints); err != nil {
		return "", "", err
	}
	s.Exe, s.Open, s.DCS = exe, true, e.dcsVersion()
	if err := e.save(); err != nil {
		s.Open = false
		return "", "", err
	}
	p := osPath(s.Dir, exe)
	return p, filepath.Dir(p), nil
}

func (e *Engine) setupClosed(s *Setup) error {
	s.Open = false
	os.Remove(e.photoPath())
	os.RemoveAll(e.copiesDir())
	return e.save()
}

// SetupCancel is for a program that could not be opened.
func (e *Engine) SetupCancel(name string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if s := e.setup(name); s != nil {
		return e.setupClosed(s)
	}
	return nil
}

func sameContent(a, b string) bool {
	x, err := os.Open(a)
	if err != nil {
		return false
	}
	defer x.Close()
	y, err := os.Open(b)
	if err != nil {
		return false
	}
	defer y.Close()
	p, q := make([]byte, 1<<18), make([]byte, 1<<18)
	for {
		n, e1 := io.ReadFull(x, p)
		m, e2 := io.ReadFull(y, q)
		if n != m || !bytes.Equal(p[:n], q[:m]) {
			return false
		}
		if e1 != nil || e2 != nil {
			return e1 == e2 && (e1 == io.EOF || e1 == io.ErrUnexpectedEOF)
		}
	}
}

// SetupEnd looks at DCS again: what is new or different is of the program that was open. installed is the player's word
// on whether the mod is in DCS now. If the original of everything it changed is known, the mod becomes one of the library,
// with its switch.
func (e *Engine) SetupEnd(name string, installed bool) (SetupDone, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	var d SetupDone
	s := e.setup(name)
	if s == nil || !s.Open {
		return d, nil
	}
	if err := e.checkFree(); err != nil {
		return d, err
	}
	lost := func(code string) (SetupDone, error) {
		s.Dirty = true
		if err := e.setupClosed(s); err != nil {
			return d, err
		}
		return d, fail(code, s.Name)
	}
	before := photo{}
	f, err := os.Open(e.photoPath())
	if err == nil {
		err = gob.NewDecoder(f).Decode(&before)
		f.Close()
	}
	if err != nil {
		return lost("setup-lost")
	}
	// An update of DCS in between changes thousands of files, and there is no telling whose is each.
	if s.DCS != e.dcsVersion() {
		return lost("setup-dcs")
	}
	now, err := e.photograph(s.Name)
	if err != nil {
		return d, err
	}

	layered := map[Target]*Layer{}
	mine := map[Target]map[string]SetupFile{Saved: {}, Main: {}}
	for _, x := range s.Files {
		mine[x.Target][keyOf(x.Path)] = x
	}
	for _, t := range Targets {
		if l := e.layer(s.Name, t); s.Switch && l != nil {
			layered[t] = l
			for _, f := range l.Files {
				_, had := e.st.Originals[t][keyOf(f.Path)]
				mine[t][keyOf(f.Path)] = SetupFile{Target: t, FileRec: f, New: !had}
			}
		}
	}
	wasOn := len(layered) > 0
	knew := map[string]bool{}
	for _, k := range s.Known {
		knew[string(k.Target)+keyOf(k.Path)] = true
	}
	know := func(t Target, p string) {
		if id := string(t) + keyOf(p); !knew[id] {
			knew[id] = true
			s.Known = append(s.Known, SetupFile{Target: t, FileRec: FileRec{Path: p}})
		}
	}
	// A file of DCS that it has deleted: there is no way to say that in a mod, so it has no switch.
	erased := 0
	var moved []SetupFile // everything that is not as it was before
	for t, was := range before {
		is := now[t]
		if is == nil {
			continue
		}
		for k, n := range is {
			o, had := was[k]
			if had && o.Size == n.Size && o.MTime == n.MTime {
				continue
			}
			x, known := mine[t][k]
			if had {
				moved = append(moved, SetupFile{Target: t, FileRec: o})
			}
			switch {
			case known:
				x.FileRec = n
				d.Changed++
			case had:
				x = SetupFile{Target: t, FileRec: n, Was: o.Size}
				d.Changed++
			default:
				x = SetupFile{Target: t, FileRec: n, New: true}
				d.Added++
			}
			mine[t][k] = x
		}
		for k, o := range was {
			if _, ok := is[k]; ok {
				continue
			}
			d.Removed++
			moved = append(moved, SetupFile{Target: t, FileRec: o})
			if x, known := mine[t][k]; !known || !x.New {
				erased++
			}
			delete(mine[t], k)
		}
	}
	s.Seen = true
	d.Name = s.Name
	swap := !wasOn && e.swaps(s)
	touched := d.Added+d.Changed+d.Removed > 0
	if wasOn && d.Added+d.Changed+d.Removed == 0 && installed {
		for _, l := range layered {
			d.Files += len(l.Files)
		}
		d.Switch = !s.Part
		return d, e.setupClosed(s)
	}

	if !installed {
		return d, e.setupGone(s, wasOn, mine, moved, know, &d)
	}

	// Whose original is known? One of: already in the backups, copied by us or by its author, or none.
	author := e.authorCopies(s)
	backed := map[string]bool{}
	from := map[string]string{}
	clash := false
	type spot struct {
		t Target
		k string
	}
	back := map[spot]bool{} // as they were, by its own program
	for t, m := range mine {
		for k, x := range m {
			if l, _ := e.owner(t, k, nil); l != nil && nameKey(l.Mod) != nameKey(s.Name) {
				clash = true
			}
			if x.New {
				continue
			}
			know(t, x.Path)
			id, orig := string(t)+k, ""
			if _, ok := e.st.Originals[t][k]; ok && layered[t] != nil && exists(e.backup(t, k)) {
				backed[id], orig = true, e.backup(t, k)
			} else if orig = e.original(s, x, author); orig != "" {
				from[id] = orig
			}
			if orig == "" {
				d.Missing++
				continue
			}
			// Put back as it was, by its own program.
			if st := stat(orig); st != nil && st.Size() == x.Size && sameContent(orig, osPath(e.cfg.Dest(t), x.Path)) {
				back[spot{t, k}] = true
				delete(m, k)
			}
		}
	}
	for _, m := range mine {
		d.Files += len(m)
	}
	// Only once the rest is done: until then the backups are the proof that those files are of DCS.
	settle := func() {
		for b := range back {
			if backed[string(b.t)+b.k] {
				removeFile(e.backup(b.t, b.k))
				delete(e.st.Originals[b.t], b.k)
			}
		}
	}
	if d.Files > 0 && d.Missing == 0 && erased == 0 && !clash && !s.Dirty {
		if err := e.settleSwitch(s, mine, before.dirs(), from); err != nil {
			return d, err
		}
		settle()
		d.Name, d.Switch, s.In = s.Name, true, s.Dir
		return d, e.setupClosed(s)
	}
	d.Missing += erased
	d.Clash = clash
	if !s.Dirty {
		e.keep(s, from, mine)
	}
	if swap && d.Files > 0 {
		// The new version has no switch, and the one before can't be put on top of it.
		if err := e.dropCopy(s); err != nil {
			return d, err
		}
		s.Switch, s.SwitchDCS = false, ""
	}
	if wasOn {
		// The part that already had a switch goes on being a mod, but can't be switched off by halves.
		for t, l := range layered {
			var keep []FileRec
			for _, f := range l.Files {
				k := keyOf(f.Path)
				if back[spot{t, k}] {
					continue
				}
				if x, ok := mine[t][k]; ok {
					f = x.FileRec
					delete(mine[t], k)
				}
				// Also the ones it has deleted: their originals are still in the backups.
				keep = append(keep, f)
			}
			l.Files, l.idx = keep, nil
		}
		s.Part = true
		settle()
	}
	s.setFiles(mine)
	if touched {
		s.In = s.Dir
	}
	return d, e.setupClosed(s)
}

// freeName: a mod of the library with the same name is another one, and stays as it is.
func (e *Engine) freeName(name string) string {
	taken := func(n string) bool {
		for _, t := range Targets {
			if exists(filepath.Join(e.cfg.Lib(t), n)) {
				return true
			}
		}
		return e.layerAny(n)
	}
	n := name
	for i := 2; taken(n); i++ {
		n = name + " (" + strconv.Itoa(i) + ")"
	}
	return n
}

func (s *Setup) setFiles(mine map[Target]map[string]SetupFile) {
	s.Files = []SetupFile{}
	for _, t := range Targets {
		for _, x := range mine[t] {
			s.Files = append(s.Files, x)
		}
	}
	sort.Slice(s.Files, func(i, j int) bool {
		a, b := s.Files[i], s.Files[j]
		return a.Target < b.Target || (a.Target == b.Target && a.Path < b.Path)
	})
}

// capture copies to the library what the program has put in DCS, and takes note of it as a mod that is on.
func (e *Engine) capture(s *Setup, mine map[Target]map[string]SetupFile, had map[Target]map[string]bool, from map[string]string) error {
	var total, did int64
	for _, m := range mine {
		for _, x := range m {
			total += x.Size
		}
	}
	tmp := map[Target]string{}
	defer func() {
		for _, p := range tmp {
			os.RemoveAll(p)
		}
	}()
	layers := map[Target]*Layer{}
	for _, t := range Targets {
		if len(mine[t]) == 0 {
			continue
		}
		if err := needRoom(e.cfg.Lib(t), total); err != nil {
			return err
		}
		tmp[t] = filepath.Join(e.cfg.Lib(t), "_tmp-"+randomTag())
		l := &Layer{Mod: s.Name, Target: t, Status: stActive, At: time.Now(), DCS: e.dcsVersion()}
		if old := e.layer(s.Name, t); old != nil {
			l.Dirs = append([]string{}, old.Dirs...)
			// What the player had left off, like some of its skins, is only in the library.
			was, err := modFilesAll(filepath.Join(e.cfg.Lib(t), s.Name))
			if err != nil && !notExist(err) {
				return wrapIO(err)
			}
			for _, f := range was {
				if _, on := old.find(keyOf(f.Path)); !on {
					if err := copyFile(osPath(filepath.Join(e.cfg.Lib(t), s.Name), f.Path), osPath(tmp[t], f.Path), nil); err != nil {
						return wrapIO(err)
					}
				}
			}
		}
		dirs := map[string]bool{}
		for _, d := range l.Dirs {
			dirs[keyOf(d)] = true
		}
		for _, x := range mine[t] {
			if err := copyFile(osPath(e.cfg.Dest(t), x.Path), osPath(tmp[t], x.Path), func(n int64) {
				did += n
				e.prog("adopt", s.Name, float64(did)/float64(total+1))
			}); err != nil {
				return wrapIO(err)
			}
			l.Files = append(l.Files, x.FileRec)
		}
		sort.Slice(l.Files, func(i, j int) bool { return keyOf(l.Files[i].Path) < keyOf(l.Files[j].Path) })
		for _, x := range mine[t] {
			for d := path.Dir(x.Path); d != "."; d = path.Dir(d) {
				if k := keyOf(d); !dirs[k] && !had[t][k] {
					dirs[k] = true
					l.Dirs = append(l.Dirs, d)
				}
			}
		}
		layers[t] = l
	}
	var room int64
	for _, c := range from {
		if st := stat(c); st != nil {
			room += st.Size()
		}
	}
	if err := needRoom(e.cfg.BackupDir, room); err != nil {
		return err
	}
	// The mod is copied. Now it takes its place, and the originals go to the backups.
	for _, t := range Targets {
		lib := filepath.Join(e.cfg.Lib(t), s.Name)
		if exists(lib) {
			if err := os.RemoveAll(lib); err != nil {
				return wrapIO(err)
			}
		}
		if tmp[t] != "" {
			if err := moveDir(tmp[t], lib); err != nil {
				return wrapIO(err)
			}
		}
		for k, x := range mine[t] {
			c := from[string(t)+k]
			if x.New || c == "" {
				continue
			}
			st := stat(c)
			if st == nil {
				continue
			}
			if b := e.backup(t, k); exists(b) {
				if err := rename(b, b+".old-"+time.Now().Format("20060102-150405")); err != nil {
					return wrapIO(err)
				}
			}
			// A copy, so that it can be done again if it is cut short.
			if err := copyFile(c, e.backup(t, k), nil); err != nil {
				return wrapIO(err)
			}
			e.st.Originals[t][k] = FileRec{Path: x.Path, Size: st.Size(), MTime: st.ModTime().Unix()}
		}
		var rest []*Layer
		done := false
		for _, o := range e.st.Layers {
			if o.Target == t && nameKey(o.Mod) == nameKey(s.Name) {
				if layers[t] != nil {
					rest, done = append(rest, layers[t]), true
				}
				continue
			}
			rest = append(rest, o)
		}
		if layers[t] != nil && !done {
			rest = append(rest, layers[t])
		}
		e.st.Layers = rest
	}
	return nil
}

// setupGone: its own program has taken the mod out. What it changes is remembered, for a copy to be kept the next time.
func (e *Engine) setupGone(s *Setup, wasOn bool, mine map[Target]map[string]SetupFile, moved []SetupFile, know func(Target, string), d *SetupDone) error {
	for _, m := range mine {
		for _, x := range m {
			if !x.New {
				know(x.Target, x.Path)
			}
		}
	}
	for _, x := range moved {
		know(x.Target, x.Path)
	}
	d.Unsure = s.Dirty
	if wasOn {
		// Our copies are the exact files of this DCS; its own may be from an older one.
		if !e.stale(s) {
			for _, l := range e.st.Layers {
				if nameKey(l.Mod) != nameKey(s.Name) {
					continue
				}
				for _, f := range l.Files {
					k := keyOf(f.Path)
					if _, ok := e.st.Originals[l.Target][k]; ok && !e.covered(l, k) && exists(e.backup(l.Target, k)) {
						if err := copyFile(e.backup(l.Target, k), osPath(e.cfg.Dest(l.Target), f.Path), nil); err != nil {
							return wrapIO(err)
						}
					}
				}
			}
		}
		// What it left behind goes.
		if err := e.disable(s.Name); err != nil {
			return err
		}
	} else if s.Switch {
		// It was off, so DCS was as it should be: anything the program has «put back» is older than what was there.
		for _, x := range moved {
			k := keyOf(x.Path)
			if exists(e.copyOf(x.Target, k)) {
				if err := copyFile(e.copyOf(x.Target, k), osPath(e.cfg.Dest(x.Target), x.Path), nil); err != nil {
					return wrapIO(err)
				}
			} else {
				d.Bad++
			}
		}
	}
	if !wasOn && e.swaps(s) {
		// The new version did not get in. The one before is still in the library, off.
		d.Before = true
		return e.setupClosed(s)
	}
	if s.Switch {
		if err := e.dropCopy(s); err != nil {
			return err
		}
	}
	os.RemoveAll(e.keptDir(s))
	s.Kept, s.In = "", ""
	s.Files, s.Switch, s.Part, s.Dirty, s.SwitchDCS = []SetupFile{}, false, false, false, ""
	return e.setupClosed(s)
}

// dropCopy takes its copy out of the library.
func (e *Engine) dropCopy(s *Setup) error {
	for _, t := range Targets {
		if p := filepath.Join(e.cfg.Lib(t), s.Name); exists(p) {
			if err := os.RemoveAll(p); err != nil {
				return wrapIO(err)
			}
		}
	}
	delete(e.st.Meta, nameKey(s.Name))
	return nil
}

// SetupForget stops following it. Its installer goes to the recycle bin only if nothing of it is left in DCS.
func (e *Engine) SetupForget(name string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	s := e.setup(name)
	if s == nil {
		return nil
	}
	if s.Open {
		return fail("setup-open", s.Name)
	}
	if s.Switch {
		return fail("setup-own", s.Name)
	}
	if len(s.Files) == 0 && isDir(s.Dir) {
		if err := recycle(s.Dir); err != nil {
			return err
		}
	}
	for i, x := range e.st.Setups {
		if x == s {
			e.st.Setups = append(e.st.Setups[:i:i], e.st.Setups[i+1:]...)
			break
		}
	}
	return e.save()
}

func (e *Engine) SetupFolder(name string) string {
	e.mu.Lock()
	defer e.mu.Unlock()
	if s := e.setup(name); s != nil && isDir(s.Dir) {
		return s.Dir
	}
	return ""
}
