package core

import (
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Part is a piece of a download and where it goes.
type Part struct {
	Src     string `json:"src"`  // inside the download
	Dest    string `json:"dest"` // inside the target; "" is its top
	Target  Target `json:"target"`
	Kind    string `json:"kind"` // root, plugin, livery, mission, manual
	Files   int    `json:"files"`
	Size    int64  `json:"size"`
	On      bool   `json:"on"`
	Sure    bool   `json:"sure"`
	Variant bool   `json:"variant"` // the same files as another part: choose one
	Sample  string `json:"sample"`
	keys    map[string]bool
}

// Proposal is what the manager understood of a download, for the player to confirm.
type Proposal struct {
	ID       string   `json:"id"`
	File     string   `json:"file"`
	Name     string   `json:"name"`
	Version  string   `json:"version"`
	Guess    bool     `json:"guess"` // the version is not in the name of the file: it is the last one on the website
	Catalog  string   `json:"catalog"`
	Existing string   `json:"existing"` // a mod of the library this one updates
	Patch    bool     `json:"patch"`    // but it seems to be only part of it
	Parts    []Part   `json:"parts"`
	Problem  string   `json:"problem"` // installer, unknown
	Top      []string `json:"top"`
	IDs      []string `json:"ids"`
	// When it came while other mods were awaited: the ones it may be, or the ones it is not.
	Maybe []string `json:"maybe"`
	NotIt []string `json:"notIt"`
}

// Staged is a download unpacked and waiting for the player.
type Staged struct {
	dir  string // everything
	root string // what was analysed
	prop Proposal
}

func (e *Engine) tmpDir(kind string) string {
	return filepath.Join(e.Config().LibSaved, "_"+kind+"-"+randomTag())
}

// CleanTemp removes what an import cut short left behind.
func (e *Engine) CleanTemp() {
	c := e.Config()
	for _, lib := range []string{c.LibSaved, c.LibMain} {
		if lib == "" {
			continue
		}
		list, _ := os.ReadDir(lib)
		for _, d := range list {
			if tmpNameRe.MatchString(d.Name()) {
				os.RemoveAll(filepath.Join(lib, d.Name()))
			}
			// The old version of a mod whose update was cut short: back to its name if the new one never arrived.
			if m := oldNameRe.FindStringSubmatch(d.Name()); m != nil {
				if p := filepath.Join(lib, m[1]); !exists(p) {
					rename(filepath.Join(lib, d.Name()), p)
				}
			}
		}
	}
}

var (
	tmpNameRe = regexp.MustCompile(`^_(tmp|stage|dl|new)-[0-9a-f]{8}$`)
	oldNameRe = regexp.MustCompile(`^_old-[0-9a-f]{8}-(.+)$`)
)

// Stage unpacks a download beside the library and works out where its files go.
func (e *Engine) Stage(file string, hint Target) (*Staged, error) {
	dir := e.tmpDir("stage")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, wrapIO(err)
	}
	s := &Staged{dir: dir, root: filepath.Join(dir, "x")}
	os.MkdirAll(s.root, 0o755)
	name := filepath.Base(file)
	err := func() error {
		st, err := os.Stat(file)
		if err != nil {
			return wrapIO(err)
		}
		if st.IsDir() {
			c := e.Config()
			for _, own := range []string{c.LibSaved, c.LibMain, c.SavedDir, c.MainDir} {
				if own != "" && inside(file, own) {
					return fail("too-big-folder", file)
				}
			}
			total, did := dirSize(file), int64(0)
			if err := needRoom(dir, total); err != nil {
				return err
			}
			list, err := modFilesAll(file)
			if err != nil {
				return wrapIO(err)
			}
			for _, f := range list {
				if err := copyFile(osPath(file, f.Path), osPath(filepath.Join(s.root, name), f.Path), func(n int64) {
					did += n
					if total > 0 {
						e.prog("read", name, float64(did)/float64(total))
					}
				}); err != nil {
					return wrapIO(err)
				}
			}
			return nil
		}
		name = strings.TrimSuffix(name, filepath.Ext(name))
		return wrapIO(Unpack(file, s.root, func(d float64) { e.prog("read", filepath.Base(file), d) }))
	}()
	if err != nil {
		os.RemoveAll(dir)
		return nil, err
	}
	s.prop = Proposal{ID: filepath.Base(dir), File: file, Version: VersionIn(name), Name: CleanName(tidyName(name)), IDs: []string{}}
	e.analyse(s, name, hint)
	if len(s.prop.Parts) == 0 {
		// Some authors put the real archive inside another one.
		var inner []string
		filepath.WalkDir(s.root, func(p string, d os.DirEntry, err error) error {
			if err == nil && d.Type().IsRegular() && IsArchive(p) {
				inner = append(inner, p)
			}
			return nil
		})
		if len(inner) > 0 && len(inner) <= 6 {
			for _, p := range inner {
				to := strings.TrimSuffix(p, filepath.Ext(p))
				if exists(to) {
					to += " " + randomTag()
				}
				os.MkdirAll(to, 0o755)
				if err := Unpack(p, to, func(d float64) { e.prog("read", filepath.Base(p), d) }); err != nil {
					os.RemoveAll(dir)
					return nil, err
				}
				os.Remove(p)
			}
			e.analyse(s, name, hint)
		}
	}
	return s, nil
}

func (s *Staged) Proposal() *Proposal { return &s.prop }
func (s *Staged) Drop()               { os.RemoveAll(s.dir) }

var tidyRe = regexp.MustCompile(`(?i)[\s_\-.(\[]+(?:v|ver|version)?[\s_.]?\d+(\.\d+)+[a-z]?\b[)\]]?|\s*\(\d+\)$`)

// tidyName turns «A-4E-C_v2.3.0 (1)» into «A-4E-C».
func tidyName(n string) string {
	t := strings.TrimSpace(strings.ReplaceAll(tidyRe.ReplaceAllString(n, ""), "_", " "))
	if len(t) < 3 {
		return n
	}
	return t
}

// The folders at the top of the two targets. A mod's own folder has some of these names too, so an entry.lua beside them rules them out.
var topFolders = map[string]string{
	"mods": "?", "scripts": "?", "sounds": "?", "missioneditor": "?", "config": "?",
	"liveries": "saved", "kneeboard": "saved", "missions": "saved", "tracks": "saved", "statictemplate": "saved", "inputuserpatches": "saved",
	"bazar": "main", "coremods": "main", "bin": "main", "bin-mt": "main", "dxgui": "main", "fui": "main", "data": "main", "doc": "main", "themes": "main", "l10n": "main",
}

var pluginParents = map[string]bool{"aircraft": true, "tech": true, "services": true, "terrains": true, "campaigns": true}

func (e *Engine) analyse(s *Staged, archive string, hint Target) {
	cfg := e.Config()
	var parts []Part
	var exe bool
	var miz []string
	add := func(p Part) {
		full := s.root
		if p.Src != "" {
			full = osPath(s.root, p.Src)
		}
		p.keys = map[string]bool{}
		list := partFiles(full, p.Kind)
		for _, f := range list {
			p.keys[keyOf(path.Join(p.Dest, f.Path))] = true
			p.Size += f.Size
		}
		if p.Files = len(list); p.Files == 0 {
			return
		}
		p.Sample = path.Join(p.Dest, list[0].Path)
		p.On = true
		for _, o := range parts {
			if !o.On || o.Target != p.Target {
				continue
			}
			for k := range p.keys {
				if o.keys[k] {
					p.On, p.Variant = false, true
					break
				}
			}
		}
		parts = append(parts, p)
	}

	var visit func(rel string, wrap Target)
	visit = func(rel string, wrap Target) {
		full := s.root
		if rel != "" {
			full = osPath(s.root, rel)
			switch b := strings.ToLower(path.Base(rel)); {
			case strings.HasPrefix(b, "saved games") || b == "savedgames":
				wrap = Saved
			case strings.HasPrefix(b, "dcs world") || strings.HasPrefix(b, "dcsworld") || b == "eagle dynamics":
				wrap = Main
			}
		}
		list, _ := os.ReadDir(full)
		var dirs []string
		entry, desc, top := false, false, false
		for _, d := range list {
			low := strings.ToLower(d.Name())
			if d.IsDir() {
				if low == "__macosx" || low == ".git" || low == ".github" {
					continue
				}
				dirs = append(dirs, d.Name())
				if topFolders[low] != "" {
					top = true
				}
				continue
			}
			switch {
			case low == "entry.lua":
				entry = true
			case low == "description.lua":
				desc = true
			case strings.HasSuffix(low, ".miz"):
				miz = append(miz, path.Join(rel, d.Name()))
			case strings.HasSuffix(low, ".exe"), strings.HasSuffix(low, ".msi"):
				exe = true
			}
		}
		base := path.Base(rel)
		if rel == "" {
			base = CleanName(tidyName(archive))
		}
		if entry {
			id, _ := readEntry(findFold(full, "entry.lua"))
			if id != "" {
				s.prop.IDs = append(s.prop.IDs, id)
			}
			parent := strings.ToLower(path.Base(path.Dir(rel)))
			if !pluginParents[parent] {
				parent = pluginKind(full)
			}
			target := Saved
			if parent == "terrains" || parent == "campaigns" {
				target = Main
			}
			add(Part{Src: rel, Dest: "Mods/" + parent + "/" + base, Target: target, Kind: "plugin", Sure: true})
			return
		}
		if top {
			t, sure := decideRoot(full, dirs, wrap, hint, cfg)
			add(Part{Src: rel, Target: t, Kind: "root", Sure: sure})
			filepath.WalkDir(full, func(p string, d os.DirEntry, err error) error {
				if err == nil && strings.EqualFold(d.Name(), "entry.lua") {
					if id, _ := readEntry(p); id != "" {
						s.prop.IDs = append(s.prop.IDs, id)
					}
				}
				return nil
			})
			return
		}
		if desc {
			unit := path.Base(path.Dir(rel))
			known := rel != "" && path.Dir(rel) != "." && liveryUnit(unit, cfg)
			dest := "Liveries/" + unit + "/" + base
			if !known {
				dest = "Liveries/?/" + base
			}
			add(Part{Src: rel, Dest: dest, Target: Saved, Kind: "livery", Sure: known})
			return
		}
		for _, d := range dirs {
			visit(path.Join(rel, d), wrap)
		}
	}
	visit("", "")
	if len(parts) == 0 && len(miz) > 0 {
		for _, m := range miz {
			add(Part{Src: m, Dest: "Missions/" + path.Base(m), Target: Saved, Kind: "mission", Sure: true})
		}
	}
	s.prop.Problem = ""
	if len(parts) == 0 {
		s.prop.Problem = "unknown"
		if exe {
			s.prop.Problem = "installer"
		}
	}
	s.prop.Parts = append([]Part{}, parts...) // never null for the window
	s.prop.Top = []string{}
	list, _ := os.ReadDir(s.root)
	for _, d := range list {
		s.prop.Top = append(s.prop.Top, d.Name())
	}
}

func findFold(dir, name string) string {
	list, _ := os.ReadDir(dir)
	for _, d := range list {
		if strings.EqualFold(d.Name(), name) {
			return filepath.Join(dir, d.Name())
		}
	}
	return filepath.Join(dir, name)
}

// pluginKind: something you fly goes in aircraft; units, ships and scripts go in tech.
func pluginKind(dir string) string {
	b, _ := os.ReadFile(findFold(dir, "entry.lua"))
	low := strings.ToLower(string(b))
	if strings.Contains(low, "make_flyable") || strings.Contains(low, "make_view_settings") || exists(findFold(dir, "Cockpit")) {
		return "aircraft"
	}
	return "tech"
}

// decideRoot chooses between Saved Games and the game folder: what the author's folders say, then what is on this computer, then Modhangar.
func decideRoot(full string, dirs []string, wrap, hint Target, cfg Config) (Target, bool) {
	if wrap != "" {
		return wrap, true
	}
	have := map[string]string{}
	for _, d := range dirs {
		have[strings.ToLower(d)] = filepath.Join(full, d)
	}
	for _, m := range []string{"bazar", "coremods", "bin-mt", "dxgui", "fui"} {
		if have[m] != "" {
			return Main, true
		}
	}
	files, _ := modFiles(full)
	inMain, inSaved, entries := 0, 0, 0
	for _, f := range files {
		if cfg.MainDir != "" && exists(osPath(cfg.MainDir, f.Path)) {
			inMain++
		}
		if cfg.SavedDir != "" && exists(osPath(cfg.SavedDir, f.Path)) {
			inSaved++
		}
		p := strings.Split(strings.ToLower(f.Path), "/")
		if len(p) == 4 && p[0] == "mods" && p[3] == "entry.lua" {
			if p[1] == "terrains" {
				return Main, true
			}
			entries++
		}
		if len(p) > 1 && p[0] == "scripts" && (p[1] == "hooks" || p[1] == "export.lua") {
			return Saved, true
		}
		if len(p) > 1 && p[0] == "missioneditor" && p[1] == "unitpayloads" {
			return Saved, true
		}
	}
	if inMain > 0 && inMain > inSaved {
		return Main, true
	}
	if entries > 0 {
		return Saved, true
	}
	if have["mods"] != "" {
		return Main, true // changes inside a module of the game
	}
	for _, m := range []string{"liveries", "kneeboard", "statictemplate", "inputuserpatches"} {
		if have[m] != "" {
			return Saved, true
		}
	}
	if have["bin"] != "" {
		return Main, true
	}
	if hint != "" {
		return hint, true
	}
	return Saved, false
}

func liveryUnit(unit string, cfg Config) bool {
	if knownUnits[strings.ToLower(unit)] {
		return true
	}
	return (cfg.SavedDir != "" && isDir(filepath.Join(cfg.SavedDir, "Liveries", unit))) || (cfg.MainDir != "" && isDir(filepath.Join(cfg.MainDir, "Bazar", "Liveries", unit)))
}

// Units are the aircraft names DCS uses for its livery folders.
var Units = []string{"A-10C", "A-10C_2", "AH-64D_BLK_II", "AJS37", "AV8BNA", "Bf-109K-4", "C-101CC", "C-101EB", "C-130J-30", "CH-47Fbl1", "F-100D", "F-14A-135-GR", "F-14B", "F-15C", "F-15ESE", "F-16C_50", "F-4E-45MC", "F-5E-3", "F-86F Sabre", "FA-18C_hornet", "FW-190A8", "FW-190D9", "I-16", "JF-17", "Ka-50", "Ka-50_3", "L-39C", "L-39ZA", "M-2000C", "MB-339A", "Mi-24P", "Mi-8MT", "MiG-15bis", "MiG-19P", "MiG-21Bis", "MiG-29A", "MiG-29 Fulcrum", "Mirage-F1BE", "Mirage-F1CE", "Mirage-F1EE", "MosquitoFBMkVI", "OH-6A", "OH58D", "P-47D-30", "P-51D", "SA342L", "SA342M", "SpitfireLFMkIX", "Su-25T", "Su-27", "Su-33", "TF-51D", "UH-1H", "Yak-52"}

var knownUnits = func() map[string]bool {
	m := map[string]bool{}
	for _, u := range Units {
		m[strings.ToLower(u)] = true
	}
	return m
}()

// LiveryUnits adds the ones on this computer.
func (e *Engine) LiveryUnits() []string {
	c := e.Config()
	seen, out := map[string]bool{}, []string{}
	put := func(n string) {
		if k := strings.ToLower(n); !seen[k] {
			seen[k] = true
			out = append(out, n)
		}
	}
	for _, d := range []string{filepath.Join(c.MainDir, "Bazar", "Liveries"), filepath.Join(c.SavedDir, "Liveries")} {
		list, _ := os.ReadDir(d)
		for _, x := range list {
			if x.IsDir() {
				put(x.Name())
			}
		}
	}
	for _, u := range Units {
		put(u)
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i]) < strings.ToLower(out[j]) })
	return out
}

// partFiles lists what a part would install. In a root part, folders with only read-me files stay out.
func partFiles(full, kind string) []FileRec {
	if st, err := os.Stat(full); err != nil {
		return nil
	} else if !st.IsDir() {
		return []FileRec{{"", st.Size(), st.ModTime().Unix()}}
	}
	if kind != "root" {
		l, _ := modFilesAll(full)
		return l
	}
	all, _ := modFiles(full)
	useful := map[string]bool{}
	for _, f := range all {
		top, _, sub := strings.Cut(f.Path, "/")
		if sub && !looseDocs[strings.ToLower(path.Ext(f.Path))] {
			useful[top] = true
		}
	}
	var out []FileRec
	for _, f := range all {
		top, _, sub := strings.Cut(f.Path, "/")
		if !sub || useful[top] || topFolders[strings.ToLower(top)] != "" {
			out = append(out, f)
		}
	}
	return out
}

// Commit puts a staged download in the library, instead of the version there was if there was one.
func (e *Engine) Commit(s *Staged, name string, parts []Part, meta Meta, replaceMod string) (string, error) {
	name = CleanName(name)
	if replaceMod != "" {
		name = replaceMod
	}
	if !validName(name) {
		return "", fail("no-name")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.hunting(); err != nil {
		return "", err
	}
	if s := e.setup(name); s != nil && s.Switch {
		return "", fail("setup-own", name)
	}
	taken := false
	for _, t := range Targets {
		if exists(filepath.Join(e.cfg.Lib(t), name)) {
			taken = true
		}
	}
	if taken && replaceMod == "" {
		return "", fail("name-taken", name)
	}
	if e.layerAny(name) && !taken {
		return "", fail("name-taken", name)
	}

	// Build the new one aside.
	fresh := map[Target]string{}
	clean := func() {
		for _, p := range fresh {
			os.RemoveAll(p)
		}
	}
	n := 0
	for _, p := range parts {
		if !p.On {
			continue
		}
		if !p.Target.Valid() {
			clean()
			return "", fail("bad-path", string(p.Target))
		}
		dest, err := safeRel(strings.Trim(strings.TrimSpace(p.Dest), `/\`))
		src, err2 := safeRel(p.Src)
		if err != nil || err2 != nil || strings.ContainsAny(dest, `?*<>|"`) {
			clean()
			return "", fail("bad-path", p.Dest)
		}
		if fresh[p.Target] == "" {
			fresh[p.Target] = filepath.Join(e.cfg.Lib(p.Target), "_new-"+randomTag())
		}
		full := s.root
		if src != "" {
			full = osPath(s.root, src)
		}
		for _, f := range partFiles(full, p.Kind) {
			from, to := osPath(full, f.Path), osPath(fresh[p.Target], path.Join(dest, f.Path))
			if f.Path == "" {
				from = full
			}
			if err := linkOrCopy(from, to); err != nil {
				clean()
				return "", wrapIO(err)
			}
			n++
		}
	}
	if n == 0 {
		clean()
		return "", fail("empty-mod", name)
	}

	wasOn := e.layerAny(name)
	if wasOn {
		if err := e.disable(name); err != nil {
			clean()
			return "", err
		}
	}
	var olds [][2]string
	back := func() {
		for _, o := range olds {
			if !exists(o[1]) {
				rename(o[0], o[1])
			}
		}
		clean()
	}
	for _, t := range Targets {
		if p := filepath.Join(e.cfg.Lib(t), name); exists(p) {
			o := filepath.Join(e.cfg.Lib(t), "_old-"+randomTag()+"-"+name)
			if err := rename(p, o); err != nil {
				back()
				return "", wrapIO(err)
			}
			olds = append(olds, [2]string{o, p})
		}
	}
	for t, p := range fresh {
		if err := rename(p, filepath.Join(e.cfg.Lib(t), name)); err != nil {
			for t2 := range fresh {
				os.RemoveAll(filepath.Join(e.cfg.Lib(t2), name))
			}
			back()
			return "", wrapIO(err)
		}
	}
	if meta.Installed.IsZero() {
		meta.Installed = time.Now()
	}
	e.st.Meta[nameKey(name)] = &meta
	if err := e.save(); err != nil {
		return name, err
	}
	for _, o := range olds {
		if recycle(o[0]) != nil {
			rename(o[0], filepath.Join(filepath.Dir(o[0]), "_previous "+time.Now().Format("20060102 150405")+" "+name))
		}
	}
	if wasOn {
		return name, e.enable(name)
	}
	return name, nil
}

func (e *Engine) layerAny(name string) bool {
	for _, t := range Targets {
		if e.layer(name, t) != nil {
			return true
		}
	}
	return false
}

// linkOrCopy leaves the staged file where it is, because the player may change their mind.
func linkOrCopy(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	// A hard link costs nothing, and the staged name goes away right after.
	if !exists(dst) && os.Link(src, dst) == nil {
		return nil
	}
	return copyFile(src, dst, nil)
}

// Own says whether what it has inside is this very program.
func (s *Staged) Own() bool {
	for _, p := range programs(s.root, "") {
		if IsOwn(p) {
			return true
		}
	}
	return false
}
