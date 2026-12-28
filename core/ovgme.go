package core

import (
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// OvMod is a mod in one of OvGME's folders.
type OvMod struct {
	Name    string `json:"name"`
	Archive bool   `json:"archive"`
	Size    int64  `json:"size"`
	On      bool   `json:"on"`   // switched on there now
	Here    bool   `json:"here"` // there is one with the same name in the library
}

// OvSet is one configuration of OvGME and its mods.
type OvSet struct {
	Title  string  `json:"title"`
	Root   string  `json:"root"`
	Dir    string  `json:"dir"`
	Target Target  `json:"target"` // "" when it is for a folder this manager does not look after
	Shared bool    `json:"shared"` // the library is that same folder
	Mods   []OvMod `json:"mods"`
}

func samePath(a, b string) bool {
	return a != "" && b != "" && strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
}

// OvGME lists what the player has there. Nothing of OvGME is ever changed.
func (e *Engine) OvGME() []OvSet {
	c := e.Config()
	out := []OvSet{}
	for _, o := range ReadOvGME(ovgmeRoot()) {
		s := OvSet{Title: o.Title, Root: o.Root, Dir: o.Mods, Mods: []OvMod{}}
		for _, t := range Targets {
			if samePath(o.Root, c.Dest(t)) {
				s.Target = t
				s.Shared = samePath(o.Mods, c.Lib(t))
			}
		}
		on := map[string]bool{}
		for _, n := range o.On {
			on[nameKey(n)] = true
		}
		list, _ := os.ReadDir(o.Mods)
		for _, d := range list {
			p := filepath.Join(o.Mods, d.Name())
			m := OvMod{Name: d.Name()}
			switch {
			case d.IsDir():
				m.Size = dirSize(p)
				m.On = on[nameKey(m.Name)]
			case strings.EqualFold(filepath.Ext(p), ".zip"): // the only archive it knows
				m.Archive = true
				if st, err := d.Info(); err == nil {
					m.Size = st.Size()
				}
				m.On = on[nameKey(strings.TrimSuffix(m.Name, filepath.Ext(m.Name)))]
			default:
				continue
			}
			m.Here = s.Target != "" && exists(filepath.Join(c.Lib(s.Target), ovName(m)))
			s.Mods = append(s.Mods, m)
		}
		sort.Slice(s.Mods, func(i, j int) bool { return nameKey(s.Mods[i].Name) < nameKey(s.Mods[j].Name) })
		out = append(out, s)
	}
	return out
}

func ovName(m OvMod) string {
	if m.Archive {
		ext := filepath.Ext(m.Name)
		return CleanName(strings.TrimSuffix(m.Name, ext)) + ext
	}
	return CleanName(m.Name)
}

// BringOvGME puts mods of one of OvGME's folders in the library too. On the same drive they take no more room, because both
// folders share the files; on another one they are copied. It returns the names they have here.
func (e *Engine) BringOvGME(dir string, names []string) ([]string, error) {
	want := map[string]bool{}
	for _, n := range names {
		want[n] = true
	}
	done := []string{}
	for _, s := range e.OvGME() {
		if !samePath(s.Dir, dir) || s.Target == "" || s.Shared {
			continue
		}
		for _, m := range s.Mods {
			if !want[m.Name] || m.Here {
				continue
			}
			if err := e.bring(filepath.Join(s.Dir, m.Name), s.Target, ovName(m), m.Size); err != nil {
				return done, wrapIO(err)
			}
			done = append(done, ovName(m))
		}
	}
	return done, nil
}

func (e *Engine) bring(src string, t Target, name string, size int64) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	lib := e.cfg.Lib(t)
	dst := filepath.Join(lib, name)
	if exists(dst) {
		return fail("name-taken", name)
	}
	tmp := filepath.Join(lib, "_tmp-"+randomTag())
	defer os.RemoveAll(tmp)
	var did int64
	copying := false
	one := func(from, to string) error {
		if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			return err
		}
		if !copying {
			if os.Link(from, to) == nil {
				return nil
			}
			copying = true
			if err := needRoom(lib, size); err != nil {
				return err
			}
		}
		return copyFile(from, to, func(n int64) {
			if did += n; size > 0 {
				e.prog("adopt", name, float64(did)/float64(size))
			}
		})
	}
	if !isDir(src) {
		if err := one(src, tmp); err != nil {
			return err
		}
		return rename(tmp, dst)
	}
	if err := os.MkdirAll(tmp, 0o755); err != nil {
		return err
	}
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		return one(p, filepath.Join(tmp, rel))
	})
	if err != nil {
		return err
	}
	return moveDir(tmp, dst)
}
