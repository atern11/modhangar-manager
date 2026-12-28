package core

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Space is where the room goes, apart from the mods themselves.
type Space struct {
	Active int64   `json:"active"` // copies in DCS of the mods that are on
	Kept   int64   `json:"kept"`   // originals of DCS and of the player, needed to switch mods off
	Setups int64   `json:"setups"` // installers in use
	Junk   []Junk  `json:"junk"`
	Drives []Drive `json:"drives"`
}

type Drive struct {
	Name string `json:"name"`
	Free uint64 `json:"free"`
}

// Junk is something that nothing needs any more.
type Junk struct {
	ID   string `json:"id"`
	Kind string `json:"kind"` // installer, installer-used, zip, edits, old, left
	Name string `json:"name"`
	Size int64  `json:"size"`
	Safe bool   `json:"safe"`

	paths []string
}

var oldCopyRe = regexp.MustCompile(`\.old-\d{8}-\d{6}$`)

func (e *Engine) Space() Space {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.space()
}

func (e *Engine) space() Space {
	s := Space{Junk: []Junk{}, Drives: []Drive{}}
	for _, l := range e.st.Layers {
		for _, f := range l.Files {
			s.Active += f.Size
		}
	}
	add := func(kind, name string, safe bool, paths ...string) int64 {
		j := Junk{Kind: kind, Name: name, Safe: safe, paths: paths, ID: kind + "|" + name}
		for _, p := range paths {
			j.Size += sizeOf(p)
		}
		s.Junk = append(s.Junk, j)
		return j.Size
	}

	// Installers: the folder of an earlier download may still be what takes the mod out of DCS.
	root := filepath.Join(filepath.Dir(e.cfg.LibSaved), "Instaladores")
	list, _ := os.ReadDir(root)
	for _, d := range list {
		p := filepath.Join(root, d.Name())
		used, known, bad := false, false, false
		for _, x := range e.st.Setups {
			used = used || samePath(x.Dir, p)
			if n := nameKey(CleanName(x.Name)); nameKey(d.Name()) == n || strings.HasPrefix(nameKey(d.Name()), n+" ") {
				known = true
				bad = bad || x.Open || x.Part || !(x.Switch || (x.Seen && len(x.Files) == 0))
			}
		}
		switch {
		case used:
			s.Setups += sizeOf(p)
		case known && !bad:
			add("installer", d.Name(), true, p)
		default:
			add("installer-used", d.Name(), false, p)
		}
	}

	// Archives in the library that have already been unpacked beside.
	files, libs := map[string]bool{}, map[Target][]os.DirEntry{}
	for _, t := range Targets {
		libs[t], _ = os.ReadDir(e.cfg.Lib(t))
		for _, d := range libs[t] {
			if m := e.st.Meta[nameKey(d.Name())]; d.IsDir() && m != nil && m.File != "" {
				files[nameKey(m.File)] = true
			}
		}
	}
	for t, list := range libs {
		for _, d := range list {
			if !d.IsDir() && IsArchive(d.Name()) && files[nameKey(d.Name())] {
				add("zip", d.Name(), true, filepath.Join(e.cfg.Lib(t), d.Name()))
			}
		}
	}

	b := e.cfg.BackupDir
	var gone int64
	if p := filepath.Join(b, "changed-by-you"); exists(p) {
		gone += add("edits", "", true, p)
	}
	var old []string
	for _, t := range Targets {
		filepath.WalkDir(filepath.Join(b, string(t)), func(p string, d fs.DirEntry, err error) error {
			if err == nil && d.Type().IsRegular() && oldCopyRe.MatchString(p) {
				old = append(old, p)
			}
			return nil
		})
	}
	if len(old) > 0 {
		gone += add("old", "", true, old...)
	}
	if p := e.copiesDir(); exists(p) && e.openSetup() == nil {
		gone += add("left", filepath.Base(p), true, p)
	}
	kept := filepath.Join(b, "_originales")
	list, _ = os.ReadDir(kept)
	for _, d := range list {
		p, used := filepath.Join(kept, d.Name()), false
		for _, x := range e.st.Setups {
			used = used || samePath(e.keptDir(x), p)
		}
		if !used {
			gone += add("left", d.Name(), true, p)
		}
	}
	s.Kept = dirSize(b) - gone
	sort.SliceStable(s.Junk, func(i, j int) bool { return s.Junk[i].Size > s.Junk[j].Size })

	seen := map[string]bool{}
	for _, d := range []string{e.cfg.LibSaved, e.cfg.LibMain, e.cfg.SavedDir, e.cfg.MainDir, b} {
		v := filepath.VolumeName(d)
		if free, ok := freeSpace(d); ok && d != "" && !seen[strings.ToLower(v)] {
			seen[strings.ToLower(v)] = true
			s.Drives = append(s.Drives, Drive{v, free})
		}
	}
	return s
}

func sizeOf(p string) int64 {
	if st, err := os.Stat(p); err == nil && !st.IsDir() {
		return st.Size()
	}
	return dirSize(p)
}

// Clean sends some of the junk to the Recycle Bin. It looks again first: what is needed by now stays.
func (e *Engine) Clean(ids []string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.hunting(); err != nil {
		return err
	}
	want := map[string]bool{}
	for _, id := range ids {
		want[id] = true
	}
	for _, j := range e.space().Junk {
		if !want[j.ID] || !j.Safe {
			continue
		}
		for _, p := range j.paths {
			if err := recycle(p); err != nil {
				return err
			}
		}
	}
	return nil
}
