package core

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Progress of a long job: what it is doing, and how much of it is done (0 to 1).
type Progress func(step, mod string, done float64)

// Engine switches mods on and off. Every change can be undone, also when the computer goes off half way.
type Engine struct {
	mu   sync.Mutex
	dir  string // the manager's own folder
	cfg  Config
	st   *state
	prog Progress

	likes map[string]likeness // files already compared, see alike

	// Running says which DCS program is open, if any. Replaced in tests.
	Running func() string
	// fault lets the tests break a job half way.
	fault func(step string) error
}

// Open loads the state kept in dir and finishes or undoes whatever was cut short.
func Open(dir string) (*Engine, error) {
	e := &Engine{dir: dir, st: newState(), Running: dcsRunning, prog: func(string, string, float64) {}}
	if err := readJSON(filepath.Join(dir, "config.json"), &e.cfg); err != nil && !notExist(err) {
		return nil, fail("state-broken", filepath.Join(dir, "config.json"))
	}
	if err := readJSON(e.statePath(), e.st); err != nil && !notExist(err) {
		// Never start from zero over a damaged list: it is what tells our files from DCS's.
		return nil, fail("state-broken", e.statePath())
	}
	for _, t := range Targets {
		if e.st.Originals[t] == nil {
			e.st.Originals[t] = map[string]FileRec{}
		}
	}
	return e, nil
}

func (e *Engine) statePath() string { return filepath.Join(e.dir, "state.json") }
func (e *Engine) save() error       { return writeJSON(e.statePath(), e.st) }

func (e *Engine) SetProgress(p Progress) { e.prog = p }

func (e *Engine) Config() Config { e.mu.Lock(); defer e.mu.Unlock(); return e.cfg }

// SetConfig changes the folders. With mods on, the ones they depend on can't move.
func (e *Engine) SetConfig(c Config) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	clean := func(p *string) {
		if *p = strings.TrimSpace(*p); *p != "" {
			*p = filepath.Clean(*p)
		}
	}
	for _, p := range []*string{&c.SavedDir, &c.MainDir, &c.LibSaved, &c.LibMain, &c.BackupDir, &c.Downloads} {
		clean(p)
	}
	old := e.cfg
	if err := e.hunting(); err != nil && (c.SavedDir != old.SavedDir || c.MainDir != old.MainDir || c.LibSaved != old.LibSaved || c.LibMain != old.LibMain || c.BackupDir != old.BackupDir) {
		return err
	}
	for _, t := range Targets {
		if e.active(t) == 0 && len(e.st.Originals[t]) == 0 {
			continue
		}
		if c.Dest(t) != old.Dest(t) || c.Lib(t) != old.Lib(t) || c.BackupDir != old.BackupDir {
			return fail("mods-on")
		}
	}
	if c.Ready {
		if c.SavedDir == "" || !isDir(c.SavedDir) {
			return fail("no-saved")
		}
		if c.MainDir != "" && !isMainDir(c.MainDir) {
			return fail("bad-main", c.MainDir)
		}
		if c.LibSaved == "" || c.LibMain == "" || c.BackupDir == "" {
			return fail("no-lib")
		}
		if strings.EqualFold(c.LibSaved, c.LibMain) {
			return fail("same-lib")
		}
		for _, own := range []string{c.LibSaved, c.LibMain, c.BackupDir} {
			for _, t := range Targets {
				if d := c.Dest(t); inside(own, d) || (inside(d, own) && (inside(filepath.Join(d, "Mods"), own) || filepath.Clean(own) == d)) {
					return fail("lib-inside", own)
				}
			}
		}
		if inside(c.BackupDir, c.LibSaved) || inside(c.BackupDir, c.LibMain) || inside(c.LibSaved, c.BackupDir) || inside(c.LibMain, c.BackupDir) ||
			inside(c.LibSaved, c.LibMain) || inside(c.LibMain, c.LibSaved) {
			return fail("nested-lib")
		}
		for _, d := range []string{c.LibSaved, c.LibMain, c.BackupDir} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				return fail("cant-write", d)
			}
		}
	}
	if err := writeJSON(filepath.Join(e.dir, "config.json"), c); err != nil {
		return err
	}
	e.cfg = c
	return nil
}

func (e *Engine) active(t Target) (n int) {
	for _, l := range e.st.Layers {
		if l.Target == t {
			n++
		}
	}
	return
}

func (e *Engine) layer(mod string, t Target) *Layer {
	for _, l := range e.st.Layers {
		if l.Target == t && nameKey(l.Mod) == nameKey(mod) {
			return l
		}
	}
	return nil
}

// owner returns the highest layer that has this file, looking only below `under` when given.
func (e *Engine) owner(t Target, key string, under *Layer) (*Layer, FileRec) {
	from := len(e.st.Layers) - 1
	if under != nil {
		for i, l := range e.st.Layers {
			if l == under {
				from = i - 1
			}
		}
	}
	for i := from; i >= 0; i-- {
		l := e.st.Layers[i]
		if l.Target != t {
			continue
		}
		if r, ok := l.find(key); ok {
			return l, r
		}
	}
	return nil, FileRec{}
}

func (e *Engine) covered(l *Layer, key string) bool {
	above := false
	for _, x := range e.st.Layers {
		if x == l {
			above = true
			continue
		}
		if above && x.Target == l.Target {
			if _, ok := x.find(key); ok {
				return true
			}
		}
	}
	return false
}

func (e *Engine) backup(t Target, key string) string {
	return osPath(filepath.Join(e.cfg.BackupDir, string(t)), key)
}

func (e *Engine) try(step string) error {
	if e.fault != nil {
		return e.fault(step)
	}
	return nil
}

func (e *Engine) checkFree() error {
	if p := e.Running(); p != "" {
		return fail("dcs-open", p)
	}
	return nil
}

// ---------- switching on ----------

func (e *Engine) partsOf(mod string) (out []Target) {
	for _, t := range Targets {
		if e.cfg.Lib(t) != "" && isDir(filepath.Join(e.cfg.Lib(t), mod)) {
			out = append(out, t)
		}
	}
	return
}

// Enable switches a mod on in every place it has files for: all of it, or nothing.
func (e *Engine) Enable(mod string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.hunting(); err != nil {
		return err
	}
	return e.enable(mod)
}

func (e *Engine) enable(mod string) error {
	if err := e.checkFree(); err != nil {
		return err
	}
	parts := e.partsOf(mod)
	if len(parts) == 0 {
		return fail("no-mod", mod)
	}
	if s := e.setup(mod); s != nil && e.stale(s) && !e.layerAny(mod) {
		// Files made for the DCS of before: only its own program can put it back.
		return fail("setup-stale", mod)
	}
	if !e.layerAny(mod) {
		if err := e.freshStart(mod); err != nil {
			return err
		}
	}
	var done []*Layer
	for _, t := range parts {
		if e.layer(mod, t) != nil {
			continue
		}
		files, err := e.wanted(mod, t)
		var l *Layer
		if err == nil {
			l, err = e.enableFiles(mod, t, files)
		}
		if err != nil {
			for i := len(done) - 1; i >= 0; i-- {
				if e2 := e.removeLayer(done[i]); e2 != nil {
					return fmt.Errorf("%w; %v", err, e2)
				}
			}
			return err
		}
		done = append(done, l)
	}
	return nil
}

// enableFiles puts these files of a mod in DCS as one layer: all of them, or none.
func (e *Engine) enableFiles(mod string, t Target, files []FileRec) (*Layer, error) {
	dest := e.cfg.Dest(t)
	if dest == "" || !isDir(dest) {
		return nil, fail("no-dest-"+string(t), dest)
	}
	if err := canWrite(dest); err != nil {
		return nil, fail("cant-write", dest)
	}
	src := filepath.Join(e.cfg.Lib(t), mod)
	if len(files) == 0 {
		return nil, fail("empty-mod", mod)
	}
	l := &Layer{Mod: mod, Target: t, Status: stInstalling, At: time.Now(), DCS: e.dcsVersion(), Files: files}
	orig := e.st.Originals[t]

	// Plan first: what is there now, what has to be kept, how much room it takes.
	type step struct {
		key       string
		keep      bool // the file there now goes to the backups
		stash     bool // the player's own edit of another mod's file
		wasOrig   bool
		oldRecord FileRec
	}
	steps := make([]step, len(files))
	dirs := map[string]bool{}
	var total, room int64
	undoPlan := func() {
		for _, s := range steps {
			if s.keep {
				if s.wasOrig {
					orig[s.key] = s.oldRecord
				} else {
					delete(orig, s.key)
				}
			}
		}
	}
	for i, f := range files {
		key := keyOf(f.Path)
		s := step{key: key}
		dst := osPath(dest, f.Path)
		cur := stat(dst)
		if cur != nil && cur.IsDir() {
			undoPlan()
			return nil, fail("dir-in-way", dst)
		}
		if ol, rec := e.owner(t, key, nil); ol != nil {
			// Another mod's file. If it is no longer what that mod left, DCS (an update) or the player changed it.
			if cur != nil && !same(cur, rec) {
				if t == Main {
					s.keep = true
				} else {
					s.stash = true
				}
			}
		} else if cur != nil {
			s.keep = true
		}
		if s.keep {
			s.oldRecord, s.wasOrig = orig[key]
			if !s.wasOrig {
				// A copy nobody claims, from some old accident: put it aside instead of writing over it.
				if b := e.backup(t, key); exists(b) {
					if err := rename(b, b+".old-"+time.Now().Format("20060102-150405")); err != nil {
						undoPlan()
						return nil, err
					}
				}
			}
			orig[key] = FileRec{Path: f.Path, Size: cur.Size(), MTime: cur.ModTime().Unix()}
			if !sameVolume(dest, e.cfg.BackupDir) {
				room += cur.Size()
			}
		}
		for d := path.Dir(f.Path); d != "." && !dirs[d]; d = path.Dir(d) {
			if exists(osPath(dest, d)) {
				break
			}
			dirs[d] = true
			l.Dirs = append(l.Dirs, d)
		}
		total += f.Size
		steps[i] = s
	}
	if err := needRoom(dest, total); err != nil {
		undoPlan()
		return nil, err
	}
	if room > 0 {
		if err := needRoom(e.cfg.BackupDir, room); err != nil {
			undoPlan()
			return nil, err
		}
	}

	e.st.Layers = append(e.st.Layers, l)
	if err := e.save(); err != nil {
		e.st.Layers = e.st.Layers[:len(e.st.Layers)-1]
		undoPlan()
		return nil, err
	}

	var did int64
	report := func(n int64) {
		did += n
		if total > 0 {
			e.prog("on", mod, float64(did)/float64(total))
		}
	}
	do := func() error {
		for i, f := range files {
			dst := osPath(dest, f.Path)
			if err := e.try("before-file"); err != nil {
				return err
			}
			switch {
			case steps[i].keep:
				if err := moveFile(dst, e.backup(t, steps[i].key)); err != nil {
					return err
				}
			case steps[i].stash:
				if err := e.stash(t, f.Path); err != nil {
					return err
				}
			}
			if err := e.try("after-backup"); err != nil {
				return err
			}
			if err := copyFile(osPath(src, f.Path), dst, report); err != nil {
				return err
			}
			// What the disk says, not what we asked for: that is what later checks compare with.
			if st := stat(dst); st != nil {
				l.Files[i].Size, l.Files[i].MTime = st.Size(), st.ModTime().Unix()
			}
		}
		return nil
	}
	if err := do(); err != nil {
		if err == errCrash {
			return nil, err
		}
		if e2 := e.removeLayer(l); e2 != nil {
			return nil, fmt.Errorf("%w; %v", err, e2)
		}
		return nil, wrapIO(err)
	}
	l.Status = stActive
	return l, e.save()
}

// stash keeps a file of a mod the player had edited, so nothing written by hand is ever lost.
func (e *Engine) stash(t Target, rel string) error {
	return moveFile(osPath(e.cfg.Dest(t), rel), osPath(filepath.Join(e.cfg.BackupDir, "changed-by-you", time.Now().Format("2006-01-02 1504"), string(t)), rel))
}

// ---------- switching off ----------

// Disable takes a mod out of DCS and puts back what was there before.
func (e *Engine) Disable(mod string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.hunting(); err != nil {
		return err
	}
	return e.disable(mod)
}

func (e *Engine) disable(mod string) error {
	if err := e.checkFree(); err != nil {
		return err
	}
	if e.stuck(mod) {
		return fail("setup-part", mod)
	}
	for i := len(e.st.Layers) - 1; i >= 0; i-- {
		if i < len(e.st.Layers) && nameKey(e.st.Layers[i].Mod) == nameKey(mod) {
			l := e.st.Layers[i]
			if err := canWrite(e.cfg.Dest(l.Target)); err != nil {
				return fail("cant-write", e.cfg.Dest(l.Target))
			}
			if err := e.removeLayer(l); err != nil {
				return wrapIO(err)
			}
		}
	}
	return nil
}

// stuck: its own program has changed files whose original is not known, so only that program can take it out.
func (e *Engine) stuck(mod string) bool {
	s := e.setup(mod)
	return s != nil && s.Part && !s.Open && e.layerAny(mod)
}

// removeLayer can be repeated: if it is cut short, running it again finishes the job.
func (e *Engine) removeLayer(l *Layer) error {
	l.Status = stRemoving
	if err := e.save(); err != nil {
		return err
	}
	dest := e.cfg.Dest(l.Target)
	if !isDir(dest) {
		// An unplugged drive must not look like «everything is already gone».
		return fail("no-dest-"+string(l.Target), dest)
	}
	var err error
	for i, f := range l.Files {
		if err = e.try("before-remove"); err != nil {
			break
		}
		if err = e.removeOne(l, f); err != nil {
			break
		}
		if i%50 == 0 {
			e.prog("off", l.Mod, float64(i)/float64(len(l.Files)))
		}
	}
	if err != nil {
		if err != errCrash {
			e.save()
		}
		return err
	}
	// Leave no empty folders of ours behind.
	sort.Slice(l.Dirs, func(i, j int) bool { return len(l.Dirs[i]) > len(l.Dirs[j]) })
	var left []string
	until := time.Now().Add(3 * time.Second)
	for _, d := range l.Dirs {
		if !removeEmptyDir(osPath(dest, d), until) {
			left = append(left, d)
		}
	}
	for i, x := range e.st.Layers {
		if x == l {
			e.st.Layers = append(e.st.Layers[:i:i], e.st.Layers[i+1:]...)
			break
		}
	}
	// A folder still in use by another mod becomes that mod's to clean.
	for _, d := range left {
		pre := keyOf(d) + "/"
	next:
		for i := len(e.st.Layers) - 1; i >= 0; i-- {
			if x := e.st.Layers[i]; x.Target == l.Target {
				for _, f := range x.Files {
					if strings.HasPrefix(keyOf(f.Path), pre) {
						x.Dirs = append(x.Dirs, d)
						break next
					}
				}
			}
		}
	}
	return e.save()
}

func (e *Engine) removeOne(l *Layer, f FileRec) error {
	t, key := l.Target, keyOf(f.Path)
	if e.covered(l, key) {
		return nil // another mod sits on top: the file there is not ours
	}
	dst := osPath(e.cfg.Dest(t), f.Path)
	if exists(dst + tmpSuffix) {
		removeFile(dst + tmpSuffix)
	}
	orig := e.st.Originals[t]
	cur := stat(dst)
	lower, lrec := e.owner(t, key, l)
	or, hasOrig := orig[key]
	bak := e.backup(t, key)
	hasBak := hasOrig && exists(bak)

	// The original itself is in its place: it was never moved, or it is already back.
	if hasOrig && same(cur, or) && (!hasBak || !same(cur, f)) {
		if lower == nil {
			if err := removeFile(bak); err != nil {
				return err
			}
			delete(orig, key)
		}
		return nil
	}
	if cur != nil && !same(cur, f) {
		if lower != nil && same(cur, lrec) {
			return nil // already put back
		}
		if t == Main {
			// DCS wrote it again in an update or a repair. That one is newer than our copy: it stays, and the copy goes.
			if lower == nil {
				if hasBak {
					if err := removeFile(bak); err != nil {
						return err
					}
				}
				delete(orig, key)
			}
			return nil
		}
		if err := e.stash(t, f.Path); err != nil {
			return err
		}
	}
	if lower != nil {
		if err := copyFile(osPath(filepath.Join(e.cfg.Lib(t), lower.Mod), f.Path), dst, nil); err == nil {
			i := lower.idx[key]
			if st := stat(dst); st != nil {
				lower.Files[i].Size, lower.Files[i].MTime = st.Size(), st.ModTime().Unix()
			}
			return nil
		} else if !notExist(err) {
			return err
		}
		// Its file is gone from the library: fall back to the original.
		if hasBak {
			return copyFile(bak, dst, nil)
		}
		return removeFile(dst)
	}
	if hasBak {
		if err := moveFile(bak, dst); err != nil {
			return err
		}
		delete(orig, key)
		return nil
	}
	if hasOrig && cur == nil {
		delete(orig, key)
		return nil
	}
	if err := removeFile(dst); err != nil {
		return err
	}
	delete(orig, key)
	return nil
}

// Recover finishes or undoes what was cut short the last time. It returns the mods it touched.
func (e *Engine) Recover() (names []string, err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for i := len(e.st.Layers) - 1; i >= 0; i-- {
		if i >= len(e.st.Layers) || e.st.Layers[i].Status == stActive {
			continue
		}
		if err := e.checkFree(); err != nil {
			return names, err
		}
		l := e.st.Layers[i]
		if err := e.removeLayer(l); err != nil {
			return names, wrapIO(err)
		}
		names = append(names, l.Mod)
	}
	return names, nil
}

// ---------- after a DCS update ----------

// Damage says how a mod that is on has been altered since.
type Damage struct {
	Missing int `json:"missing"`
	Changed int `json:"changed"`
}

// Check compares what every mod left with what is there now.
func (e *Engine) Check() map[string]Damage {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := map[string]Damage{}
	for _, l := range e.st.Layers {
		dest := e.cfg.Dest(l.Target)
		if l.Status != stActive || !isDir(dest) {
			continue
		}
		d := out[l.Mod]
		for _, f := range l.Files {
			if e.covered(l, keyOf(f.Path)) {
				continue
			}
			if st := stat(osPath(dest, f.Path)); st == nil {
				d.Missing++
			} else if !same(st, f) && l.Target == Main {
				d.Changed++
			}
		}
		if d != (Damage{}) {
			out[l.Mod] = d
		}
	}
	return out
}

// Repair puts a mod's files back after a DCS update wrote over them. The new DCS files become the copy to return to.
func (e *Engine) Repair(mod string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.hunting(); err != nil {
		return err
	}
	if err := e.checkFree(); err != nil {
		return err
	}
	if s := e.setup(mod); s != nil && e.stale(s) {
		return fail("setup-stale", mod)
	}
	for _, l := range e.st.Layers {
		if nameKey(l.Mod) != nameKey(mod) || l.Status != stActive {
			continue
		}
		dest, orig := e.cfg.Dest(l.Target), e.st.Originals[l.Target]
		if err := canWrite(dest); err != nil {
			return fail("cant-write", dest)
		}
		src := filepath.Join(e.cfg.Lib(l.Target), l.Mod)
		for i, f := range l.Files {
			key := keyOf(f.Path)
			if e.covered(l, key) {
				continue
			}
			dst := osPath(dest, f.Path)
			cur := stat(dst)
			if cur != nil && (same(cur, f) || l.Target == Saved) {
				continue
			}
			from := osPath(src, f.Path)
			if !exists(from) {
				return fail("lib-file-gone", from)
			}
			if cur != nil {
				orig[key] = FileRec{Path: f.Path, Size: cur.Size(), MTime: cur.ModTime().Unix()}
				if err := e.save(); err != nil {
					return err
				}
				if err := moveFile(dst, e.backup(l.Target, key)); err != nil {
					return wrapIO(err)
				}
			}
			if err := copyFile(from, dst, nil); err != nil {
				e.save()
				return wrapIO(err)
			}
			if st := stat(dst); st != nil {
				l.Files[i].Size, l.Files[i].MTime = st.Size(), st.ModTime().Unix()
			}
			e.prog("repair", l.Mod, float64(i)/float64(len(l.Files)))
		}
		l.DCS = e.dcsVersion()
	}
	return e.save()
}

// PauseMain takes every mod that touches the game folder out, before a DCS update, and remembers which.
func (e *Engine) PauseMain() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.hunting(); err != nil {
		return err
	}
	var names []string
	seen := map[string]bool{}
	for _, l := range e.st.Layers {
		if l.Target == Main && !seen[nameKey(l.Mod)] && !e.stuck(l.Mod) {
			seen[nameKey(l.Mod)] = true
			names = append(names, l.Mod)
		}
	}
	if len(names) == 0 {
		return nil
	}
	before := e.st.Paused
	e.st.Paused = append(append([]string{}, before...), names...)
	if err := e.save(); err != nil {
		return err
	}
	for i := len(names) - 1; i >= 0; i-- {
		if err := e.disable(names[i]); err != nil {
			return err
		}
	}
	return e.save()
}

// ResumeMain puts them back, in the same order.
func (e *Engine) ResumeMain() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.hunting(); err != nil {
		return err
	}
	for len(e.st.Paused) > 0 {
		n := e.st.Paused[0]
		if s := e.setup(n); len(e.partsOf(n)) > 0 && (s == nil || !e.stale(s)) {
			if err := e.enable(n); err != nil {
				return err
			}
		}
		e.st.Paused = e.st.Paused[1:]
		if err := e.save(); err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) ForgetPaused() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.st.Paused = nil
	return e.save()
}

// Raise makes a mod win over the others that change the same files.
func (e *Engine) Raise(mod string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.hunting(); err != nil {
		return err
	}
	if err := e.disable(mod); err != nil {
		return err
	}
	return e.enable(mod)
}

// ---------- profiles ----------

func (e *Engine) onNames() (out []string) {
	seen := map[string]bool{}
	for _, l := range e.st.Layers {
		if k := nameKey(l.Mod); !seen[k] {
			seen[k] = true
			out = append(out, l.Mod)
		}
	}
	return
}
