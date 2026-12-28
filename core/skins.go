package core

import (
	"archive/zip"
	"bytes"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// LoosePack is the library folder where skins that were copied by hand end up when the manager takes charge of them.
const LoosePack = "Mis skins"

// Skin is one paint scheme: a folder (or a zip) inside Liveries\<aircraft>.
type Skin struct {
	ID        string   `json:"id"`
	Mod       string   `json:"mod"` // "" when it was put in DCS by hand
	Target    Target   `json:"target"`
	Path      string   `json:"path"`
	Unit      string   `json:"unit"`
	Folder    string   `json:"folder"`
	Name      string   `json:"name"`
	Countries []string `json:"countries"`
	Files     int      `json:"files"`
	Size      int64    `json:"size"`
	On        bool     `json:"on"`
	UsedBy    []string `json:"usedBy"`    // skins that are on and borrow its textures
	Elsewhere bool     `json:"elsewhere"` // off here, but the same files are already in DCS
	refs      []string
}

func skinID(mod string, t Target, p string) string { return mod + "|" + string(t) + "|" + p }

// skinPath returns the skin a file belongs to: «Liveries/F-14B/VF-103/x.dds» gives «Liveries/F-14B/VF-103». Some packs keep
// their Liveries folder inside Mods\tech\<pack>.
func skinPath(rel string) (dir, unit, folder string, ok bool) {
	p := strings.Split(rel, "/")
	for i := 0; i+2 < len(p); i++ {
		if !strings.EqualFold(p[i], "Liveries") {
			continue
		}
		if i+3 == len(p) && !strings.EqualFold(path.Ext(p[i+2]), ".zip") {
			return // a stray file beside the skins
		}
		return strings.Join(p[:i+3], "/"), p[i+1], p[i+2], true
	}
	return
}

var (
	luaComment  = regexp.MustCompile(`(?s)--\[\[.*?\]\]|--[^\n]*`)
	skinNameRe  = regexp.MustCompile(`(?m)^\s*name\s*=\s*(?:"([^"\n]*)"|'([^'\n]*)'|\[\[([^\]]*)\]\])`)
	countriesRe = regexp.MustCompile(`(?s)(?:^|\n)\s*countries\s*=\s*\{(.*?)\}`)
	quotedRe    = regexp.MustCompile(`"([^"]*)"|'([^']*)'`)
	borrowRe    = regexp.MustCompile(`((?:\.\.[/\\]+)+)([^/\\"'\].]+[^/\\"'\]]*)[/\\]+(?:([^/\\"'\]]+)[/\\])?`)
)

type skinInfo struct {
	name      string
	countries []string
	refs      []string
}

func parseSkin(b []byte) (s skinInfo) {
	s.countries = []string{}
	b = luaComment.ReplaceAll(bytes.ReplaceAll(b, []byte("\r"), nil), nil)
	if m := skinNameRe.FindSubmatch(b); m != nil {
		s.name = strings.TrimSpace(strings.ToValidUTF8(firstGroup(m), ""))
	}
	if m := countriesRe.FindSubmatch(b); m != nil {
		for _, q := range quotedRe.FindAllSubmatch(m[1], -1) {
			if c := firstGroup(q); c != "" {
				s.countries = append(s.countries, c)
			}
		}
	}
	seen := map[string]bool{}
	for _, m := range borrowRe.FindAllSubmatch(b, -1) {
		n := "|" + strings.ToLower(string(m[2])) // ../Other skin/
		if strings.Count(string(m[1]), "..") > 1 {
			n = strings.ToLower(string(m[2]) + "|" + string(m[3])) // ../../Other aircraft/Its skin/
		}
		if !seen[n] {
			seen[n] = true
			s.refs = append(s.refs, n)
		}
	}
	return
}

type skinCache struct {
	mu sync.Mutex
	m  map[string]struct {
		rec  FileRec
		info skinInfo
	}
}

var skinsRead = skinCache{m: map[string]struct {
	rec  FileRec
	info skinInfo
}{}}

// readSkin reads a description.lua, or the one inside a zipped skin, and remembers it while the file doesn't change.
func readSkin(p string) (skinInfo, bool) {
	st := stat(p)
	if st == nil {
		return skinInfo{}, false
	}
	skinsRead.mu.Lock()
	defer skinsRead.mu.Unlock()
	if c, ok := skinsRead.m[p]; ok && same(st, c.rec) {
		return c.info, true
	}
	var b []byte
	if strings.EqualFold(filepath.Ext(p), ".zip") {
		z, err := zip.OpenReader(p)
		if err != nil {
			return skinInfo{}, false
		}
		defer z.Close()
		for _, f := range z.File {
			if strings.EqualFold(path.Base(strings.ReplaceAll(f.Name, `\`, "/")), "description.lua") {
				if r, err := f.Open(); err == nil {
					b, _ = io.ReadAll(io.LimitReader(r, 1<<20))
					r.Close()
				}
				break
			}
		}
		if b == nil {
			return skinInfo{}, false
		}
	} else if st.Size() < 1<<20 {
		b, _ = os.ReadFile(p)
	}
	info := parseSkin(b)
	skinsRead.m[p] = struct {
		rec  FileRec
		info skinInfo
	}{FileRec{Size: st.Size(), MTime: st.ModTime().Unix()}, info}
	return info, true
}

// skinsIn groups the files under root into skins. A folder with no description.lua is not one: packs use them for shared textures.
func skinsIn(root, mod string, t Target, files []FileRec) []*Skin {
	by := map[string]*Skin{}
	desc := map[string]string{}
	var order []string
	for _, f := range files {
		dir, unit, folder, ok := skinPath(f.Path)
		if !ok {
			continue
		}
		k := keyOf(dir)
		s := by[k]
		if s == nil {
			s = &Skin{ID: skinID(mod, t, dir), Mod: mod, Target: t, Path: dir, Unit: unit, Folder: folder, Countries: []string{}, UsedBy: []string{}}
			by[k] = s
			order = append(order, k)
		}
		s.Files++
		s.Size += f.Size
		if rest := strings.TrimPrefix(keyOf(f.Path), k); rest == "/description.lua" || rest == "" {
			desc[k] = f.Path
		}
	}
	var out []*Skin
	for _, k := range order {
		s := by[k]
		if desc[k] == "" {
			continue
		}
		info, ok := readSkin(osPath(root, desc[k]))
		if !ok {
			continue
		}
		s.Name, s.Countries, s.refs = info.name, info.countries, info.refs
		if s.Name == "" {
			s.Name = strings.TrimSuffix(s.Folder, ".zip")
		}
		out = append(out, s)
	}
	return out
}

// skinDirs lists the folders and zips among the files that are skins, and not shared textures.
func skinDirs(files []FileRec) map[string]bool {
	m := map[string]bool{}
	for _, f := range files {
		if dir, _, _, ok := skinPath(f.Path); ok {
			if rest := strings.TrimPrefix(keyOf(f.Path), keyOf(dir)); rest == "/description.lua" || rest == "" {
				m[keyOf(dir)] = true
			}
		}
	}
	return m
}

// onlySkins says whether a mod is a pack of skins and nothing else worth its own switch.
func onlySkins(files []FileRec) bool {
	some := false
	for _, f := range files {
		if _, _, _, ok := skinPath(f.Path); ok {
			some = true
			continue
		}
		low := strings.ToLower(f.Path)
		if strings.Contains("/"+low, "/liveries/") || path.Base(low) == "entry.lua" || looseDocs[path.Ext(low)] || strings.Contains(low, "/theme/") || strings.Contains(low, "/skins/") {
			continue
		}
		return false
	}
	return some
}

// Skins lists every skin of the library and the ones put in Saved Games by hand. The skins of an aircraft mod that is off stay out:
// without the aircraft they are nothing.
func (e *Engine) Skins() ([]*Skin, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.skins()
}

func (e *Engine) skins() ([]*Skin, error) {
	out := []*Skin{}
	for _, t := range Targets {
		lib := e.cfg.Lib(t)
		if lib == "" {
			continue
		}
		list, err := os.ReadDir(lib)
		if err != nil && !notExist(err) {
			return nil, wrapIO(err)
		}
		for _, d := range list {
			if !d.IsDir() || strings.HasPrefix(d.Name(), ".") || strings.HasPrefix(d.Name(), "_") {
				continue
			}
			files, err := modFiles(filepath.Join(lib, d.Name()))
			if err != nil {
				continue
			}
			if e.layer(d.Name(), t) == nil && !onlySkins(files) {
				continue
			}
			mine := skinsIn(filepath.Join(lib, d.Name()), d.Name(), t, files)
			on := e.dirsOn(d.Name(), t)
			for _, s := range mine {
				s.On = on[keyOf(s.Path)]
			}
			out = append(out, mine...)
		}
	}
	// The same skin in the library and in DCS, put there by another manager: one entry, not two.
	byPath := map[string]*Skin{}
	for _, s := range out {
		if s.Target == Saved && !s.On {
			byPath[keyOf(s.Path)] = s
		}
	}
	for _, s := range e.looseSkins() {
		if o := byPath[keyOf(s.Path)]; o != nil && o.Files == s.Files && o.Size == s.Size {
			o.Elsewhere = true
		} else {
			out = append(out, s)
		}
	}
	for _, s := range out {
		for _, o := range borrowed(s, out) {
			if s.On {
				o.UsedBy = append(o.UsedBy, s.Name)
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out, nil
}

// borrowed lists the skins whose textures s uses.
func borrowed(s *Skin, all []*Skin) (out []*Skin) {
	for _, r := range s.refs {
		unit, folder, _ := strings.Cut(r, "|")
		if unit == "" {
			unit = s.Unit
		}
		for _, o := range all {
			if o != s && strings.EqualFold(o.Unit, unit) && strings.EqualFold(strings.TrimSuffix(strings.ToLower(o.Folder), ".zip"), folder) {
				out = append(out, o)
			}
		}
	}
	return
}

// dirsOn: the skins of a mod that are in DCS now.
func (e *Engine) dirsOn(mod string, t Target) map[string]bool {
	on := map[string]bool{}
	for _, l := range e.st.Layers {
		if l.Target == t && nameKey(l.Mod) == nameKey(mod) {
			for _, f := range l.Files {
				if dir, _, _, ok := skinPath(f.Path); ok {
					on[keyOf(dir)] = true
				}
			}
		}
	}
	return on
}

func (e *Engine) looseSkins() []*Skin {
	root := filepath.Join(e.cfg.SavedDir, "Liveries")
	var files []FileRec
	units, _ := os.ReadDir(root)
	for _, u := range units {
		list, _ := os.ReadDir(filepath.Join(root, u.Name()))
		for _, d := range list {
			rel := "Liveries/" + u.Name() + "/" + d.Name()
			if d.IsDir() {
				if !exists(findFold(osPath(e.cfg.SavedDir, rel), "description.lua")) || e.owns(Saved, rel) {
					continue
				}
				list, err := modFilesAll(osPath(e.cfg.SavedDir, rel))
				if err != nil {
					continue
				}
				for _, f := range list {
					files = append(files, FileRec{rel + "/" + f.Path, f.Size, f.MTime})
				}
			} else if strings.EqualFold(filepath.Ext(rel), ".zip") {
				if l, _ := e.owner(Saved, keyOf(rel), nil); l == nil {
					if st, err := d.Info(); err == nil {
						files = append(files, FileRec{rel, st.Size(), st.ModTime().Unix()})
					}
				}
			}
		}
	}
	out := skinsIn(e.cfg.SavedDir, "", Saved, files)
	for _, s := range out {
		s.On = true
	}
	return out
}

// ---------- which ones are switched off inside a pack that is on ----------

func (e *Engine) offKey(mod string, t Target) string { return nameKey(mod) + "|" + string(t) }

func (e *Engine) skinOff(mod string, t Target) map[string]bool {
	m := map[string]bool{}
	for _, p := range e.st.SkinsOff[e.offKey(mod, t)] {
		m[p] = true
	}
	return m
}

func (e *Engine) setSkinOff(mod string, t Target, off map[string]bool) {
	if e.st.SkinsOff == nil {
		e.st.SkinsOff = map[string][]string{}
	}
	var list []string
	for p := range off {
		list = append(list, p)
	}
	sort.Strings(list)
	if len(list) == 0 {
		delete(e.st.SkinsOff, e.offKey(mod, t))
	} else {
		e.st.SkinsOff[e.offKey(mod, t)] = list
	}
}

func withoutSkins(files []FileRec, off map[string]bool) []FileRec {
	if len(off) == 0 {
		return files
	}
	var out []FileRec
	for _, f := range files {
		if dir, _, _, ok := skinPath(f.Path); !ok || !off[keyOf(dir)] {
			out = append(out, f)
		}
	}
	return out
}

// wanted lists what switching a mod on should put in DCS: everything but the skins the player has switched off in it.
func (e *Engine) wanted(mod string, t Target) ([]FileRec, error) {
	list := modFiles
	if s := e.setup(mod); s != nil && s.Switch {
		list = modFilesAll // exactly what its installer had put
	}
	all, err := list(filepath.Join(e.cfg.Lib(t), mod))
	if err != nil {
		return nil, err
	}
	return withoutSkins(all, e.skinOff(mod, t)), nil
}

// freshStart: switching on a pack with every one of its skins off means wanting them all.
func (e *Engine) freshStart(mod string) error {
	changed := false
	for _, t := range e.partsOf(mod) {
		off := e.skinOff(mod, t)
		if len(off) == 0 {
			continue
		}
		all, err := modFiles(filepath.Join(e.cfg.Lib(t), mod))
		if err != nil {
			return wrapIO(err)
		}
		left := !onlySkins(all) // an aircraft with its skins off is still an aircraft
		for d := range skinDirs(all) {
			left = left || !off[d]
		}
		if !left {
			e.setSkinOff(mod, t, nil)
			changed = true
		}
	}
	if changed {
		return e.save()
	}
	return nil
}

// SetSkins switches some skins on or off, leaving the rest of their packs alone.
func (e *Engine) SetSkins(ids []string, on bool) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.hunting(); err != nil {
		return err
	}
	return e.setSkins(ids, on)
}

func (e *Engine) setSkins(ids []string, on bool) error {
	if err := e.checkFree(); err != nil {
		return err
	}
	all, err := e.skins()
	if err != nil {
		return err
	}
	ask := map[string]bool{}
	for _, id := range ids {
		ask[id] = true
	}
	if on {
		// A skin that borrows textures from another of its pack brings that one along, or it would be seen with holes.
		for more := true; more; {
			more = false
			for _, s := range all {
				if !ask[s.ID] {
					continue
				}
				for _, o := range borrowed(s, all) {
					if o.Mod == s.Mod && !o.On && !ask[o.ID] {
						ask[o.ID], more = true, true
					}
				}
			}
		}
	}
	type pack struct {
		mod string
		t   Target
	}
	picked := map[pack]map[string]bool{}
	var order []pack
	for _, s := range all {
		if !ask[s.ID] || s.On == on {
			continue
		}
		if s.Mod == "" {
			// Put by hand, so it is on: to switch it off, it moves to the library.
			if err := e.stow(s); err != nil {
				return wrapIO(err)
			}
			continue
		}
		p := pack{s.Mod, s.Target}
		if picked[p] == nil {
			picked[p] = map[string]bool{}
			order = append(order, p)
		}
		picked[p][keyOf(s.Path)] = true
	}
	for _, p := range order {
		if on {
			err = e.skinsOn(p.mod, p.t, picked[p], all)
		} else {
			err = e.skinsOff(p.mod, p.t, picked[p])
		}
		if err != nil {
			return wrapIO(err)
		}
	}
	return nil
}

func (e *Engine) skinsOn(mod string, t Target, pick map[string]bool, all []*Skin) error {
	before := e.skinOff(mod, t)
	off := map[string]bool{}
	if !e.layerAny(mod) {
		// The pack was off: only these, not the whole pack.
		for _, s := range all {
			if s.Mod == mod && s.Target == t && !pick[keyOf(s.Path)] {
				off[keyOf(s.Path)] = true
			}
		}
		e.setSkinOff(mod, t, off)
		if err := e.enable(mod); err != nil {
			e.setSkinOff(mod, t, before)
			e.save()
			return err
		}
		return nil
	}
	for k := range before {
		if !pick[k] {
			off[k] = true
		}
	}
	files, err := modFiles(filepath.Join(e.cfg.Lib(t), mod))
	if err != nil {
		return err
	}
	have := e.dirsOn(mod, t)
	var add []FileRec
	for _, f := range files {
		if dir, _, _, ok := skinPath(f.Path); ok && pick[keyOf(dir)] && !have[keyOf(dir)] {
			add = append(add, f)
		}
	}
	if len(add) > 0 {
		if _, err := e.enableFiles(mod, t, add); err != nil {
			return err
		}
	}
	e.setSkinOff(mod, t, off)
	e.join()
	return e.save()
}

func (e *Engine) skinsOff(mod string, t Target, pick map[string]bool) error {
	off := e.skinOff(mod, t)
	for k := range pick {
		off[k] = true
	}
	e.setSkinOff(mod, t, off)
	// Cut each layer in two at the same height, and take out the piece with these skins. If it is cut short, the next start finishes it.
	var out []*Layer
	var pieces []*Layer
	for _, l := range e.st.Layers {
		if l.Target != t || nameKey(l.Mod) != nameKey(mod) || l.Status != stActive {
			out = append(out, l)
			continue
		}
		var stay, go_ []FileRec
		for _, f := range l.Files {
			if dir, _, _, ok := skinPath(f.Path); ok && pick[keyOf(dir)] {
				go_ = append(go_, f)
			} else {
				stay = append(stay, f)
			}
		}
		if len(go_) == 0 {
			out = append(out, l)
			continue
		}
		var keepDirs, goDirs []string
		for _, d := range l.Dirs {
			if hasUnder(stay, d) {
				keepDirs = append(keepDirs, d)
			} else {
				goDirs = append(goDirs, d)
			}
		}
		if len(stay) > 0 {
			l.Files, l.Dirs, l.idx = stay, keepDirs, nil
			out = append(out, l)
		}
		p := &Layer{Mod: l.Mod, Target: t, Status: stRemoving, At: l.At, DCS: l.DCS, Files: go_, Dirs: goDirs}
		pieces = append(pieces, p)
		out = append(out, p)
	}
	e.st.Layers = out
	if err := e.save(); err != nil {
		return err
	}
	for _, p := range pieces {
		if err := e.removeLayer(p); err != nil {
			return err
		}
	}
	// With its last skin gone, what is left of a pack of skins (its entry.lua, shared textures) is of no use in DCS.
	left := 0
	for _, l := range e.st.Layers {
		if nameKey(l.Mod) == nameKey(mod) {
			left += len(skinDirs(l.Files))
		}
	}
	if left == 0 && e.layerAny(mod) && len(e.partsOf(mod)) == 1 {
		if all, err := modFiles(filepath.Join(e.cfg.Lib(t), mod)); err == nil && onlySkins(all) {
			return e.disable(mod)
		}
	}
	return nil
}

func hasUnder(files []FileRec, dir string) bool {
	pre := keyOf(dir) + "/"
	for _, f := range files {
		if strings.HasPrefix(keyOf(f.Path), pre) {
			return true
		}
	}
	return false
}

// join puts together neighbouring layers of the same mod, so that a hundred switches don't leave a hundred layers.
func (e *Engine) join() {
	var out []*Layer
	for _, l := range e.st.Layers {
		if n := len(out); n > 0 {
			p := out[n-1]
			if p.Target == l.Target && nameKey(p.Mod) == nameKey(l.Mod) && p.Status == stActive && l.Status == stActive {
				p.Files = append(p.Files, l.Files...)
				p.Dirs = append(p.Dirs, l.Dirs...)
				p.idx = nil
				continue
			}
		}
		out = append(out, l)
	}
	e.st.Layers = out
}

// stow moves a skin that was copied by hand from DCS to the library, where it waits switched off.
func (e *Engine) stow(s *Skin) error {
	lib := filepath.Join(e.cfg.LibSaved, LoosePack)
	src, dst := osPath(e.cfg.SavedDir, s.Path), osPath(lib, s.Path)
	if exists(dst) {
		return fail("skin-taken", s.Folder)
	}
	off := e.skinOff(LoosePack, Saved)
	off[keyOf(s.Path)] = true
	e.setSkinOff(LoosePack, Saved, off)
	if m := nameKey(LoosePack); e.st.Meta[m] == nil {
		e.st.Meta[m] = &Meta{Catalog: "-", Installed: time.Now()}
	}
	if err := e.save(); err != nil {
		return err
	}
	if sameVolume(src, dst) {
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		return rename(src, dst)
	}
	if err := needRoom(e.cfg.LibSaved, s.Size); err != nil {
		return err
	}
	// Whole in the library before anything leaves DCS.
	tmp := filepath.Join(e.cfg.LibSaved, "_tmp-"+randomTag())
	defer os.RemoveAll(tmp)
	files := []FileRec{{}}
	if isDir(src) {
		var err error
		if files, err = modFilesAll(src); err != nil {
			return err
		}
	}
	var did int64
	for _, f := range files {
		from, to := osPath(src, f.Path), osPath(tmp, f.Path)
		if f.Path == "" {
			from, to = src, tmp
		}
		if err := copyFile(from, to, func(n int64) {
			did += n
			if s.Size > 0 {
				e.prog("off", s.Name, float64(did)/float64(s.Size))
			}
		}); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	if err := rename(tmp, dst); err != nil {
		return err
	}
	return patient(func() error { return os.RemoveAll(src) })
}

// DeleteSkins sends skins to the Recycle Bin, out of DCS and out of their packs.
func (e *Engine) DeleteSkins(ids []string) error {
	var mine []string
	for _, id := range ids {
		if !strings.HasPrefix(id, "|") {
			mine = append(mine, id)
		}
	}
	if err := e.SetSkins(mine, false); err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.hunting(); err != nil {
		return err
	}
	if err := e.checkFree(); err != nil {
		return err
	}
	all, err := e.skins()
	if err != nil {
		return err
	}
	ask := map[string]bool{}
	for _, id := range ids {
		ask[id] = true
	}
	for _, s := range all {
		if !ask[s.ID] {
			continue
		}
		if s.Mod == "" {
			if err := recycle(osPath(e.cfg.SavedDir, s.Path)); err != nil {
				return err
			}
			continue
		}
		if s.On {
			continue
		}
		root := filepath.Join(e.cfg.Lib(s.Target), s.Mod)
		if err := recycle(osPath(root, s.Path)); err != nil {
			return err
		}
		off := e.skinOff(s.Mod, s.Target)
		delete(off, keyOf(s.Path))
		e.setSkinOff(s.Mod, s.Target, off)
		if left, err := modFiles(root); err == nil && len(left) == 0 && !e.layerAny(s.Mod) && len(e.partsOf(s.Mod)) == 1 {
			if err := recycle(root); err != nil {
				return err
			}
			delete(e.st.Meta, nameKey(s.Mod))
		}
	}
	return e.save()
}

// InSaved gives a path of Saved Games, if it is there.
func (e *Engine) InSaved(rel string) string {
	if r, err := safeRel(rel); err == nil && r != "" {
		if p := osPath(e.Config().SavedDir, r); exists(p) {
			return p
		}
	}
	return ""
}

// SkinFolder is where a skin is kept, to open it or to look for its picture.
func (e *Engine) SkinFolder(id string) string {
	p := strings.SplitN(id, "|", 3)
	if len(p) != 3 || !Target(p[1]).Valid() {
		return ""
	}
	if rel, err := safeRel(p[2]); err != nil || rel == "" {
		return ""
	}
	c := e.Config()
	root := c.SavedDir
	if p[0] != "" {
		if !validName(p[0]) {
			return ""
		}
		root = filepath.Join(c.Lib(Target(p[1])), p[0])
	}
	if f := osPath(root, p[2]); exists(f) {
		return f
	}
	return ""
}
