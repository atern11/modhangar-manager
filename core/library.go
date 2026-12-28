package core

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Mod is one entry of the library. The same folder name in both libraries is one mod with two parts.
type Mod struct {
	Name      string   `json:"name"`
	Targets   []Target `json:"targets"`
	On        bool     `json:"on"`
	Half      bool     `json:"half"` // a job cut short
	Files     int      `json:"files"`
	Size      int64    `json:"size"`
	Meta      Meta     `json:"meta"`
	IDs       []string `json:"ids"` // self_ID of its entry.lua files
	Kinds     []string `json:"kinds"`
	Elsewhere bool     `json:"elsewhere"` // off here, but its files are already in DCS
	Order     int      `json:"order"`
	Clashes   []Clash  `json:"clashes"`
	Archive   bool     `json:"archive"` // still a zip in the library
	Skins     bool     `json:"skins"`   // a pack of skins and nothing else
	Gone      bool     `json:"gone"`    // on, but no longer in the library
}

// Clash is another mod that is on and changes some of the same files.
type Clash struct {
	Mod   string `json:"mod"`
	Files int    `json:"files"`
	Wins  bool   `json:"wins"` // the other one wins
}

type scanned struct {
	name  string // of its folder
	files []FileRec
	size  int64
	ids   []string
	vers  string
}

var (
	selfRe    = regexp.MustCompile(`(?m)^\s*(?:local\s+)?self_ID\s*=\s*(?:"([^"]*)"|'([^']*)')`)
	declareRe = regexp.MustCompile(`declare_plugin\(\s*(?:"([^"]*)"|'([^']*)')`)
	versRe    = regexp.MustCompile(`(?m)^\s*version\s*=\s*(?:"([^"]*)"|'([^']*)')`)
	numRe     = regexp.MustCompile(`(?i)(?:^|[^a-z0-9.])v?(\d+(?:\.\d+)+[a-z]?)`)
)

func firstGroup(m [][]byte) string {
	for _, g := range m[1:] {
		if len(g) > 0 {
			return string(g)
		}
	}
	return ""
}

func readEntry(p string) (id, version string) {
	st, err := os.Stat(p)
	if err != nil || st.Size() > 1<<20 {
		return
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return
	}
	if m := selfRe.FindSubmatch(b); m != nil {
		id = firstGroup(m)
	} else if m := declareRe.FindSubmatch(b); m != nil {
		id = firstGroup(m)
	}
	if m := versRe.FindSubmatch(b); m != nil {
		version = firstGroup(m)
	}
	return
}

func scan(root string) (s scanned, err error) {
	s.name = filepath.Base(root)
	s.files, err = modFiles(root)
	for _, f := range s.files {
		s.size += f.Size
		if parts := strings.Split(f.Path, "/"); len(parts) <= 4 && strings.EqualFold(parts[len(parts)-1], "entry.lua") {
			id, v := readEntry(osPath(root, f.Path))
			if id != "" {
				s.ids = append(s.ids, id)
			}
			if s.vers == "" {
				s.vers = v
			}
		}
	}
	return
}

// VersionIn reads a version number out of a file name, such as «A-4E-C-v2.3.zip».
func VersionIn(name string) string {
	if m := numRe.FindStringSubmatch(name); m != nil {
		return m[1]
	}
	return ""
}

var archiveExt = map[string]bool{".zip": true, ".7z": true, ".rar": true, ".ozp": true}

// IsArchive says whether the manager can open this kind of file.
func IsArchive(p string) bool { return archiveExt[strings.ToLower(filepath.Ext(p))] }

// Library lists every mod with its state.
func (e *Engine) Library() ([]Mod, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	by := map[string]*Mod{}
	scans := map[string]map[Target]scanned{}
	for _, t := range Targets {
		lib := e.cfg.Lib(t)
		if lib == "" {
			continue
		}
		list, err := os.ReadDir(lib)
		if err != nil {
			if notExist(err) {
				continue
			}
			return nil, wrapIO(err)
		}
		for _, d := range list {
			name := d.Name()
			if strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") {
				continue
			}
			isD := d.IsDir()
			if !isD && !IsArchive(name) {
				continue
			}
			k := nameKey(name)
			m := by[k]
			if m == nil {
				m = &Mod{Name: name, Archive: !isD, IDs: []string{}, Kinds: []string{}, Clashes: []Clash{}}
				by[k], scans[k] = m, map[Target]scanned{}
			}
			m.Targets = append(m.Targets, t)
			if !isD {
				if st, err := d.Info(); err == nil {
					m.Size += st.Size()
				}
				continue
			}
			s, err := scan(filepath.Join(lib, name))
			if err != nil {
				continue
			}
			scans[k][t] = s
			m.Skins = onlySkins(s.files) && (len(m.Targets) == 1 || m.Skins)
			m.Files += len(s.files)
			m.Size += s.size
			m.IDs = append(m.IDs, s.ids...)
			if m.Meta.Version == "" {
				m.Meta.Version = s.vers
			}
		}
	}
	for i, l := range e.st.Layers {
		k := nameKey(l.Mod)
		m := by[k]
		if m == nil {
			m = &Mod{Name: l.Mod, Gone: true, Files: len(l.Files), Targets: []Target{l.Target}, IDs: []string{}, Kinds: []string{}, Clashes: []Clash{}}
			by[k] = m
		}
		m.On, m.Order = true, i+1
		if l.Status != stActive {
			m.Half = true
		}
		found := map[string]*Clash{}
		var order []string
		for j, x := range e.st.Layers {
			if x == l || x.Target != l.Target || nameKey(x.Mod) == nameKey(l.Mod) {
				continue
			}
			n := 0
			for _, f := range l.Files {
				if _, ok := x.find(keyOf(f.Path)); ok {
					n++
				}
			}
			if n > 0 {
				found[x.Mod] = &Clash{x.Mod, n, j > i}
				order = append(order, x.Mod)
			}
		}
		for _, n := range order {
			m.Clashes = append(m.Clashes, *found[n])
		}
	}
	out := make([]Mod, 0, len(by))
	for k, m := range by {
		kinds := map[string]bool{}
		for t, s := range scans[k] {
			for _, f := range s.files {
				if x := kindOf(t, f.Path); x != "" {
					kinds[x] = true
				}
				if _, _, _, ok := skinPath(f.Path); ok {
					kinds["liveries"] = true
				}
			}
		}
		for x := range kinds {
			m.Kinds = append(m.Kinds, x)
		}
		sort.Strings(m.Kinds)
		if meta := e.st.Meta[k]; meta != nil {
			v := m.Meta.Version
			m.Meta = *meta
			if m.Meta.Version == "" {
				m.Meta.Version = v
			}
		}
		if !m.On && !m.Archive {
			m.Elsewhere = e.elsewhere(scans[k])
		}
		out = append(out, *m)
	}
	sort.Slice(out, func(i, j int) bool { return nameKey(out[i].Name) < nameKey(out[j].Name) })
	return out, nil
}

// elsewhere: every file of the mod is already in DCS and no mod of ours put it there. Another manager, or a copy by hand.
func (e *Engine) elsewhere(parts map[Target]scanned) bool {
	type pair struct {
		mod, dcs string
		r        FileRec
		st       os.FileInfo
	}
	var look []pair
	for t, s := range parts {
		dest := e.cfg.Dest(t)
		if dest == "" {
			return false
		}
		for _, f := range s.files {
			st := stat(osPath(dest, f.Path))
			if st == nil || st.Size() != f.Size {
				return false
			}
			if l, _ := e.owner(t, keyOf(f.Path), nil); l != nil {
				return false
			}
			look = append(look, pair{osPath(filepath.Join(e.cfg.Lib(t), s.name), f.Path), osPath(dest, f.Path), f, st})
		}
	}
	// The same size is not the same file: a mod can change a file of DCS without making it any longer.
	for _, p := range look {
		if !e.alike(p.mod, p.dcs, p.r, p.st) {
			return false
		}
	}
	return len(look) > 0
}

type likeness struct {
	size, mod, dcs int64 // the dates, to look again when one of them changes
	yes            bool
}

// alike compares two files of the same size by their start, middle and end. The answer is kept: the list is painted often.
func (e *Engine) alike(mod, dcs string, r FileRec, st os.FileInfo) bool {
	key, now := mod+"|"+dcs, likeness{size: r.Size, mod: r.MTime, dcs: st.ModTime().UnixNano()}
	if old, ok := e.likes[key]; ok && old.size == now.size && old.mod == now.mod && old.dcs == now.dcs {
		return old.yes
	}
	now.yes = sameSample(mod, dcs, r.Size)
	if e.likes == nil {
		e.likes = map[string]likeness{}
	}
	e.likes[key] = now
	return now.yes
}

func sameSample(a, b string, size int64) bool {
	const part = 64 << 10
	if size <= 3*part {
		return sameContent(a, b)
	}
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
	p, q := make([]byte, part), make([]byte, part)
	for _, at := range []int64{0, (size - part) / 2, size - part} {
		if _, err := x.ReadAt(p, at); err != nil {
			return false
		}
		if _, err := y.ReadAt(q, at); err != nil || !bytes.Equal(p, q) {
			return false
		}
	}
	return true
}

func kindOf(t Target, rel string) string {
	p := strings.Split(strings.ToLower(rel), "/")
	switch {
	case len(p) > 2 && p[0] == "mods":
		return "mods/" + p[1]
	case p[0] == "liveries" || strings.HasPrefix(strings.ToLower(rel), "bazar/liveries/"):
		return "liveries"
	case p[0] == "kneeboard", p[0] == "missions", p[0] == "scripts", p[0] == "sounds":
		return p[0]
	}
	return ""
}

// Plan is what switching a mod on would do, to warn before doing it.
type Plan struct {
	Clashes   []Clash `json:"clashes"`
	Replaces  int     `json:"replaces"` // files of DCS or of the player that will be kept aside
	ExportLua bool    `json:"exportLua"`
	Main      bool    `json:"main"`
	Elsewhere bool    `json:"elsewhere"`
	Setups    []Clash `json:"setups"` // files that an author's installer has put
}

func (e *Engine) PlanFor(mod string) (Plan, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	p := Plan{Clashes: []Clash{}, Setups: []Clash{}}
	theirs := map[string]string{}
	for _, s := range e.st.Setups {
		for _, f := range s.Files {
			theirs[string(f.Target)+keyOf(f.Path)] = s.Name
		}
	}
	taken := map[string]int{}
	count := map[string]int{}
	parts := map[Target]scanned{}
	for _, t := range e.partsOf(mod) {
		s, err := scan(filepath.Join(e.cfg.Lib(t), mod))
		if err != nil {
			return p, wrapIO(err)
		}
		s.files = withoutSkins(s.files, e.skinOff(mod, t))
		parts[t] = s
		if t == Main {
			p.Main = true
		}
		for _, f := range s.files {
			if n := theirs[string(t)+keyOf(f.Path)]; n != "" {
				taken[n]++
			}
			if l, _ := e.owner(t, keyOf(f.Path), nil); l != nil {
				if nameKey(l.Mod) != nameKey(mod) {
					count[l.Mod]++
				}
			} else if exists(osPath(e.cfg.Dest(t), f.Path)) {
				p.Replaces++
				if t == Saved && strings.EqualFold(f.Path, "scripts/export.lua") {
					p.ExportLua = true
				}
			}
		}
	}
	p.Elsewhere = e.elsewhere(parts)
	for _, s := range e.st.Setups {
		if n := taken[s.Name]; n > 0 {
			p.Setups = append(p.Setups, Clash{Mod: s.Name, Files: n})
		}
	}
	for _, l := range e.st.Layers {
		if n := count[l.Mod]; n > 0 {
			p.Clashes = append(p.Clashes, Clash{Mod: l.Mod, Files: n})
			delete(count, l.Mod)
		}
	}
	return p, nil
}

// SetMeta notes which mod of Modhangar this is, or which version.
func (e *Engine) SetMeta(mod string, change func(*Meta)) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	m := e.st.Meta[nameKey(mod)]
	if m == nil {
		m = &Meta{}
		e.st.Meta[nameKey(mod)] = m
	}
	change(m)
	return e.save()
}

// Delete sends a mod of the library to the Recycle Bin. It has to be off.
func (e *Engine) Delete(mod string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.hunting(); err != nil {
		return err
	}
	for _, t := range Targets {
		if e.layer(mod, t) != nil {
			return fail("still-on", mod)
		}
	}
	own := e.setup(mod)
	if own != nil && own.Switch && (own.Open || !e.swaps(own)) {
		return fail("setup-own", mod)
	}
	if !validName(mod) {
		return fail("no-mod", mod)
	}
	for _, t := range Targets {
		if lib := e.cfg.Lib(t); lib != "" {
			if p := filepath.Join(lib, mod); exists(p) {
				if err := recycle(p); err != nil {
					return err
				}
			}
		}
	}
	if own != nil && own.Switch {
		// A version whose update never got in: what is left is the installer of the new one.
		own.Switch, own.SwitchDCS, own.In = false, "", ""
	}
	delete(e.st.Meta, nameKey(mod))
	e.st.Online = without(e.st.Online, mod)
	for i := range e.st.Groups {
		e.st.Groups[i].Mods = append([]string{}, without(e.st.Groups[i].Mods, mod)...)
	}
	for _, t := range Targets {
		e.setSkinOff(mod, t, nil)
	}
	return e.save()
}

func (e *Engine) Folder(mod string) string {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, t := range Targets {
		if lib := e.cfg.Lib(t); lib != "" && validName(mod) && exists(filepath.Join(lib, mod)) {
			return filepath.Join(lib, mod)
		}
	}
	return ""
}

// DCS returns the installed version, and the one seen the last time when it has changed.
func (e *Engine) DCS() (now, before string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	now, before = e.dcsVersion(), e.st.DCSSeen
	if before == "" && now != "" {
		e.st.DCSSeen = now
		e.save()
		before = now
	}
	return
}

func (e *Engine) AckDCS() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.st.DCSSeen = e.dcsVersion()
	return e.save()
}

// Loose is a mod put by hand in Saved Games, outside the manager.
type Loose struct {
	Path string `json:"path"` // Mods/aircraft/X
	Name string `json:"name"`
	ID   string `json:"id"`
	Size int64  `json:"size"`
	// How many skins it brings.
	Skins int `json:"skins"`
}

// LooseMods finds the ones copied by hand.
func (e *Engine) LooseMods() []Loose {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := []Loose{}
	for _, l := range e.loose() {
		if !e.bySetup(l.Path) {
			out = append(out, l)
		}
	}
	return out
}

// bySetup says whether an author's installer has put that folder of Saved Games: it is not one copied by hand.
func (e *Engine) bySetup(rel string) bool {
	pre := keyOf(rel) + "/"
	for _, s := range e.st.Setups {
		for _, f := range s.Files {
			if f.New && f.Target == Saved && strings.HasPrefix(keyOf(f.Path), pre) {
				return true
			}
		}
	}
	return false
}

func (e *Engine) loose() []Loose {
	out := []Loose{}
	mods := filepath.Join(e.cfg.SavedDir, "Mods")
	kinds, _ := os.ReadDir(mods)
	for _, k := range kinds {
		list, _ := os.ReadDir(filepath.Join(mods, k.Name()))
		for _, d := range list {
			dir := filepath.Join(mods, k.Name(), d.Name())
			entry := filepath.Join(dir, "entry.lua")
			rel := "Mods/" + k.Name() + "/" + d.Name()
			if !exists(entry) || e.owns(Saved, rel) {
				continue
			}
			id, _ := readEntry(entry)
			l := Loose{Path: rel, Name: d.Name(), ID: id}
			files, _ := modFilesAll(dir)
			for i := range files {
				l.Size += files[i].Size
				files[i].Path = rel + "/" + files[i].Path
			}
			l.Skins = len(skinDirs(files))
			out = append(out, l)
		}
	}
	return out
}

func (e *Engine) owns(t Target, dir string) bool {
	pre := keyOf(dir) + "/"
	for _, l := range e.st.Layers {
		if l.Target == t {
			for _, f := range l.Files {
				if strings.HasPrefix(keyOf(f.Path), pre) {
					return true
				}
			}
		}
	}
	return false
}

// Adopt copies a mod put by hand into the library and takes charge of it. What is in DCS is not touched.
func (e *Engine) Adopt(rel string) (string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.hunting(); err != nil {
		return "", err
	}
	src := osPath(e.cfg.SavedDir, rel)
	if !inside(filepath.Join(e.cfg.SavedDir, "Mods"), src) || !exists(filepath.Join(src, "entry.lua")) || e.owns(Saved, rel) {
		return "", fail("no-mod", rel)
	}
	name := filepath.Base(src)
	lib := filepath.Join(e.cfg.LibSaved, name)
	if exists(lib) {
		return "", fail("name-taken", name)
	}
	size := dirSize(src)
	if err := needRoom(e.cfg.LibSaved, size); err != nil {
		return "", err
	}
	tmp := filepath.Join(e.cfg.LibSaved, "_tmp-"+randomTag())
	defer os.RemoveAll(tmp)
	files, err := modFilesAll(src)
	if err != nil {
		return "", wrapIO(err)
	}
	var did int64
	l := &Layer{Mod: name, Target: Saved, Status: stActive, At: time.Now(), DCS: e.dcsVersion(), Dirs: []string{rel}}
	for _, f := range files {
		full := rel + "/" + f.Path
		if err := copyFile(osPath(src, f.Path), osPath(tmp, full), func(n int64) {
			did += n
			if size > 0 {
				e.prog("adopt", name, float64(did)/float64(size))
			}
		}); err != nil {
			return "", wrapIO(err)
		}
		l.Files = append(l.Files, FileRec{full, f.Size, f.MTime})
	}
	seen := map[string]bool{}
	for _, f := range l.Files {
		for d := filepath.ToSlash(filepath.Dir(f.Path)); len(d) > len(rel) && !seen[d]; d = filepath.ToSlash(filepath.Dir(d)) {
			seen[d] = true
			l.Dirs = append(l.Dirs, d)
		}
	}
	if err := moveDir(tmp, lib); err != nil {
		return "", wrapIO(err)
	}
	e.st.Layers = append(e.st.Layers, l)
	return name, e.save()
}

// modFilesAll is modFiles without leaving out the read-me files.
func modFilesAll(root string) ([]FileRec, error) {
	list, err := modFiles(root)
	if err != nil {
		return nil, err
	}
	top, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	have := map[string]bool{}
	for _, f := range list {
		have[f.Path] = true
	}
	for _, d := range top {
		if d.Type().IsRegular() && !have[d.Name()] {
			if st, err := d.Info(); err == nil {
				list = append(list, FileRec{d.Name(), st.Size(), st.ModTime().Unix()})
			}
		}
	}
	return list, nil
}

var badName = regexp.MustCompile(`[<>:"/\\|?*\x00-\x1f]`)

func validName(n string) bool {
	return n != "" && n != "." && n != ".." && !badName.MatchString(n) && strings.TrimRight(n, ". ") == n
}

// CleanName turns anything into a valid folder name.
func CleanName(n string) string {
	n = strings.TrimSpace(badName.ReplaceAllString(n, " "))
	n = strings.Join(strings.Fields(n), " ")
	n = strings.TrimLeft(strings.TrimRight(n, ". "), "._ ")
	if r := []rune(n); len(r) > 80 {
		n = strings.TrimRight(string(r[:80]), ". ")
	}
	switch strings.ToUpper(n) {
	case "", "CON", "PRN", "AUX", "NUL", "COM1", "LPT1":
		n = "Mod " + n
	}
	return strings.TrimSpace(n)
}
