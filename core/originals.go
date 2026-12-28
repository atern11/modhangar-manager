package core

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// Many installers keep their own copy of the files of DCS they change. When the manager has none, that one will do, if
// it is of the size the file had before the program was opened.
type authorCopies struct {
	s    *Setup
	sums map[string]string   // sha-256 the author's program noted for each original
	by   map[string][]string // file name, without what they add at the end, to the copies there are
}

var copyTails = []string{".back up", ".backup", ".bak", ".original", ".orig", ".old"}

func (e *Engine) authorCopies(s *Setup) *authorCopies {
	a := &authorCopies{s: s, sums: map[string]string{}, by: map[string][]string{}}
	filepath.WalkDir(s.Dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		low := strings.ToLower(d.Name())
		if d.IsDir() {
			if strings.HasSuffix(low, ".webview2") {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(s.Dir, p)
		if err != nil {
			return nil
		}
		rel = keyOf(filepath.ToSlash(rel))
		if low == "state.json" && strings.Contains(rel, "/records/installations/") {
			a.readPoBIT(p, e.cfg.MainDir)
			return nil
		}
		// The rest of the folder is the mod itself, with the same names.
		if dir := path.Dir(rel); !strings.Contains(dir, "backup") && !strings.Contains(dir, "original") {
			return nil
		}
		for _, t := range copyTails {
			rel = strings.TrimSuffix(rel, t)
		}
		n := path.Base(rel)
		a.by[n] = append(a.by[n], rel+"|"+p)
		return nil
	})
	return a
}

// readPoBIT reads the notes of the F-16V PoBIT installer: what each file of DCS was before.
func (a *authorCopies) readPoBIT(p, game string) {
	b, err := os.ReadFile(p)
	if err != nil {
		return
	}
	var n struct {
		Root  string `json:"root"`
		Files map[string]struct {
			Original string `json:"original"`
		} `json:"files"`
	}
	if json.Unmarshal(b, &n) != nil || !strings.EqualFold(filepath.Clean(n.Root), filepath.Clean(game)) {
		return
	}
	for k, f := range n.Files {
		if f.Original != "" {
			a.sums[keyOf(k)] = strings.ToLower(f.Original)
		}
	}
}

// find gives the author's copy of the original of a file, or "".
func (a *authorCopies) find(x SetupFile, now string) string {
	if x.New || x.Was <= 0 {
		return ""
	}
	key := keyOf(x.Path)
	found := ""
	for _, c := range a.by[path.Base(key)] {
		rel, p, _ := strings.Cut(c, "|")
		if !strings.HasSuffix(rel, "/"+key) {
			continue
		}
		st := stat(p)
		if st == nil || st.Size() != x.Was {
			continue
		}
		if sum := a.sums[key]; x.Target == Main && sum != "" {
			if fileSum(p) == sum {
				return p
			}
			continue
		}
		if sameContent(p, now) {
			continue // that is the mod's own
		}
		if found != "" && !sameContent(found, p) {
			return "" // two different ones: there is no telling
		}
		found = p
	}
	return found
}

func fileSum(p string) string {
	f, err := os.Open(p)
	if err != nil {
		return ""
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil))
}

// ---------- copies of ours that wait for the rest ----------

// keptDir has the originals of a mod that has no switch yet because some other is missing.
func (e *Engine) keptDir(s *Setup) string {
	return filepath.Join(e.cfg.BackupDir, "_originales", CleanName(s.Name))
}

func (e *Engine) keptOf(s *Setup, t Target, key string) string {
	return osPath(filepath.Join(e.keptDir(s), string(t)), key)
}

// keep saves the copies made before opening the program, when they are not enough yet.
func (e *Engine) keep(s *Setup, from map[string]string, mine map[Target]map[string]SetupFile) {
	for t, m := range mine {
		for k := range m {
			if c := from[string(t)+k]; c == e.copyOf(t, k) {
				// Not having it only means asking for more later.
				if err := moveFile(c, e.keptOf(s, t, k)); err == nil {
					s.Kept = e.dcsVersion()
				}
			}
		}
	}
}

// GiveSwitch looks for the originals of a mod that is already in DCS, and if all of them turn up it gets its switch,
// with nothing to uninstall.
func (e *Engine) GiveSwitch(name string) (SetupDone, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	var d SetupDone
	if err := e.hunting(); err != nil {
		return d, err
	}
	if err := e.checkFree(); err != nil {
		return d, err
	}
	s := e.setup(name)
	if s == nil {
		return d, fail("no-mod", name)
	}
	d.Name = s.Name
	if s.Switch || s.Dirty || len(s.Files) == 0 {
		return d, nil
	}
	if s.DCS != e.dcsVersion() {
		return d, fail("setup-stale", s.Name)
	}
	mine := map[Target]map[string]SetupFile{Saved: {}, Main: {}}
	from := map[string]string{}
	author := e.authorCopies(s)
	for _, x := range s.Files {
		k := keyOf(x.Path)
		now := osPath(e.cfg.Dest(x.Target), x.Path)
		if !same(stat(now), x.FileRec) {
			return d, fail("setup-moved", s.Name) // changed since: its program has to be opened from here
		}
		if l, _ := e.owner(x.Target, k, nil); l != nil {
			d.Clash = true
		}
		mine[x.Target][k] = x
		if x.New {
			continue
		}
		if c := e.original(s, x, author); c != "" {
			from[string(x.Target)+k] = c
		} else {
			d.Missing++
		}
	}
	d.Files = len(s.Files)
	if d.Missing > 0 || d.Clash {
		return d, nil
	}
	had, err := e.foreignDirs(mine)
	if err != nil {
		return d, wrapIO(err)
	}
	if err := e.settleSwitch(s, mine, had, from); err != nil {
		return d, err
	}
	d.Name, d.Switch = s.Name, true
	return d, e.save()
}

// original says where there is a copy of what x was before, outside the backups in use.
func (e *Engine) original(s *Setup, x SetupFile, author *authorCopies) string {
	k := keyOf(x.Path)
	if c := e.copyOf(x.Target, k); exists(c) {
		return c
	}
	if c := e.keptOf(s, x.Target, k); s.Kept == e.dcsVersion() && s.Kept != "" && exists(c) {
		return c
	}
	return author.find(x, osPath(e.cfg.Dest(x.Target), x.Path))
}

// settleSwitch makes a mod of the library of what its program has put.
func (e *Engine) settleSwitch(s *Setup, mine map[Target]map[string]SetupFile, had map[Target]map[string]bool, from map[string]string) error {
	kept := e.keptDir(s)
	if !s.Switch {
		s.Name = e.freeName(s.Name)
	}
	if err := e.capture(s, mine, had, from); err != nil {
		return err
	}
	s.Files, s.Part, s.Kept = []SetupFile{}, false, ""
	s.Switch, s.SwitchDCS = true, e.dcsVersion()
	os.RemoveAll(kept)
	return nil
}

// foreignDirs are the folders with something that this mod has not added.
func (e *Engine) foreignDirs(mine map[Target]map[string]SetupFile) (map[Target]map[string]bool, error) {
	out := map[Target]map[string]bool{}
	for t, m := range mine {
		out[t] = map[string]bool{}
		root := e.cfg.Dest(t)
		tops := map[string]bool{}
		for _, x := range m {
			if top, _, ok := strings.Cut(x.Path, "/"); ok {
				tops[top] = true
			}
		}
		for top := range tops {
			err := filepath.WalkDir(osPath(root, top), func(p string, d fs.DirEntry, err error) error {
				if err != nil {
					return err
				}
				if d.IsDir() {
					return nil
				}
				rel, err := filepath.Rel(root, p)
				if err != nil {
					return err
				}
				k := keyOf(filepath.ToSlash(rel))
				if x, ok := m[k]; ok && x.New {
					return nil
				}
				for q := path.Dir(k); q != "." && !out[t][q]; q = path.Dir(q) {
					out[t][q] = true
				}
				return nil
			})
			if err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}
